// Copyright 2026 StreamNative, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package workload

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestRefreshAcrossLifetimes(t *testing.T) {
	calls := 0
	c := newTokenCache(func(context.Context) (*oauth2.Token, error) {
		calls++
		raw := testJWT(fmt.Sprintf(`{"exp":%d,"seq":%d}`, time.Now().Unix()+300, calls))
		return &oauth2.Token{AccessToken: raw}, nil
	})
	for n := 1; n <= 3; n++ {
		c.refreshAt = time.Now().Add(-time.Second)
		var group sync.WaitGroup
		for range 20 {
			group.Go(func() {
				if _, err := c.get(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		require.Equal(t, n, calls)
		require.WithinDuration(t, time.Now().Add(240*time.Second), c.refreshAt, 2*time.Second)
	}
}

func TestTransportRotation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	rotate := func(n int) string {
		jwt := testJWT(fmt.Sprintf(`{"exp":%d,"seq":%d}`, time.Now().Unix()+300, n))
		require.NoError(t, os.WriteFile(file, []byte(jwt+"\n"), 0600))
		return jwt
	}
	const server = "https://api.example.org"
	wrap, err := NewTransport(server, Config{TokenFile: file})
	require.NoError(t, err)
	first := rotate(1)
	calls := 0
	send := func(status int, want string) {
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			require.Equal(t, "Bearer "+want, r.Header.Get("Authorization"))
			return &http.Response{StatusCode: status}, nil
		})
		req, err := http.NewRequest(http.MethodPost, server, nil)
		require.NoError(t, err)
		resp, err := wrap(base).RoundTrip(req)
		require.NoError(t, err)
		require.Equal(t, status, resp.StatusCode)
		require.Empty(t, req.Header.Get("Authorization"))
	}
	send(200, first)
	second := rotate(2)
	send(403, first)
	send(401, first)
	send(200, second)
	require.Equal(t, 4, calls)
	req, _ := http.NewRequest(http.MethodGet, "https://other.example.org", nil)
	_, err = wrap(nil).RoundTrip(req)
	require.ErrorContains(t, err, "different origin")
}

func TestRefreshCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newTokenCache(func(ctx context.Context) (*oauth2.Token, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := cache.get(ctx); done <- err }()
		synctest.Wait()
		waiter, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		_, err := cache.get(waiter)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Len(t, cache.gate, 1)
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		require.Empty(t, cache.gate)
	})
}
