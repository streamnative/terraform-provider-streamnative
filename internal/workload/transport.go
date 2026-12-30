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
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// NewTransport shares a cache across all clients of one provider configuration.
func NewTransport(server string, cfg Config) (func(http.RoundTripper) http.RoundTripper, error) {
	u, err := secureURL(server)
	if err != nil {
		return nil, errors.New("workload identity requires an HTTPS Cloud API server")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	src, err := cfg.subjectSource(client)
	if err != nil {
		return nil, err
	}
	cache := newTokenCache(src)
	return func(base http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Scheme != "https" || !strings.EqualFold(req.URL.Host, u.Host) {
				return nil, errors.New("refusing to send workload credentials to a different origin")
			}
			token, err := cache.get(req.Context())
			if err != nil {
				return nil, err
			}
			r := req.Clone(req.Context())
			r.Header.Set("Authorization", "Bearer "+token.AccessToken)
			resp, err := base.RoundTrip(r)
			if resp != nil && resp.StatusCode == http.StatusUnauthorized {
				// A late 401 must not invalidate a newer token or replay a write.
				cache.gate <- struct{}{}
				if token == cache.token {
					cache.token = nil
					if cfg.Provider == "gcp" {
						if src, err := cfg.subjectSource(client); err == nil {
							cache.source = src
						}
					}
				}
				<-cache.gate
			}
			return resp, err
		})
	}, nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type tokenCache struct {
	gate      chan struct{}
	source    SubjectTokenSource
	token     *oauth2.Token
	refreshAt time.Time
}

func newTokenCache(source SubjectTokenSource) *tokenCache {
	return &tokenCache{source: source, gate: make(chan struct{}, 1)}
}

func (c *tokenCache) get(ctx context.Context) (*oauth2.Token, error) {
	// Terraform runs resources concurrently. A canceled request must not wait
	// for another resource's token refresh.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.token != nil && time.Now().Before(c.refreshAt) {
		return c.token, nil
	}
	t, err := c.source(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(t.AccessToken)
	exp, err := jwtExpiry(raw)
	if err != nil {
		return nil, err
	}
	if !t.Expiry.IsZero() && t.Expiry.Before(exp) {
		exp = t.Expiry
	}
	ttl := time.Until(exp)
	if ttl <= 0 {
		return nil, errors.New("external OAuth2 access token has expired")
	}
	c.refreshAt = exp.Add(-min(time.Minute, ttl/5))
	c.token = &oauth2.Token{AccessToken: raw, Expiry: exp, TokenType: "Bearer"}
	return c.token, nil
}
