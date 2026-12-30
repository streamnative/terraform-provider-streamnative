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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWorkloadOAuthCredentials(t *testing.T) {
	for _, method := range []string{"client_secret_basic", "client_secret_post", "both", "default"} {
		t.Run(method, func(t *testing.T) {
			t.Setenv("STREAMNATIVE_OIDC_CLIENT_ID", "demo:client")
			exp := time.Now().Unix() + 300
			jwt := testJWT(fmt.Sprintf(`{"exp":%d}`, exp))
			var issuer string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/tenant/.well-known/openid-configuration":
					doc := map[string]any{"issuer": issuer, "token_endpoint": issuer + "/token"}
					if method == "both" {
						doc["token_endpoint_auth_methods_supported"] = []string{"client_secret_post", "client_secret_basic"}
					} else if method != "default" {
						doc["token_endpoint_auth_methods_supported"] = []string{method}
					}
					json.NewEncoder(w).Encode(doc)
				case "/tenant/token":
					w.Header().Set("Content-Type", "application/json")
					if r.Method != "POST" || r.PostFormValue("grant_type") != "client_credentials" || r.PostFormValue("scope") != "read write" || r.PostFormValue("audience") != "external" {
						t.Error("incorrect external request")
					}
					id, secret, ok := r.BasicAuth()
					if method == "client_secret_post" {
						if ok || r.PostFormValue("client_id") != "demo:client" || r.PostFormValue("client_secret") != os.Getenv("STREAMNATIVE_OIDC_CLIENT_SECRET") {
							t.Error("incorrect form credentials")
						}
					} else if !ok || id != url.QueryEscape("demo:client") || secret != url.QueryEscape(os.Getenv("STREAMNATIVE_OIDC_CLIENT_SECRET")) || r.PostForm.Has("client_secret") || r.PostForm.Has("client_id") {
						t.Error("incorrect Basic credentials")
					}
					fmt.Fprintf(w, `{"access_token":%q,"id_token":"not-the-subject","expires_in":600}`, jwt)
				default:
					t.Error("unexpected path")
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			issuer = server.URL + "/tenant"
			cfg := Config{Provider: "oauth2", Issuer: issuer, Scope: "read write", Audience: "external"}
			flow, err := testOAuthFlow(cfg, server)
			require.NoError(t, err)

			for _, secret := range []string{"first&secret", "rotated:secret"} {
				flow.token = nil
				t.Setenv("STREAMNATIVE_OIDC_CLIENT_SECRET", secret)
				grant, err := flow.get(t.Context())
				require.NoError(t, err)
				require.Equal(t, jwt, grant.AccessToken)
				require.Equal(t, exp, grant.Expiry.Unix())
				saved, err := json.Marshal(cfg)
				require.NoError(t, err)
				for _, private := range []string{secret, "demo:client", jwt} {
					require.NotContains(t, string(saved), private)
				}
			}
		})
	}
}

func TestWorkloadOAuthExpiry(t *testing.T) {
	t.Setenv("STREAMNATIVE_OIDC_CLIENT_ID", "client")
	t.Setenv("STREAMNATIVE_OIDC_CLIENT_SECRET", "secret")
	exp := time.Now().Unix() + 300
	jwt := testJWT(fmt.Sprintf(`{"exp":%d}`, exp))
	for _, tc := range []struct {
		name      string
		expiresIn any
	}{
		{"OAuth expires first", 120},
		{"JWT expires first", 600},
		{"no expires_in", nil},
		{"form without expires_in", nil},
		{"zero lifetime", 0},
		{"negative lifetime", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/.well-known/openid-configuration" {
					fmt.Fprintf(w, `{"issuer":"https://%s","token_endpoint":"https://%s/token"}`, r.Host, r.Host)
					return
				}
				if tc.name == "form without expires_in" {
					w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
					fmt.Fprint(w, url.Values{"access_token": {jwt}}.Encode())
					return
				}
				body := map[string]any{"access_token": jwt}
				if tc.expiresIn != nil {
					body["expires_in"] = tc.expiresIn
				}
				json.NewEncoder(w).Encode(body)
			}))
			defer server.Close()
			flow, err := testOAuthFlow(Config{Provider: "oauth2", Issuer: server.URL}, server)
			require.NoError(t, err)
			start := time.Now()
			grant, err := flow.get(t.Context())
			if tc.expiresIn == 0 || tc.expiresIn == -1 {
				require.Error(t, err)
				require.Nil(t, grant)
				return
			}
			require.NoError(t, err)
			if tc.expiresIn == 120 {
				require.WithinRange(t, grant.Expiry, start.Add(120*time.Second), time.Now().Add(120*time.Second))
			} else {
				require.Equal(t, exp, grant.Expiry.Unix())
			}
		})
	}
}

func TestWorkloadOAuthFailures(t *testing.T) {
	t.Setenv("STREAMNATIVE_OIDC_CLIENT_ID", "client")
	t.Setenv("STREAMNATIVE_OIDC_CLIENT_SECRET", "secret-value")
	for _, test := range []struct{ mode, want string }{
		{"mismatch", "issuer does not match"}, {"insecure", "HTTPS token_endpoint"}, {"unsupported", "does not support"},
		{"opaque", "signed JWT"}, {"denied", "credentials request failed"}, {"redirect", "credentials request failed"}, {"discovery", "discovery failed"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			var issuer string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/.well-known/openid-configuration":
					doc := map[string]any{"issuer": issuer, "token_endpoint": issuer + "/token"}
					switch test.mode {
					case "mismatch":
						doc["issuer"] = "https://other.example"
					case "insecure":
						doc["token_endpoint"] = "http://invalid.example"
					case "unsupported":
						doc["token_endpoint_auth_methods_supported"] = []string{"private_key_jwt"}
					case "discovery":
						http.Redirect(w, r, "/forbidden", 307)
						return
					}
					json.NewEncoder(w).Encode(doc)
				case "/token":
					w.Header().Set("Content-Type", "application/json")
					if _, _, ok := r.BasicAuth(); !ok {
						t.Error("unexpected fallback to form credentials")
					}
					if r.PostFormValue("grant_type") != "client_credentials" || r.PostForm.Has("audience") || r.PostForm.Has("scope") {
						t.Error("unexpected form")
					}
					switch test.mode {
					case "opaque":
						fmt.Fprint(w, `{"access_token":"opaque-secret-value"}`)
					case "denied":
						w.WriteHeader(401)
						fmt.Fprint(w, `{"error":"invalid_client","error_description":"secret-value"}`)
					case "redirect":
						http.Redirect(w, r, "/forbidden", 307)
					default:
						t.Error("unexpected credential request")
					}
				default:
					t.Error("unexpected redirect")
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			issuer = server.URL
			flow, err := testOAuthFlow(Config{Provider: "oauth2", Issuer: issuer}, server)
			require.NoError(t, err)

			_, err = flow.get(t.Context())
			require.ErrorContains(t, err, test.want)
			require.NotContains(t, err.Error(), "secret-value")
		})
	}
}

func TestWorkloadOAuthConfiguration(t *testing.T) {
	for _, issuer := range []string{"", "http://idp.example", "https://user:pass@idp.example", "https://idp.example?key=secret"} {
		_, err := (Config{Provider: "oauth2", Issuer: issuer}).subjectSource(http.DefaultClient)
		require.ErrorContains(t, err, "HTTPS issuer")
	}
	cfg := Config{Issuer: "https://idp.example", Provider: "github"}
	_, err := cfg.subjectSource(http.DefaultClient)
	require.Error(t, err)
	cfg.Provider = "oauth2"
	src, err := cfg.subjectSource(http.DefaultClient)
	require.NoError(t, err)
	t.Setenv("STREAMNATIVE_OIDC_CLIENT_SECRET", "")
	_, err = src(t.Context())
	require.ErrorContains(t, err, "STREAMNATIVE_OIDC_CLIENT_SECRET")
}

func testOAuthFlow(cfg Config, server *httptest.Server) (*tokenCache, error) {
	c := server.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	src, err := cfg.subjectSource(c)
	return newTokenCache(src), err
}
