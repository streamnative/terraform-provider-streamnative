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

package cloud

import (
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kschema "k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/streamnative/cloud-api-sdk-go/config"
	"github.com/streamnative/terraform-provider-streamnative/internal/workload"
	"github.com/stretchr/testify/require"
)

func TestWorkloadProvider(t *testing.T) {
	for _, k := range []string{"KEY_FILE_PATH", "GLOBAL_DEFAULT_CLIENT_ID", "GLOBAL_DEFAULT_CLIENT_SECRET", "STREAMNATIVE_OIDC_TOKEN", "STREAMNATIVE_OIDC_PROVIDER", "STREAMNATIVE_OIDC_TOKEN_FILE", "STREAMNATIVE_OIDC_TOKEN_ENV", "STREAMNATIVE_OIDC_AUDIENCE", "STREAMNATIVE_OIDC_ISSUER", "STREAMNATIVE_OIDC_SCOPE"} {
		t.Setenv(k, "")
	}
	t.Setenv("GLOBAL_DEFAULT_API_SERVER", "https://api.example.org")
	p := Provider()
	data := func(m map[string]interface{}) *schema.ResourceData { return schema.TestResourceDataRaw(t, p.Schema, m) }
	block := func(fields map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"workload_identity": []interface{}{fields}}
	}
	t.Setenv("STREAMNATIVE_OIDC_PROVIDER", "gcp")
	t.Setenv("STREAMNATIVE_OIDC_TOKEN", "test")
	_, enabled := workloadConfig(data(nil))
	require.False(t, enabled)
	cfg, enabled := workloadConfig(data(block(map[string]interface{}{})))
	require.True(t, enabled)
	require.Equal(t, "gcp", cfg.Provider)
	cfg, _ = workloadConfig(data(block(map[string]interface{}{"provider": "github", "audience": "example"})))
	require.Equal(t, "github", cfg.Provider)
	require.Equal(t, "example", cfg.Audience)
	for _, key := range []string{"key_file_path", "client_id", "client_secret"} {
		_, enabled := workloadConfig(data(map[string]interface{}{key: "legacy"}))
		require.False(t, enabled)
		_, diags := providerConfigure(t.Context(), data(map[string]interface{}{key: "legacy", "workload_identity": []interface{}{map[string]interface{}{}}}))
		require.True(t, diags.HasError())
		require.Contains(t, diags[0].Summary, "choose either")
	}
	t.Setenv("STREAMNATIVE_OIDC_PROVIDER", "")
	t.Setenv("STREAMNATIVE_OIDC_TOKEN", "")
	for _, bad := range []map[string]interface{}{
		{}, {"token_env": "$TOKEN"}, {"provider": "github"}, {"token_file": "token", "provider": "env"}, {"provider": "unknown"},
	} {
		_, diags := providerConfigure(t.Context(), data(block(bad)))
		require.True(t, diags.HasError())
	}
	t.Setenv("STREAMNATIVE_OIDC_TOKEN", "test")
	meta, diags := providerConfigure(t.Context(), data(block(map[string]interface{}{})))
	require.Empty(t, diags)
	restConfig, err := getFactoryFromMeta(meta).ToRESTConfig()
	require.NoError(t, err)
	require.Equal(t, "https://api.example.org", restConfig.Host)
	require.NotNil(t, restConfig.WrapTransport)
	require.Nil(t, restConfig.AuthProvider)
	require.Empty(t, restConfig.BearerToken)
}

func TestWorkloadClientRequests(t *testing.T) {
	payload := fmt.Sprintf(`{"exp":%d}`, time.Now().Unix()+300)
	token := "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".c2ln"
	t.Setenv("JOB_TOKEN", token)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/apis/cloud.streamnative.io/v1alpha1/namespaces/test-org/pulsarinstances/demo" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing workload credential")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"apiVersion":"cloud.streamnative.io/v1alpha1","kind":"PulsarInstance","metadata":{"namespace":"test-org","name":"demo"}}`)
	}))
	defer server.Close()
	api := config.Default(config.WithAPIServer(server.URL), config.WithCAData(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})))
	meta, diags := configureWorkload(api, workload.Config{Provider: "env", TokenEnv: "JOB_TOKEN"})
	require.Empty(t, diags)
	factory := getFactoryFromMeta(meta)
	typed, err := getClientSet(factory)
	require.NoError(t, err)
	_, err = typed.CloudV1alpha1().PulsarInstances("test-org").Get(t.Context(), "demo", metav1.GetOptions{})
	require.NoError(t, err)
	// Both clients share the provider cache, even if the source changes.
	t.Setenv("JOB_TOKEN", "invalid")
	dynamicClient, err := getDynamicClient(factory)
	require.NoError(t, err)
	resource := kschema.GroupVersionResource{Group: "cloud.streamnative.io", Version: "v1alpha1", Resource: "pulsarinstances"}
	_, err = dynamicClient.Resource(resource).Namespace("test-org").Get(t.Context(), "demo", metav1.GetOptions{})
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load())
}
