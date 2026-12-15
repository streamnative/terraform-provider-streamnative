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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

func TestRoleBindingIdentityPoolLifecycle(t *testing.T) {
	for _, tt := range []struct {
		name     string
		pools    []interface{}
		accounts []interface{}
		users    []interface{}
	}{
		{name: "pool only", pools: []interface{}{"workload"}},
		{name: "service account", accounts: []interface{}{"existing-sa"}},
		{name: "user", users: []interface{}{"existing-user"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const path = "/apis/cloud.streamnative.io/v1alpha1/namespaces/test-org/rolebindings"
			var stored *v1alpha1.RoleBinding
			var requests []string
			factory := apiKeyTestFactory{config: &rest.Config{
				Host: "https://cloud.example.test",
				Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
					requests = append(requests, req.Method+" "+req.URL.Path)
					var body interface{}
					status := http.StatusOK
					switch {
					case req.Method == http.MethodPost && req.URL.Path == path,
						req.Method == http.MethodPut && req.URL.Path == path+"/test-binding":
						stored = &v1alpha1.RoleBinding{}
						require.NoError(t, json.NewDecoder(req.Body).Decode(stored))
						stored.Status.Conditions = []v1alpha1.Condition{{Type: "Ready", Status: "True"}}
						body = stored
						if req.Method == http.MethodPost {
							status = http.StatusCreated
						}
					case req.Method == http.MethodGet && req.URL.Path == path+"/test-binding":
						if stored == nil {
							status = http.StatusNotFound
							body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonNotFound, Code: http.StatusNotFound}
						} else {
							body = stored
						}
					case req.Method == http.MethodDelete && req.URL.Path == path+"/test-binding":
						stored = nil
						body = &metav1.Status{Status: "Success"}
					default:
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					}
					encoded, err := json.Marshal(body)
					require.NoError(t, err)
					return &http.Response{
						StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
						Body: io.NopCloser(strings.NewReader(string(encoded))), Request: req,
					}, nil
				}),
			}}
			config := map[string]interface{}{
				"organization": "test-org", "name": "test-binding", "cluster_role_name": "topic-producer",
				"identity_pool_names": tt.pools, "service_account_names": tt.accounts, "user_names": tt.users,
				"resource_name_restriction": []interface{}{map[string]interface{}{
					"common_instance": "test-instance", "common_cluster": "test-cluster",
				}},
			}
			resource := resourceRoleBinding()
			require.False(t, resource.Validate(terraform.NewResourceConfigRaw(config)).HasError())
			data := schema.TestResourceDataRaw(t, resource.Schema, config)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			diagnostics := resource.CreateContext(ctx, data, factory)
			require.False(t, diagnostics.HasError(), "%+v", diagnostics)
			assert.Equal(t, "test-org/test-binding", data.Id())
			assert.True(t, data.Get("ready").(bool))
			assert.Len(t, stored.Spec.Subjects, len(tt.pools)+len(tt.accounts)+len(tt.users))
			for _, pool := range tt.pools {
				assert.Contains(t, stored.Spec.Subjects, v1alpha1.Subject{APIGroup: "cloud.streamnative.io", Kind: "IdentityPool", Name: pool.(string)})
			}
			assert.ElementsMatch(t, tt.accounts, data.Get("service_account_names"))
			assert.ElementsMatch(t, tt.users, data.Get("user_names"))
			diff, err := resource.SimpleDiff(ctx, data.State(), terraform.NewResourceConfigRaw(config), nil)
			require.NoError(t, err)
			assert.True(t, diff.Empty(), "refresh must not introduce a diff: %+v", diff)

			source := dataSourceRoleBinding()
			sourceData := schema.TestResourceDataRaw(t, source.Schema, map[string]interface{}{"organization": "test-org", "name": "test-binding"})
			require.False(t, source.ReadContext(ctx, sourceData, factory).HasError())
			assert.ElementsMatch(t, tt.pools, sourceData.Get("identity_pool_names"))

			stored.Spec.Subjects[0].Namespace = "test-org"
			imported := schema.TestResourceDataRaw(t, resource.Schema, nil)
			imported.SetId(data.Id())
			states, err := resource.Importer.StateContext(ctx, imported, factory)
			require.NoError(t, err)
			require.Len(t, states, 1)
			assert.ElementsMatch(t, tt.pools, imported.Get("identity_pool_names"))
			assert.ElementsMatch(t, tt.accounts, imported.Get("service_account_names"))
			assert.ElementsMatch(t, tt.users, imported.Get("user_names"))
			assert.Equal(t, "topic-producer", imported.Get("cluster_role_name"))
			assert.Equal(t, "test-cluster", imported.Get("resource_name_restriction").([]interface{})[0].(map[string]interface{})["common_cluster"])

			require.NoError(t, imported.Set("condition_cel", "true"))
			require.False(t, resource.UpdateContext(ctx, imported, factory).HasError())
			require.Equal(t, "test-org", stored.Spec.Subjects[0].Namespace)
			require.Equal(t, "true", *stored.Spec.CEL)

			config["resource_name_restriction"] = []interface{}{map[string]interface{}{"common_instance": "test-instance", "common_cluster": "other"}}
			data = schema.TestResourceDataRaw(t, resource.Schema, config)
			data.SetId("test-org/test-binding")
			require.False(t, resource.UpdateContext(ctx, data, factory).HasError())
			require.Equal(t, "other", data.Get("resource_name_restriction.0.common_cluster"))
			checkPlan := func() {
				t.Helper()
				diff, err := resource.SimpleDiff(ctx, data.State(), terraform.NewResourceConfigRaw(config), nil)
				require.NoError(t, err)
				require.True(t, diff.Empty(), "%+v", diff)
			}
			checkPlan()
			delete(config, "resource_name_restriction")
			config["condition_resource_names"] = []interface{}{map[string]interface{}{"tenant": "public"}}
			data = schema.TestResourceDataRaw(t, resource.Schema, config)
			data.SetId("test-org/test-binding")
			require.False(t, resource.UpdateContext(ctx, data, factory).HasError())
			require.Nil(t, stored.Spec.ResourceNameRestriction)
			checkPlan()
			delete(config, "condition_resource_names")
			config["resource_name_restriction"] = []interface{}{map[string]interface{}{"common_cluster": "new"}}
			data = schema.TestResourceDataRaw(t, resource.Schema, config)
			data.SetId("test-org/test-binding")
			require.False(t, resource.UpdateContext(ctx, data, factory).HasError())
			require.Empty(t, stored.Spec.ResourceNames)
			require.NotNil(t, stored.Spec.ResourceNameRestriction)
			checkPlan()
			stored.Spec.ResourceNameRestriction = nil
			require.False(t, resource.ReadContext(ctx, data, factory).HasError())
			require.Empty(t, data.Get("resource_name_restriction"))

			require.False(t, resource.DeleteContext(ctx, imported, factory).HasError())
			assert.Nil(t, stored)
			deleted := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"organization": "test-org", "name": "test-binding"})
			deleted.SetId("test-org/test-binding")
			require.False(t, resource.ReadContext(ctx, deleted, factory).HasError())
			assert.Empty(t, deleted.Id())
			assert.Equal(t, "POST "+path, requests[0])
			assert.Contains(t, requests, "DELETE "+path+"/test-binding")
		})
	}
}

func TestRoleBindingReadClearsRemovedSubjectsAndReady(t *testing.T) {
	for _, resource := range []*schema.Resource{resourceRoleBinding(), dataSourceRoleBinding()} {
		data := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"organization": "test-org", "name": "test-binding"})
		for _, field := range []string{"identity_pool_names", "service_account_names", "user_names"} {
			require.NoError(t, data.Set(field, []interface{}{"stale"}))
		}
		require.NoError(t, data.Set("ready", true))
		binding := &v1alpha1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "test-binding", Namespace: "test-org"},
			Spec: v1alpha1.RoleBindingSpec{Subjects: []v1alpha1.Subject{
				{APIGroup: "cloud.streamnative.io", Kind: "User", Name: "current-user"},
			}},
		}
		factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
			encoded, err := json.Marshal(binding)
			require.NoError(t, err)
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(encoded))), Request: req}, nil
		})}}
		require.False(t, resource.ReadContext(context.Background(), data, factory).HasError())
		assert.Empty(t, data.Get("identity_pool_names"))
		assert.Empty(t, data.Get("service_account_names"))
		assert.Equal(t, []interface{}{"current-user"}, data.Get("user_names"))
		assert.False(t, data.Get("ready").(bool))
	}
}

func TestRoleBindingDoesNotRequireOIDCFeature(t *testing.T) {
	for _, denied := range []bool{false, true} {
		t.Run("feature-read-denied="+map[bool]string{false: "false", true: "true"}[denied], func(t *testing.T) {
			binding := &v1alpha1.RoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: "test-binding", Namespace: "test-org"},
				Spec: v1alpha1.RoleBindingSpec{
					RoleRef:  v1alpha1.RoleRef{Kind: "ClusterRole", Name: "topic-producer"},
					Subjects: []v1alpha1.Subject{{APIGroup: "cloud.streamnative.io", Kind: "IdentityPool", Name: "existing-pool"}},
				},
			}
			featureReads, writes := 0, 0
			factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
				var body interface{} = binding
				status := http.StatusOK
				if strings.Contains(req.URL.Path, "/rolebindings") {
					switch req.Method {
					case http.MethodGet:
					case http.MethodPost, http.MethodPut:
						writes++
						binding = &v1alpha1.RoleBinding{}
						require.NoError(t, json.NewDecoder(req.Body).Decode(binding))
						binding.Status.Conditions = []v1alpha1.Condition{{Type: "Ready", Status: "True"}}
						body = binding
					case http.MethodDelete:
						status = http.StatusNotFound
						body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonNotFound, Code: http.StatusNotFound}
					default:
						t.Fatalf("unexpected request method: %s", req.Method)
					}
				} else {
					featureReads++
					if denied {
						status = http.StatusForbidden
						body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: http.StatusForbidden}
					} else {
						body = &v1alpha1.Organization{Spec: v1alpha1.OrganizationSpec{CloudFeature: map[string]bool{"PulsarOIDC": false}}}
					}
				}
				encoded, err := json.Marshal(body)
				require.NoError(t, err)
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(encoded))), Request: req}, nil
			})}}
			resource := resourceRoleBinding()
			data := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"organization": "test-org", "name": "test-binding"})
			require.False(t, resource.ReadContext(context.Background(), data, factory).HasError())
			assert.Equal(t, []interface{}{"existing-pool"}, data.Get("identity_pool_names"))
			source := dataSourceRoleBinding()
			sourceData := schema.TestResourceDataRaw(t, source.Schema, map[string]interface{}{"organization": "test-org", "name": "test-binding"})
			require.False(t, source.ReadContext(context.Background(), sourceData, factory).HasError())
			imported := schema.TestResourceDataRaw(t, resource.Schema, nil)
			imported.SetId("test-org/test-binding")
			_, err := resource.Importer.StateContext(context.Background(), imported, factory)
			require.NoError(t, err)
			require.False(t, resource.DeleteContext(context.Background(), imported, factory).HasError())
			require.Empty(t, imported.Id())

			// Identity pool creation and updates must not read organization or feature settings.
			require.False(t, resource.UpdateContext(context.Background(), data, factory).HasError())
			require.False(t, resource.CreateContext(context.Background(), data, factory).HasError())
			assert.Contains(t, binding.Spec.Subjects, v1alpha1.Subject{APIGroup: "cloud.streamnative.io", Kind: "IdentityPool", Name: "existing-pool"})

			// Plain bindings and removal of the last pool subject must not need feature permissions.
			require.NoError(t, data.Set("identity_pool_names", []interface{}{}))
			require.NoError(t, data.Set("service_account_names", []interface{}{"existing-sa"}))
			require.False(t, resource.CreateContext(context.Background(), data, factory).HasError())
			assert.Equal(t, 3, writes)
			assert.Zero(t, featureReads)
		})
	}
}

func TestRoleBindingReplaceSubject(t *testing.T) {
	r := resourceRoleBinding()
	config := func(field, name string) map[string]interface{} {
		return map[string]interface{}{"organization": "org", "name": "test", "cluster_role_name": "topic-producer", field: []interface{}{name}}
	}
	for _, tc := range []struct{ from, to, name string }{
		{"identity_pool_names", "identity_pool_names", "other"},
		{"identity_pool_names", "user_names", "same"},
		{"identity_pool_names", "service_account_names", "same"},
		{"user_names", "identity_pool_names", "same"},
		{"service_account_names", "identity_pool_names", "same"},
	} {
		t.Run(tc.from+"_to_"+tc.to, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, r.Schema, config(tc.from, "same"))
			d.SetId("org/test")
			diff, err := r.SimpleDiff(t.Context(), d.State(), terraform.NewResourceConfigRaw(config(tc.to, tc.name)), nil)
			require.NoError(t, err)
			require.True(t, diff.RequiresNew())
		})
	}
}

func TestRoleBindingWaitsForReplacement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r := resourceRoleBinding()
	cfg := map[string]interface{}{"organization": "org", "name": "test", "cluster_role_name": "topic-producer", "user_names": []interface{}{"user"}}
	old := schema.TestResourceDataRaw(t, r.Schema, cfg)
	old.SetId("org/test")
	binding := &v1alpha1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "org"}}
	var methods []string
	reads := 0
	factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
		methods = append(methods, req.Method)
		status := http.StatusOK
		var body interface{} = binding
		switch req.Method {
		case http.MethodDelete:
			now := metav1.Now()
			binding.DeletionTimestamp = &now
		case http.MethodGet:
			if binding.DeletionTimestamp != nil {
				reads++
				if reads == 2 {
					binding = nil
					status = http.StatusNotFound
					body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonNotFound, Code: http.StatusNotFound}
				}
			}
		case http.MethodPost:
			if binding != nil {
				status = http.StatusConflict
				body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonAlreadyExists, Code: http.StatusConflict}
				break
			}
			binding = &v1alpha1.RoleBinding{}
			require.NoError(t, json.NewDecoder(req.Body).Decode(binding))
			require.Equal(t, "test", binding.Name)
			binding.Status.Conditions = []v1alpha1.Condition{{Type: "Ready", Status: "True"}}
			body = binding
			status = http.StatusCreated
		default:
			t.Fatalf("unexpected request: %s", req.Method)
		}
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(encoded))), Request: req}, nil
	})}}
	require.False(t, r.DeleteContext(ctx, old, factory).HasError())
	delete(cfg, "user_names")
	cfg["identity_pool_names"] = []interface{}{"workload"}
	next := schema.TestResourceDataRaw(t, r.Schema, cfg)
	diags := r.CreateContext(ctx, next, factory)
	require.False(t, diags.HasError(), "%+v", diags)
	require.Empty(t, old.Id())
	require.Equal(t, "org/test", next.Id())
	require.Equal(t, []string{"DELETE", "GET", "GET", "POST", "GET"}, methods)
}
