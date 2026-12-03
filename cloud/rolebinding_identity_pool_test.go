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
		{name: "mixed same-named subjects", pools: []interface{}{"shared"}, accounts: []interface{}{"shared"}, users: []interface{}{"shared"}},
		{name: "existing subjects without pools", accounts: []interface{}{"existing-sa"}, users: []interface{}{"existing-user"}},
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
					case req.Method == http.MethodGet && req.URL.Path == "/apis/cloud.streamnative.io/v1alpha1/organizations/test-org":
						body = &v1alpha1.Organization{Spec: v1alpha1.OrganizationSpec{CloudFeature: map[string]bool{"PulsarOIDC": true}}}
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

			// Updating an imported binding must keep the other subjects and its resource scope.
			require.NoError(t, imported.Set("identity_pool_names", []interface{}{"replacement-a", "replacement-b"}))
			require.False(t, resource.UpdateContext(ctx, imported, factory).HasError())
			assert.Len(t, stored.Spec.Subjects, 2+len(tt.accounts)+len(tt.users))
			assert.ElementsMatch(t, tt.accounts, imported.Get("service_account_names"))
			assert.ElementsMatch(t, tt.users, imported.Get("user_names"))
			assert.Equal(t, data.Get("resource_name_restriction"), imported.Get("resource_name_restriction"))
			require.False(t, source.ReadContext(ctx, sourceData, factory).HasError())
			assert.Equal(t, []interface{}{"replacement-a", "replacement-b"}, sourceData.Get("identity_pool_names"))

			// Removing pool subjects must clear both resource and data-source state.
			require.NoError(t, imported.Set("identity_pool_names", []interface{}{}))
			require.NoError(t, imported.Set("service_account_names", []interface{}{"retained-sa"}))
			require.False(t, resource.UpdateContext(ctx, imported, factory).HasError())
			assert.Empty(t, imported.Get("identity_pool_names"))
			assert.NotContains(t, stored.Spec.Subjects, v1alpha1.Subject{APIGroup: "cloud.streamnative.io", Kind: "IdentityPool", Name: "replacement-a"})
			require.False(t, source.ReadContext(ctx, sourceData, factory).HasError())
			assert.Empty(t, sourceData.Get("identity_pool_names"))

			require.False(t, resource.DeleteContext(ctx, imported, factory).HasError())
			assert.Nil(t, stored)
			deleted := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"organization": "test-org", "name": "test-binding"})
			deleted.SetId("test-org/test-binding")
			require.False(t, resource.ReadContext(ctx, deleted, factory).HasError())
			assert.Empty(t, deleted.Id())
			if len(tt.pools) == 0 {
				assert.Equal(t, "POST "+path, requests[0])
			} else {
				assert.Equal(t, "GET /apis/cloud.streamnative.io/v1alpha1/organizations/test-org", requests[0])
			}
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

func TestRoleBindingOIDCFeature(t *testing.T) {
	boolValue := func(value bool) *bool { return &value }
	boundary := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	older := metav1.NewTime(boundary.Add(-time.Second))
	newer := metav1.NewTime(boundary.Add(time.Second))
	for _, tt := range []struct {
		name           string
		legacy         map[string]bool
		phase          v1alpha1.FeaturePhase
		gate           *bool
		gatePresent    bool
		defaultEnabled *bool
		since          *metav1.Time
		created        metav1.Time
		missingFeature bool
		orgDenied      bool
		featureDenied  bool
		gateDenied     bool
		allowed        bool
	}{
		{name: "legacy enabled overrides disabled gate", legacy: map[string]bool{"PulsarOIDC": true}, gate: boolValue(false), allowed: true},
		{name: "legacy enabled needs no feature read", legacy: map[string]bool{"PulsarOIDC": true}, featureDenied: true, allowed: true},
		{name: "legacy disabled overrides enabled gate", legacy: map[string]bool{"PulsarOIDC": false}, gate: boolValue(true)},
		{name: "new gate enabled", gate: boolValue(true), allowed: true},
		{name: "unrelated legacy flag does not override", legacy: map[string]bool{"AuthV2": true}, gate: boolValue(true), allowed: true},
		{name: "new gate disabled overrides phase", phase: v1alpha1.FeaturePhaseGA_OptOut, gate: boolValue(false)},
		{name: "preview defaults off"},
		{name: "GA opt in defaults off", phase: v1alpha1.FeaturePhaseGA_OptIn},
		{name: "GA opt out defaults on", phase: v1alpha1.FeaturePhaseGA_OptOut, allowed: true},
		{name: "GA always on ignores gate", phase: v1alpha1.FeaturePhaseGA_AlwaysOn, gate: boolValue(false), allowed: true},
		{name: "nil gate enabled uses phase default", phase: v1alpha1.FeaturePhaseGA_OptOut, gatePresent: true, allowed: true},
		{name: "new organization gets timed default", defaultEnabled: boolValue(true), since: &boundary, created: newer, allowed: true},
		{name: "organization at boundary gets timed default", defaultEnabled: boolValue(true), since: &boundary, created: boundary, allowed: true},
		{name: "old organization keeps preview default", defaultEnabled: boolValue(true), since: &boundary, created: older},
		{name: "timed opt out overrides GA default", phase: v1alpha1.FeaturePhaseGA_OptOut, defaultEnabled: boolValue(false), since: &boundary, created: newer},
		{name: "old organization keeps GA default", phase: v1alpha1.FeaturePhaseGA_OptOut, defaultEnabled: boolValue(false), since: &boundary, created: older, allowed: true},
		{name: "explicit gate overrides timed default", gate: boolValue(false), defaultEnabled: boolValue(true), since: &boundary, created: newer},
		{name: "missing feature rejects enabled gate", missingFeature: true, gate: boolValue(true)},
		{name: "organization read denied", orgDenied: true},
		{name: "feature read denied", featureDenied: true},
		{name: "preview gate read denied", gateDenied: true},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(tt.name+"/"+operation, func(t *testing.T) {
				const base = "/apis/cloud.streamnative.io/v1alpha1"
				const bindingPath = base + "/namespaces/test-org/rolebindings"
				stored := &v1alpha1.RoleBinding{
					ObjectMeta: metav1.ObjectMeta{Name: "test-binding", Namespace: "test-org"},
					Spec: v1alpha1.RoleBindingSpec{
						RoleRef:  v1alpha1.RoleRef{APIGroup: "cloud.streamnative.io", Kind: "ClusterRole", Name: "topic-producer"},
						Subjects: []v1alpha1.Subject{{APIGroup: "cloud.streamnative.io", Kind: "IdentityPool", Name: "old-pool"}},
					},
				}
				var requests []string
				writes := 0
				factory := apiKeyTestFactory{config: &rest.Config{Host: "https://cloud.example.test", Transport: apiKeyTestTransport(func(req *http.Request) (*http.Response, error) {
					requests = append(requests, req.Method+" "+req.URL.Path)
					status := http.StatusOK
					var body interface{}
					switch {
					case req.Method == http.MethodGet && req.URL.Path == base+"/organizations/test-org":
						if tt.orgDenied {
							status = http.StatusForbidden
						} else {
							body = &v1alpha1.Organization{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: tt.created}, Spec: v1alpha1.OrganizationSpec{CloudFeature: tt.legacy}}
						}
					case req.Method == http.MethodGet && req.URL.Path == base+"/features/pulsar-oidc":
						if tt.featureDenied {
							status = http.StatusForbidden
						} else if tt.missingFeature {
							status = http.StatusNotFound
						} else {
							phase := tt.phase
							if phase == "" {
								phase = v1alpha1.FeaturePhasePublicPreview
							}
							body = &v1alpha1.Feature{Spec: v1alpha1.FeatureSpec{Phase: phase, DefaultEnabled: tt.defaultEnabled, DefaultEnabledSince: tt.since}}
						}
					case req.Method == http.MethodGet && req.URL.Path == base+"/namespaces/test-org/featuregates/pulsar-oidc":
						if tt.gateDenied {
							status = http.StatusForbidden
						} else if tt.gate == nil && !tt.gatePresent {
							status = http.StatusNotFound
						} else {
							body = &v1alpha1.FeatureGate{Spec: v1alpha1.FeatureGateSpec{Feature: "pulsar-oidc", Enabled: tt.gate}}
						}
					case req.Method == http.MethodGet && req.URL.Path == bindingPath+"/test-binding":
						body = stored
					case req.Method == http.MethodPost && req.URL.Path == bindingPath,
						req.Method == http.MethodPut && req.URL.Path == bindingPath+"/test-binding":
						writes++
						stored = &v1alpha1.RoleBinding{}
						require.NoError(t, json.NewDecoder(req.Body).Decode(stored))
						stored.Status.Conditions = []v1alpha1.Condition{{Type: "Ready", Status: "True"}}
						body = stored
					default:
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					}
					if status == http.StatusForbidden {
						body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: http.StatusForbidden, Message: "read denied"}
					} else if status == http.StatusNotFound {
						body = &metav1.Status{Status: "Failure", Reason: metav1.StatusReasonNotFound, Code: http.StatusNotFound}
					}
					encoded, err := json.Marshal(body)
					require.NoError(t, err)
					return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(encoded))), Request: req}, nil
				})}}
				resource := resourceRoleBinding()
				data := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
					"organization": "test-org", "name": "test-binding", "cluster_role_name": "topic-producer", "identity_pool_names": []interface{}{"new-pool"},
				})
				callback := resource.CreateContext
				if operation == "update" {
					callback = schema.CreateContextFunc(resource.UpdateContext)
				}
				diagnostics := callback(context.Background(), data, factory)
				if tt.allowed {
					require.False(t, diagnostics.HasError(), "%+v", diagnostics)
					assert.Equal(t, 1, writes)
					assert.Contains(t, stored.Spec.Subjects, v1alpha1.Subject{APIGroup: "cloud.streamnative.io", Kind: "IdentityPool", Name: "new-pool"})
				} else {
					require.True(t, diagnostics.HasError())
					assert.Zero(t, writes)
					if tt.orgDenied {
						assert.Contains(t, diagnostics[0].Summary, "read organization")
					} else {
						assert.Contains(t, diagnostics[0].Summary, "must enable pulsar-oidc")
					}
				}
				if _, explicit := tt.legacy["PulsarOIDC"]; explicit {
					for _, request := range requests {
						assert.NotContains(t, request, "/features/")
						assert.NotContains(t, request, "/featuregates/")
					}
				}
			})
		}
	}
}

func TestRoleBindingExistingSubjectsDoNotRequireOIDCFeature(t *testing.T) {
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
						body = &metav1.Status{Status: "Success"}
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

			// Plain bindings and removal of the last pool subject must not need feature permissions.
			require.NoError(t, data.Set("identity_pool_names", []interface{}{}))
			require.NoError(t, data.Set("service_account_names", []interface{}{"existing-sa"}))
			require.False(t, resource.UpdateContext(context.Background(), data, factory).HasError())
			require.False(t, resource.CreateContext(context.Background(), data, factory).HasError())
			assert.Equal(t, 2, writes)
			assert.Zero(t, featureReads)
		})
	}
}
