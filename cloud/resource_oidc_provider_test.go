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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sschema "k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	cmdutil "k8s.io/kubectl/pkg/cmd/util"
)

func TestOIDCProviderCreateAndImport(t *testing.T) {
	const collection = "/apis/cloud.streamnative.io/v1alpha1/namespaces/o-example/oidcproviders"
	const discoveryURL = "https://oidc.eks.us-east-2.amazonaws.com/id/EXAMPLE"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			assert.Equal(t, collection, r.URL.Path)
			assert.Equal(t, "Strict", r.URL.Query().Get("fieldValidation"))
			var provider unstructured.Unstructured
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&provider)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			assert.Equal(t, "OIDCProvider", provider.GetKind())
			assert.Equal(t, "o-example", provider.GetNamespace())
			assert.Equal(t, "customer-eks", provider.GetName())
			assert.Equal(t, map[string]interface{}{
				"cloudEnvironmentName": "customer-a",
				"description":          "Customer data plane",
				"discoveryUrl":         discoveryURL,
			}, provider.Object["spec"])
			w.WriteHeader(http.StatusCreated)
			assert.NoError(t, json.NewEncoder(w).Encode(&provider))
		case http.MethodGet:
			assert.Equal(t, collection+"/customer-eks", r.URL.Path)
			_, err := w.Write([]byte(`{
				"apiVersion":"cloud.streamnative.io/v1alpha1",
				"kind":"OIDCProvider",
				"metadata":{"namespace":"o-example","name":"customer-eks"},
				"spec":{"cloudEnvironmentName":"customer-a","description":"Customer data plane","discoveryUrl":"` + discoveryURL + `"}
			}`))
			assert.NoError(t, err)
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)

	ctx := context.Background()
	resource := resourceOIDCProvider()
	factory := oidcProviderTestFactory{config: &rest.Config{Host: server.URL}}
	config := map[string]interface{}{
		"organization":           "o-example",
		"name":                   "customer-eks",
		"cloud_environment_name": "customer-a",
		"description":            "Customer data plane",
		"discovery_url":          discoveryURL,
	}
	data := schema.TestResourceDataRaw(t, resource.Schema, config)
	require.Empty(t, resource.CreateContext(ctx, data, factory))
	require.Equal(t, "o-example/customer-eks", data.Id())

	importData := resource.Data(nil)
	importData.SetId(data.Id())
	imported, err := resource.Importer.StateContext(ctx, importData, factory)
	require.NoError(t, err)
	require.Len(t, imported, 1)
	require.Empty(t, resource.ReadContext(ctx, imported[0], factory))
	for attribute, expected := range config {
		assert.Equal(t, expected, imported[0].Get(attribute), attribute)
	}
}

func TestOIDCProviderDiscoveryURLChange(t *testing.T) {
	for _, environment := range []string{"", "customer-a"} {
		name := "federation"
		if environment != "" {
			name = "dataplane"
		}
		t.Run(name, func(t *testing.T) {
			state := &terraform.InstanceState{
				ID: "o-example/customer-eks",
				Attributes: map[string]string{
					"organization":           "o-example",
					"name":                   "customer-eks",
					"discovery_url":          "https://issuer.example.com/old",
					"cloud_environment_name": environment,
				},
			}
			config := terraform.NewResourceConfigRaw(map[string]interface{}{
				"organization":           "o-example",
				"name":                   "customer-eks",
				"discovery_url":          "https://issuer.example.com/new",
				"cloud_environment_name": environment,
			})
			diff, err := resourceOIDCProvider().SimpleDiff(context.Background(), state, config, nil)
			require.NoError(t, err)
			require.Contains(t, diff.Attributes, "discovery_url")
			assert.Equal(t, environment != "", diff.Attributes["discovery_url"].RequiresNew)
		})
	}
}

func TestOIDCProviderConfigureDeletionDelegation(t *testing.T) {
	resource := resourceOIDCProvider()
	config := map[string]interface{}{
		"organization":                  "o-example",
		"name":                          "customer-eks",
		"discovery_url":                 "https://oidc.eks.us-east-2.amazonaws.com/id/EXAMPLE",
		"delete_with_cloud_environment": true,
	}
	_, err := resource.SimpleDiff(t.Context(), nil, terraform.NewResourceConfigRaw(config), nil)
	require.ErrorContains(t, err, "delete_with_cloud_environment requires cloud_environment_name")

	config["cloud_environment_name"] = "customer-a"
	state := &terraform.InstanceState{
		ID: "o-example/customer-eks",
		Attributes: map[string]string{
			"id":                            "o-example/customer-eks",
			"organization":                  "o-example",
			"name":                          "customer-eks",
			"discovery_url":                 "https://oidc.eks.us-east-2.amazonaws.com/id/EXAMPLE",
			"cloud_environment_name":        "customer-a",
			"delete_with_cloud_environment": "true",
		},
	}
	config["delete_with_cloud_environment"] = false
	config["discovery_url"] = "https://oidc.eks.us-east-2.amazonaws.com/id/NEW"
	_, err = resource.SimpleDiff(t.Context(), state, terraform.NewResourceConfigRaw(config), nil)
	require.ErrorContains(t, err, "apply delete_with_cloud_environment = false in a separate step")

	config["name"] = "another-provider"
	diff, err := resource.SimpleDiff(t.Context(), state, terraform.NewResourceConfigRaw(config), nil)
	require.NoError(t, err)
	require.True(t, diff.RequiresNew())

	config["name"] = "customer-eks"
	config["discovery_url"] = state.Attributes["discovery_url"]
	config["cloud_environment_name"] = "customer-b"
	_, err = resource.SimpleDiff(t.Context(), state, terraform.NewResourceConfigRaw(config), nil)
	require.ErrorContains(t, err, "apply delete_with_cloud_environment = false in a separate step")

	config["cloud_environment_name"] = "customer-a"
	diff, err = resource.SimpleDiff(t.Context(), state, terraform.NewResourceConfigRaw(config), nil)
	require.NoError(t, err)
	require.False(t, diff.RequiresNew())
	result, diags := resource.Apply(t.Context(), state, diff, nil)
	require.Empty(t, diags)
	require.NotNil(t, result)
	assert.Equal(t, "false", result.Attributes["delete_with_cloud_environment"])

	config["discovery_url"] = "https://oidc.eks.us-east-2.amazonaws.com/id/NEW"
	diff, err = resource.SimpleDiff(t.Context(), result, terraform.NewResourceConfigRaw(config), nil)
	require.NoError(t, err)
	require.True(t, diff.RequiresNew())
}

func TestOIDCProviderDelete(t *testing.T) {
	const organization = "o-example"
	const name = "customer-eks"
	const environment = "customer-a"
	const resourceID = organization + "/" + name
	const base = "/apis/cloud.streamnative.io/v1alpha1/namespaces/" + organization + "/"
	const associated = "OIDCProvider is still associated with CloudEnvironment " + organization + "/" + environment
	groupResource := k8sschema.GroupResource{Group: "cloud.streamnative.io", Resource: "oidcproviders"}
	forbidden := func(message string) *apierrors.StatusError {
		return apierrors.NewForbidden(groupResource, name, errors.New(message))
	}
	notFound := apierrors.NewNotFound(groupResource, name)
	for _, tc := range []struct {
		name           string
		status         *apierrors.StatusError
		optOut         bool
		unassociated   bool
		connectionType string
		recreated      bool
		referenced     bool
		listDenied     bool
		checkError     string
		wantWarning    bool
		wantError      bool
		wantPoll       bool
	}{
		{name: "active environment", status: forbidden(associated), wantWarning: true},
		{name: "regular AWS", status: forbidden(associated), connectionType: "aws", checkError: "aws-selfhosted"},
		{name: "GCP", status: forbidden(associated), connectionType: "gcp", checkError: "aws-selfhosted"},
		{name: "recreated environment", status: forbidden(associated), recreated: true, checkError: "CloudEnvironment UID"},
		{name: "active environment and basic IdentityPool", status: forbidden(associated), referenced: true, checkError: "IdentityPool o-example/identity"},
		{name: "cannot check IdentityPools", status: forbidden(associated), listDenied: true, checkError: "list IdentityPools"},
		{name: "pool member", status: forbidden("OIDCProvider is still used by PoolMember o-example/customer-a"), wantWarning: true},
		{name: "desired state cleanup", status: forbidden("PoolMember o-example/customer-a still has DataPlaneDesiredState records"), wantWarning: true},
		{name: "opt-in absent", status: forbidden(associated), optOut: true, wantError: true},
		{name: "environment absent", status: forbidden(associated), unassociated: true, wantError: true},
		{name: "other environment", status: forbidden("OIDCProvider is still associated with CloudEnvironment o-example/customer-ab"), wantError: true},
		{name: "IdentityPool reference", status: forbidden("OIDCProvider is still referenced by IdentityPool o-example/identity"), wantError: true},
		{name: "authorization denied", status: forbidden("User cannot delete resource oidcproviders"), wantError: true},
		{name: "wrong status code", status: apierrors.NewConflict(groupResource, name, errors.New(associated)), wantError: true},
		{name: "already deleted", status: notFound},
		{name: "delete accepted", wantPoll: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleteRequests, getRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var status metav1.Status
				switch r.Method {
				case http.MethodDelete:
					assert.Equal(t, base+"oidcproviders/"+name, r.URL.Path)
					deleteRequests.Add(1)
					if tc.status != nil {
						status = tc.status.ErrStatus
					} else {
						status = metav1.Status{Status: metav1.StatusSuccess, Code: http.StatusOK}
					}
				case http.MethodGet:
					getRequests.Add(1)
					switch r.URL.Path {
					case base + "cloudenvironments/" + environment:
						fmt.Fprint(w, `{"apiVersion":"cloud.streamnative.io/v1alpha1","kind":"CloudEnvironment","metadata":{"uid":"env-uid"},"spec":{"cloudConnectionName":"connection"}}`)
						return
					case base + "cloudconnections/connection":
						connectionType := tc.connectionType
						if connectionType == "" {
							connectionType = "aws-selfhosted"
						}
						fmt.Fprintf(w, `{"apiVersion":"cloud.streamnative.io/v1alpha1","kind":"CloudConnection","spec":{"type":%q}}`, connectionType)
						return
					case base + "oidcproviders/" + name:
						if tc.wantPoll {
							status = notFound.ErrStatus
							break
						}
						uid := "env-uid"
						if tc.recreated {
							uid = "old-uid"
						}
						fmt.Fprintf(w, `{"apiVersion":"cloud.streamnative.io/v1alpha1","kind":"OIDCProvider","spec":{"cloudEnvironmentName":"customer-a"},"status":{"cloudEnvironmentUID":%q}}`, uid)
						return
					case base + "identitypools":
						if tc.listDenied {
							status = forbidden("cannot list identitypools").ErrStatus
							break
						}
						if tc.referenced && r.URL.Query().Get("continue") == "" {
							fmt.Fprint(w, `{"apiVersion":"cloud.streamnative.io/v1alpha1","kind":"IdentityPoolList","metadata":{"continue":"next"},"items":[]}`)
							return
						}
						provider := "other"
						if tc.referenced {
							assert.Equal(t, "next", r.URL.Query().Get("continue"))
							provider = name
						}
						fmt.Fprintf(w, `{"apiVersion":"cloud.streamnative.io/v1alpha1","kind":"IdentityPoolList","items":[{"metadata":{"name":"identity"},"spec":{"authType":"basic","providerName":%q}}]}`, provider)
						return
					default:
						t.Errorf("unexpected GET %s", r.URL.Path)
						w.WriteHeader(http.StatusNotFound)
						return
					}
				default:
					t.Errorf("unexpected method %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				status.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}
				w.WriteHeader(int(status.Code))
				assert.NoError(t, json.NewEncoder(w).Encode(status))
			}))
			t.Cleanup(server.Close)
			factory := oidcProviderTestFactory{config: &rest.Config{Host: server.URL}}
			state := &terraform.InstanceState{
				ID: resourceID,
				Attributes: map[string]string{
					"id":            resourceID,
					"organization":  organization,
					"name":          name,
					"discovery_url": "https://oidc.eks.us-east-2.amazonaws.com/id/EXAMPLE",
				},
			}
			if !tc.unassociated {
				state.Attributes["cloud_environment_name"] = environment
			}
			if !tc.optOut {
				state.Attributes["delete_with_cloud_environment"] = "true"
			}

			result, diags := resourceOIDCProvider().Apply(t.Context(), state, &terraform.InstanceDiff{Destroy: true}, factory)

			assert.EqualValues(t, 1, deleteRequests.Load())
			if tc.wantPoll {
				assert.EqualValues(t, 1, getRequests.Load())
			} else if tc.wantWarning {
				assert.EqualValues(t, 4, getRequests.Load())
			} else if tc.checkError == "" {
				assert.Zero(t, getRequests.Load())
			}
			switch {
			case tc.wantError || tc.checkError != "":
				require.True(t, diags.HasError(), "%v", diags)
				if tc.checkError != "" {
					assert.Contains(t, diags[0].Summary, tc.checkError)
				}
				require.NotNil(t, result)
				assert.Equal(t, resourceID, result.ID)
			case tc.wantWarning:
				require.False(t, diags.HasError(), "%v", diags)
				require.Len(t, diags, 1)
				assert.Equal(t, diag.Warning, diags[0].Severity)
				assert.Contains(t, diags[0].Detail, tc.status.ErrStatus.Message)
				assert.Nil(t, result)
			default:
				assert.Empty(t, diags)
				assert.Nil(t, result)
			}
		})
	}
}

type oidcProviderTestFactory struct {
	cmdutil.Factory
	config *rest.Config
}

func (f oidcProviderTestFactory) ToRESTConfig() (*rest.Config, error) {
	return f.config, nil
}
