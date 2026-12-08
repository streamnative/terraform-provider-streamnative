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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

type oidcProviderTestFactory struct {
	cmdutil.Factory
	config *rest.Config
}

func (f oidcProviderTestFactory) ToRESTConfig() (*rest.Config, error) {
	return f.config, nil
}
