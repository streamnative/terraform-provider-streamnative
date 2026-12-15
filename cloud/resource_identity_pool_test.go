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
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/streamnative/cloud-api-server/pkg/apis/cloud/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

const identityPoolTestPath = "/apis/cloud.streamnative.io/v1alpha1/namespaces/test-org/identitypools"

func identityPoolResponse(t *testing.T, request *http.Request, code int, body interface{}) *http.Response {
	t.Helper()
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(encoded))), Request: request}
}

func identityPoolConfig() map[string]interface{} {
	return map[string]interface{}{
		"organization": "test-org", "name": "workload", "provider_name": "google",
		"expression":  `claims.sub.startsWith("system:serviceaccount:prod:")`,
		"description": "Production workloads",
	}
}

func TestIdentityPoolLifecycle(t *testing.T) {
	var stored *v1alpha1.IdentityPool
	var requests []string
	deleteReads := 0
	deleting := false
	factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.Path)
		code := http.StatusOK
		var body interface{}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == identityPoolTestPath:
			require.NoError(t, json.NewDecoder(req.Body).Decode(&stored))
			require.Equal(t, "token", stored.Spec.AuthType)
			require.Equal(t, identityPoolConfig()["expression"], stored.Spec.Expression)
			stored.ResourceVersion = "42"
			stored.Labels = map[string]string{"managed": "keep"}
			stored.Finalizers = []string{"identitypool.finalizer"}
			stored.Status.Conditions = []v1alpha1.Condition{{Type: "Ready", Status: "False", Message: "Waiting for a cluster"}}
			body, code = stored, http.StatusCreated
		case req.Method == http.MethodGet && req.URL.Path == identityPoolTestPath+"/workload":
			if deleting {
				deleteReads++
			}
			if deleting && deleteReads > 1 {
				code = http.StatusNotFound
				body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonNotFound, Code: int32(code)}
			} else {
				body = stored
			}
		case req.Method == http.MethodPut && req.URL.Path == identityPoolTestPath+"/workload":
			var updated v1alpha1.IdentityPool
			require.NoError(t, json.NewDecoder(req.Body).Decode(&updated))
			require.Equal(t, "42", updated.ResourceVersion)
			require.Equal(t, stored.Labels, updated.Labels)
			require.Equal(t, stored.Finalizers, updated.Finalizers)
			require.Equal(t, stored.Status, updated.Status)
			stored = &updated
			body = stored
		case req.Method == http.MethodDelete && req.URL.Path == identityPoolTestPath+"/workload":
			deleting = true
			body = &metav1.Status{Status: "Success"}
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		return identityPoolResponse(t, req, code, body), nil
	})}}
	resource := resourceIdentityPool()
	data := schema.TestResourceDataRaw(t, resource.Schema, identityPoolConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	diagnostics := resource.CreateContext(ctx, data, factory)
	require.False(t, diagnostics.HasError(), "%+v", diagnostics)
	require.Equal(t, "test-org/workload", data.Id())
	// Configuration creation does not wait for cluster synchronization or query feature gates.
	require.Len(t, requests, 1)

	imported := schema.TestResourceDataRaw(t, resource.Schema, nil)
	imported.SetId(data.Id())
	states, err := resource.Importer.StateContext(ctx, imported, factory)
	require.NoError(t, err)
	require.Len(t, states, 1)
	diagnostics = resource.ReadContext(ctx, states[0], factory)
	require.False(t, diagnostics.HasError(), "%+v", diagnostics)
	for key, value := range identityPoolConfig() {
		require.Equal(t, value, states[0].Get(key))
	}
	require.Equal(t, "token", states[0].Get("auth_type"))

	require.NoError(t, data.Set("provider_name", "other-provider"))
	require.NoError(t, data.Set("expression", `claims.sub == "updated-worker"`))
	require.NoError(t, data.Set("description", ""))
	require.NoError(t, data.Set("auth_type", "basic"))
	diagnostics = resource.UpdateContext(ctx, data, factory)
	require.False(t, diagnostics.HasError(), "%+v", diagnostics)
	require.Equal(t, v1alpha1.IdentityPoolSpec{ProviderName: "other-provider", Expression: `claims.sub == "updated-worker"`, AuthType: "basic"}, stored.Spec)
	require.Equal(t, "", data.Get("description"))
	require.Equal(t, "test-org/workload", data.Id())

	diagnostics = resource.DeleteContext(ctx, data, factory)
	require.False(t, diagnostics.HasError(), "%+v", diagnostics)
	require.Empty(t, data.Id())
	require.Equal(t, 2, deleteReads)
}

func TestIdentityPoolSchema(t *testing.T) {
	resource := resourceIdentityPool()
	require.NotNil(t, Provider().ResourcesMap["streamnative_identity_pool"])
	require.True(t, resource.Schema["name"].ForceNew)
	require.True(t, resource.Schema["organization"].ForceNew)
	for _, field := range []string{"expression", "provider_name", "description", "auth_type"} {
		require.False(t, resource.Schema[field].ForceNew)
	}
	for _, authType := range []string{"token", "mtls", "basic"} {
		config := identityPoolConfig()
		config["auth_type"] = authType
		require.False(t, resource.Validate(terraform.NewResourceConfigRaw(config)).HasError())
	}
	for _, authType := range []string{"mtls", "basic"} {
		config := identityPoolConfig()
		config["auth_type"] = authType
		delete(config, "provider_name")
		require.False(t, resource.Validate(terraform.NewResourceConfigRaw(config)).HasError())
	}
	for key, value := range map[string]string{"expression": "  ", "name": " ", "organization": " ", "auth_type": "invalid"} {
		config := identityPoolConfig()
		config[key] = value
		require.True(t, resource.Validate(terraform.NewResourceConfigRaw(config)).HasError())
	}
}

func TestIdentityPoolInvalidImportID(t *testing.T) {
	for _, id := range []string{"", "workload", "/workload", "test-org/", "test-org/workload/extra"} {
		t.Run(id, func(t *testing.T) {
			resource := resourceIdentityPool()
			data := schema.TestResourceDataRaw(t, resource.Schema, nil)
			data.SetId(id)
			require.True(t, resource.ReadContext(context.Background(), data, nil).HasError())
		})
	}
}

func TestIdentityPoolReadAndDeleteErrors(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		for _, code := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusServiceUnavailable} {
			t.Run(method+http.StatusText(code), func(t *testing.T) {
				factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
					require.Equal(t, method, req.Method)
					reason := metav1.StatusReasonForbidden
					if code == http.StatusNotFound {
						reason = metav1.StatusReasonNotFound
					}
					return identityPoolResponse(t, req, code, &metav1.Status{Status: "Failure", Reason: reason, Code: int32(code), Message: "request failed"}), nil
				})}}
				resource := resourceIdentityPool()
				data := schema.TestResourceDataRaw(t, resource.Schema, identityPoolConfig())
				data.SetId("test-org/workload")
				operation := resource.ReadContext
				if method == http.MethodDelete {
					operation = schema.ReadContextFunc(resource.DeleteContext)
				}
				diagnostics := operation(context.Background(), data, factory)
				require.Equal(t, code != http.StatusNotFound, diagnostics.HasError(), "%+v", diagnostics)
				if code == http.StatusNotFound {
					require.Empty(t, data.Id())
				} else {
					require.Equal(t, "test-org/workload", data.Id())
				}
			})
		}
	}
}

func TestIdentityPoolDeleteCancellation(t *testing.T) {
	factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
		return identityPoolResponse(t, req, http.StatusOK, &v1alpha1.IdentityPool{}), nil
	})}}
	resource := resourceIdentityPool()
	data := schema.TestResourceDataRaw(t, resource.Schema, identityPoolConfig())
	data.SetId("test-org/workload")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	require.True(t, resource.DeleteContext(ctx, data, factory).HasError())
	require.Equal(t, "test-org/workload", data.Id())
}

func TestIdentityPoolWriteErrorsPreserveState(t *testing.T) {
	for _, operation := range []string{"create", "update"} {
		t.Run(operation, func(t *testing.T) {
			factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					return identityPoolResponse(t, req, http.StatusOK, &v1alpha1.IdentityPool{ObjectMeta: metav1.ObjectMeta{Name: "workload", Namespace: "test-org", ResourceVersion: "42"}}), nil
				}
				method := http.MethodPost
				if operation == "update" {
					method = http.MethodPut
				}
				require.Equal(t, method, req.Method)
				return identityPoolResponse(t, req, http.StatusForbidden, &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: http.StatusForbidden, Message: "write denied"}), nil
			})}}
			resource := resourceIdentityPool()
			data := schema.TestResourceDataRaw(t, resource.Schema, identityPoolConfig())
			if operation == "update" {
				data.SetId("test-org/workload")
				require.True(t, resource.UpdateContext(context.Background(), data, factory).HasError())
				require.Equal(t, "test-org/workload", data.Id())
			} else {
				require.True(t, resource.CreateContext(context.Background(), data, factory).HasError())
				require.Empty(t, data.Id())
			}
		})
	}
}

func TestIdentityPoolProviderPlan(t *testing.T) {
	for _, auth := range []string{"", "token", "basic", "mtls"} {
		cfg := identityPoolConfig()
		delete(cfg, "provider_name")
		if auth != "" {
			cfg["auth_type"] = auth
		}
		_, err := resourceIdentityPool().SimpleDiff(t.Context(), nil, terraform.NewResourceConfigRaw(cfg), nil)
		if auth == "token" || auth == "" {
			require.ErrorContains(t, err, "provider_name")
		} else {
			require.NoError(t, err)
		}
	}
	cfg := identityPoolConfig()
	cfg["provider_name"] = "74D93920-ED26-11E3-AC10-0800200C9A66"
	_, err := resourceIdentityPool().SimpleDiff(t.Context(), nil, terraform.NewResourceConfigRaw(cfg), nil)
	require.NoError(t, err)
}
