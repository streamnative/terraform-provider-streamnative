// Copyright 2024 StreamNative, Inc.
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

package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/streamnative/cloud-api-sdk-go/apis/cloud/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// fakeCloud is an OAuth2 issuer and API server on one loopback listener.
type fakeCloud struct {
	*httptest.Server
	mu       sync.Mutex
	grants   []map[string]string // form values of each token request
	apiAuth  []string            // Authorization header of each API request
	clientID string
	secret   string
}

func newFakeCloud(t *testing.T) *fakeCloud {
	f := &fakeCloud{clientID: "test-client", secret: "test-secret"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": f.URL + "/", "token_endpoint": f.URL + "/oauth/token"})
	})
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if !assert.NoError(t, r.ParseForm()) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		g := map[string]string{}
		for k := range r.PostForm {
			g[k] = r.PostForm.Get(k)
		}
		f.mu.Lock()
		f.grants = append(f.grants, g)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if g["client_id"] != f.clientID || g["client_secret"] != f.secret {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "access_denied"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token": "token-1", "token_type": "Bearer", "expires_in": 3600,
		})
	})
	mux.HandleFunc("/apis/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.apiAuth = append(f.apiAuth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"Organization","apiVersion":"cloud.streamnative.io/v1alpha1",
			"metadata":{"name":"o"}}`))
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// setupConfigureTest points the provider at f and runs in an empty working
// directory, with no credentials in the environment.
func setupConfigureTest(t *testing.T, f *fakeCloud) string {
	t.Setenv("GLOBAL_DEFAULT_ISSUER", f.URL+"/")
	t.Setenv("GLOBAL_DEFAULT_AUDIENCE", "test-audience")
	t.Setenv("GLOBAL_DEFAULT_API_SERVER", f.URL)
	t.Setenv("KEY_FILE_PATH", "")
	t.Setenv("GLOBAL_DEFAULT_CLIENT_ID", "")
	t.Setenv("GLOBAL_DEFAULT_CLIENT_SECRET", "")
	dir := t.TempDir()
	t.Chdir(dir)
	return dir
}

func configure(t *testing.T, raw map[string]interface{}) (*providerMeta, error) {
	d := schema.TestResourceDataRaw(t, Provider().Schema, raw)
	meta, diags := providerConfigure(context.Background(), d)
	if diags.HasError() {
		return nil, &diagError{diags[0].Summary}
	}
	return meta.(*providerMeta), nil
}

type diagError struct{ s string }

func (e *diagError) Error() string { return e.s }

func writeKeyFile(t *testing.T, dir, clientID, secret string) string {
	data, err := json.Marshal(map[string]string{
		"type": "sn_service_account", "client_id": clientID, "client_secret": secret, "client_email": "sa@example.test",
	})
	require.NoError(t, err)
	p := filepath.Join(dir, "key.json")
	require.NoError(t, os.WriteFile(p, data, 0600))
	return p
}

func TestProviderConfigureCredentials(t *testing.T) {
	keyDir := t.TempDir()
	goodKey := writeKeyFile(t, keyDir, "test-client", "test-secret")
	keyData, err := os.ReadFile(goodKey)
	require.NoError(t, err)

	for _, tt := range []struct {
		name    string
		raw     map[string]interface{}
		wantErr string
	}{
		{name: "client id and secret", raw: map[string]interface{}{
			"client_id": "test-client", "client_secret": "test-secret"}},
		{name: "client id and secret win over key file", raw: map[string]interface{}{
			"client_id": "test-client", "client_secret": "test-secret", "key_file_path": "/does/not/exist"}},
		{name: "key file path", raw: map[string]interface{}{"key_file_path": goodKey}},
		{name: "key file file:// URL", raw: map[string]interface{}{"key_file_path": "file://" + goodKey}},
		{name: "key file data://", raw: map[string]interface{}{"key_file_path": "data://" + string(keyData)}},
		{name: "client id without secret uses key file", raw: map[string]interface{}{
			"client_id": "other", "key_file_path": goodKey}},
		{name: "no credentials", raw: map[string]interface{}{}, wantErr: "key_file_path"},
		{name: "wrong secret fails at configure", raw: map[string]interface{}{
			"client_id": "test-client", "client_secret": "wrong"}, wantErr: "access_denied"},
		{name: "missing key file", raw: map[string]interface{}{
			"key_file_path": filepath.Join(keyDir, "missing.json")}, wantErr: "key file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeCloud(t)
			wd := setupConfigureTest(t, f)

			meta, err := configure(t, tt.raw)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			} else {
				require.NoError(t, err)
				assert.Equal(t, f.URL, meta.restConfig.Host)
				assert.Equal(t, 30*time.Second, meta.restConfig.Timeout)
				assert.Equal(t, rest.DefaultKubernetesUserAgent(), meta.restConfig.UserAgent)
				// The first token is fetched at configure time, with the
				// issuer, audience and grant the provider has always used.
				require.Len(t, f.grants, 1)
				assert.Equal(t, map[string]string{
					"grant_type": "client_credentials", "client_id": "test-client",
					"client_secret": "test-secret", "audience": "test-audience",
				}, f.grants[0])

				// Both clients share the provider's token source.
				cs, err := getClientSet(getFactoryFromMeta(meta))
				require.NoError(t, err)
				_, err = cs.CloudV1alpha1().Organizations().Get(t.Context(), "o", metav1.GetOptions{})
				require.NoError(t, err)
				client, err := getDynamicClient(getFactoryFromMeta(meta))
				require.NoError(t, err)
				orgs := client.Resource(v1alpha1.SchemeGroupVersion.WithResource("organizations"))
				_, err = orgs.Get(t.Context(), "o", metav1.GetOptions{})
				require.NoError(t, err)
				assert.Equal(t, []string{"Bearer token-1", "Bearer token-1"}, f.apiAuth)
				assert.Len(t, f.grants, 1)
			}

			// Nothing is written under the working directory.
			entries, err := os.ReadDir(wd)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}
