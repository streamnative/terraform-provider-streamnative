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
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testJWT(payload string) string {
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".c2ln"
}

func TestWorkloadJWT(t *testing.T) {
	exp := time.Now().Add(time.Hour).Unix()
	raw := testJWT(fmt.Sprintf(`{"exp":%d}`, exp))
	flow, err := newTestCache(Config{Provider: "env"})
	require.NoError(t, err)
	t.Setenv(EnvOIDCToken, raw)
	grant, err := flow.get(t.Context())
	require.NoError(t, err)
	require.Equal(t, raw, grant.AccessToken)
	require.Equal(t, exp, grant.Expiry.Unix())
	for _, bad := range []string{"", "opaque", testJWT(`{}`), testJWT(`{"exp":"bad"}`), testJWT(`{"exp":1}`), raw + ".extra", strings.Replace(raw, "eyJhbGciOiJSUzI1NiJ9", "eyJhbGciOiJub25lIn0", 1)} {
		t.Setenv(EnvOIDCToken, bad)
		flow.token = nil
		_, err := flow.get(t.Context())
		require.Error(t, err)
		if bad != "" {
			require.NotContains(t, err.Error(), bad)
		}
	}
}

func TestWorkloadGitHub(t *testing.T) {
	raw := testJWT(fmt.Sprintf(`{"exp":%d}`, time.Now().Unix()+300))
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer request-secret" || r.URL.Query().Get("audience") != "repo" || r.URL.Query().Get("existing") != "1" {
			t.Error("invalid GitHub request")
		}
		fmt.Fprintf(w, `{"value":%q}`, raw)
	}))
	defer s.Close()
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", s.URL+"/github?existing=1")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "request-secret")
	cfg := Config{Provider: "github", Audience: "repo"}
	src, err := cfg.rawSource(s.Client())
	require.NoError(t, err)
	got, err := src(t.Context())
	require.NoError(t, err)
	require.Equal(t, raw, got)
}

func TestWorkloadValidation(t *testing.T) {
	_, err := newTestCache(Config{Provider: "gitlab"})
	require.ErrorContains(t, err, "supported provider")
	require.NotContains(t, err.Error(), "gitlab")

	for _, provider := range []string{"aws", "azure", "github"} {
		cfg := Config{Provider: provider}

		_, err := newTestCache(cfg)
		require.ErrorContains(t, err, "audience")
		cfg.Audience = "external"
		_, err = newTestCache(cfg)
		require.NoError(t, err)
		cfg.TokenFile = "file"
		_, err = newTestCache(cfg)
		require.ErrorContains(t, err, "only one")
	}
}

func TestWorkloadSourceRetriesInitialization(t *testing.T) {
	var attempts int
	src := lazySource(func(context.Context) (rawJWTSource, error) {
		attempts++
		if attempts == 1 {
			return nil, errors.New("temporary error")
		}
		return func(ctx context.Context) (string, error) { return "token", ctx.Err() }, nil
	})
	_, err := src(t.Context())
	require.ErrorContains(t, err, "temporary error")
	ctx, cancel := context.WithCancel(t.Context())
	_, err = src(ctx)
	cancel()
	require.NoError(t, err)
	token, err := src(t.Context())
	require.NoError(t, err)
	require.Equal(t, "token", token)
	require.Equal(t, 2, attempts)
}

func TestWorkloadSDKs(t *testing.T) {
	var awsCalls, azureCalls, googleCalls atomic.Int32
	azureAudience := fmt.Sprintf("target-%d", time.Now().UnixNano())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			awsCalls.Add(1)
			if r.FormValue("DurationSeconds") != "900" || r.FormValue("Action") != "GetWebIdentityToken" || r.FormValue("SigningAlgorithm") != "RS256" || r.FormValue("Audience.member.1") != "target" || r.Header.Get("Authorization") == "" {
				t.Errorf("unexpected STS request, audience=%q", r.FormValue("Audience.member.1"))
			}
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprint(w, "<GetWebIdentityTokenResponse><GetWebIdentityTokenResult><WebIdentityToken>aws-token</WebIdentityToken></GetWebIdentityTokenResult></GetWebIdentityTokenResponse>")
		case "/computeMetadata/v1/instance/service-accounts/default/identity":
			googleCalls.Add(1)
			if r.URL.Query().Get("audience") != "target" || r.Header.Get("Metadata-Flavor") != "Google" {
				t.Error("unexpected GCP metadata request")
			}
			w.Header().Set("Metadata-Flavor", "Google")
			fmt.Fprint(w, "gcp-token")
		case "/azure":
			azureCalls.Add(1)
			if !strings.HasPrefix(r.URL.Query().Get("resource"), azureAudience) || r.Header.Get("X-IDENTITY-HEADER") != "test" {
				t.Error("unexpected Azure identity request")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":"azure-token","token_type":"Bearer","expires_on":"2100000000","resource":%q}`, r.URL.Query().Get("resource"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ENDPOINT_URL_STS", server.URL)
	t.Setenv("AWS_CONFIG_FILE", "/dev/null")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/dev/null")
	t.Setenv("GCE_METADATA_HOST", server.Listener.Addr().String())
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("AZURE_TOKEN_CREDENTIALS", "ManagedIdentityCredential")
	t.Setenv("IDENTITY_ENDPOINT", server.URL+"/azure")
	t.Setenv("IDENTITY_HEADER", "test")
	t.Setenv("AZURE_CLIENT_ID", "")
	require.NoError(t, os.Unsetenv("AZURE_CLIENT_ID"))
	for provider, calls := range map[string]*atomic.Int32{"aws": &awsCalls, "azure": &azureCalls, "gcp": &googleCalls} {
		t.Run(provider, func(t *testing.T) {
			cfg := Config{Provider: provider, Audience: "target"}
			if provider == "azure" {
				cfg.Audience = azureAudience
			}
			src, err := cfg.rawSource(server.Client())
			require.NoError(t, err)
			check := func() {
				token, err := src(t.Context())
				require.NoError(t, err)
				require.Equal(t, provider+"-token", token)
			}
			check()
			if provider == "aws" {
				// A new STS client would pick up the changed endpoint.
				t.Setenv("AWS_ENDPOINT_URL_STS", "http://127.0.0.1:0")
			} else if provider == "azure" {
				// A new credential would select a different managed identity.
				t.Setenv("AZURE_CLIENT_ID", "00000000-0000-0000-0000-000000000001")
			}
			check()
			if provider == "aws" {
				require.EqualValues(t, 2, calls.Load())
			} else {
				// The SDK may satisfy a second request from its token cache.
				require.EqualValues(t, 1, calls.Load())
				if provider == "azure" {
					cfg.Audience += "-other"
				}
				src, err = cfg.rawSource(server.Client())
				require.NoError(t, err)
				check()
				require.EqualValues(t, 2, calls.Load())
			}
		})
	}
}

func TestWorkloadGoogleUserADC(t *testing.T) {
	file := filepath.Join(t.TempDir(), "adc.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"type":"authorized_user","client_id":"test-client","client_secret":"secret","refresh_token":"test-refresh"}`), 0600))
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", file)
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		defer r.Body.Close()
		require.Equal(t, "https://oauth2.googleapis.com/token", r.URL.String())
		require.Equal(t, "refresh_token", r.PostFormValue("grant_type"))
		require.Equal(t, "test-refresh", r.PostFormValue("refresh_token"))
		body := `{"access_token":"private","expires_in":3600,"token_type":"Bearer"}`
		if calls == 2 {
			body = `{"access_token":"private","id_token":"malformed","expires_in":3600,"token_type":"Bearer"}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for _, tc := range []struct {
		aud, want string
		calls     int
	}{
		{"custom", "OAuth client ID", 0},
		{"", "no ID token", 1},
		{"test-client", "cannot verify", 2},
	} {
		src, err := (Config{Provider: "gcp", Audience: tc.aud}).rawSource(client)
		require.NoError(t, err)
		token, err := src(t.Context())
		require.Empty(t, token)
		require.ErrorContains(t, err, tc.want)
		require.NotContains(t, err.Error(), "private")
		require.Equal(t, tc.calls, calls)
	}
}

func newTestCache(cfg Config) (*tokenCache, error) {
	s, err := cfg.subjectSource(http.DefaultClient)
	return newTokenCache(s), err
}

func TestWorkloadAzureCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX az stub")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("AZURE_TOKEN_CREDENTIALS", "AzureCLICredential")
	t.Setenv("AZURE_TENANT_ID", "")
	script := `#!/bin/sh
case "$*" in
  *"--resource api://test"*) echo '{"accessToken":"cli-token","expires_on":2100000000}' ;;
  *) exit 1 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "az"), []byte(script), 0700))
	cfg := Config{Provider: "azure", Audience: "api://test/"}
	src, err := cfg.rawSource(http.DefaultClient)
	require.NoError(t, err)
	token, err := src(t.Context())
	require.NoError(t, err)
	require.Equal(t, "cli-token", token)
	t.Setenv("AZURE_TOKEN_CREDENTIALS", "invalid")
	_, err = azureSource(http.DefaultClient, cfg.Audience)
	require.ErrorContains(t, err, "AZURE_TOKEN_CREDENTIALS")
}

func TestWorkloadAzureFederatedToken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(file, []byte("projected-token"), 0600))
	// Exercise the default chain with the environment injected by the AKS webhook.
	for _, key := range []string{"AZURE_TOKEN_CREDENTIALS", "AZURE_CLIENT_SECRET", "AZURE_CLIENT_CERTIFICATE_PATH", "AZURE_USERNAME"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	t.Setenv("AZURE_CLIENT_ID", "00000000-0000-0000-0000-000000000001")
	t.Setenv("AZURE_TENANT_ID", "test-tenant")
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", file)
	t.Setenv("AZURE_AUTHORITY_HOST", "https://login.microsoftonline.com/")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		switch {
		case r.URL.Path == "/common/discovery/instance":
			body = `{"tenant_discovery_endpoint":"https://login.microsoftonline.com/test-tenant/v2.0/.well-known/openid-configuration","metadata":[{"preferred_network":"login.microsoftonline.com","preferred_cache":"login.microsoftonline.com","aliases":["login.microsoftonline.com"]}]}`
		case strings.HasSuffix(r.URL.Path, "/openid-configuration"):
			body = `{"authorization_endpoint":"https://login.microsoftonline.com/test-tenant/oauth2/v2.0/authorize","token_endpoint":"https://login.microsoftonline.com/test-tenant/oauth2/v2.0/token","issuer":"https://login.microsoftonline.com/test-tenant/v2.0"}`
		case strings.HasSuffix(r.URL.Path, "/token"):
			defer r.Body.Close()
			require.Equal(t, "projected-token", r.PostFormValue("client_assertion"))
			require.Contains(t, r.PostFormValue("scope"), "api://test/.default")
			body = `{"access_token":"entra-token","token_type":"Bearer","expires_in":3600}`
		default:
			t.Fatalf("unexpected Azure request: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	src, err := azureSource(client, "api://test")
	require.NoError(t, err)
	token, err := src(t.Context())
	require.NoError(t, err)
	require.Equal(t, "entra-token", token)
}
