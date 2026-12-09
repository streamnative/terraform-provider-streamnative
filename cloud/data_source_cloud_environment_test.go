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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	cmdutil "k8s.io/kubectl/pkg/cmd/util"
)

func TestCloudEnvironmentDataSourceSelfHosted(t *testing.T) {
	const path = "/apis/cloud.streamnative.io/v1alpha1/namespaces/o-example/cloudenvironments/"
	environments := map[string]string{
		"self-hosted": `{
			"apiVersion":"cloud.streamnative.io/v1alpha1",
			"kind":"CloudEnvironment",
			"metadata":{"namespace":"o-example","name":"self-hosted"},
			"spec":{"cloudConnectionName":"customer-aws","region":"us-east-2"},
			"status":{"selfHosted":{
				"vmTenantID":"42",
				"vminsertURL":"https://vminsert.example.com",
				"vminsertAudience":"vminsert-example",
				"lokiBucket":"loki-example",
				"lokiBucketRegion":"us-east-2",
				"lokiBucketAccountID":"123456789012"
			}}
		}`,
		"managed": `{
			"apiVersion":"cloud.streamnative.io/v1alpha1",
			"kind":"CloudEnvironment",
			"metadata":{"namespace":"o-example","name":"managed"},
			"spec":{"cloudConnectionName":"customer-aws","region":"us-east-2"}
		}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := environments[r.URL.Path[len(path):]]
		if r.Method != http.MethodGet || !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(body))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	factory := cloudEnvironmentTestFactory{config: &rest.Config{Host: server.URL}}
	read := func(name string) *schema.ResourceData {
		source := dataSourceCloudEnvironment()
		data := schema.TestResourceDataRaw(t, source.Schema, map[string]interface{}{
			"organization": "o-example",
			"name":         name,
		})
		require.Empty(t, source.ReadContext(context.Background(), data, factory))
		return data
	}

	data := read("self-hosted")
	assert.Equal(t, "o-example/self-hosted", data.Id())
	assert.Equal(t, "customer-aws", data.Get("cloud_connection_name"))
	assert.Equal(t, []interface{}{map[string]interface{}{
		"vm_tenant_id":           "42",
		"vminsert_url":           "https://vminsert.example.com",
		"vminsert_audience":      "vminsert-example",
		"loki_bucket":            "loki-example",
		"loki_bucket_region":     "us-east-2",
		"loki_bucket_account_id": "123456789012",
	}}, data.Get("self_hosted"))

	data = read("managed")
	assert.Equal(t, "us-east-2", data.Get("region"))
	assert.Empty(t, data.Get("self_hosted"))
}

type cloudEnvironmentTestFactory struct {
	cmdutil.Factory
	config *rest.Config
}

func (f cloudEnvironmentTestFactory) ToRESTConfig() (*rest.Config, error) {
	return f.config, nil
}
