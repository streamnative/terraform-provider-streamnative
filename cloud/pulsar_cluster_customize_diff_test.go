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
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

func TestClearServerlessLakehouseStorageDiff(t *testing.T) {
	resource := &schema.Resource{
		Schema: map[string]*schema.Schema{
			"lakehouse_storage_enabled": {
				Type:     schema.TypeBool,
				Optional: true,
				Computed: true,
			},
		},
		CustomizeDiff: func(ctx context.Context, diff *schema.ResourceDiff, meta interface{}) error {
			clearServerlessLakehouseStorageDiff(ctx, diff)
			return nil
		},
	}

	state := &terraform.InstanceState{
		ID: "org/cluster",
		Attributes: map[string]string{
			"id":                        "org/cluster",
			"lakehouse_storage_enabled": "true",
		},
	}
	config := terraform.NewResourceConfigRaw(map[string]interface{}{
		"lakehouse_storage_enabled": false,
	})

	instanceDiff, err := resource.SimpleDiff(context.Background(), state, config, nil)
	require.NoError(t, err)
	assert.Empty(t, instanceDiff.Attributes)
}

func TestServerlessPreviewPlan(t *testing.T) {
	for _, nameConfigured := range []bool{false, true} {
		for _, channel := range []string{"rapid", pulsar50PreviewReleaseChannel} {
			t.Run(fmt.Sprintf("name=%t/channel=%s", nameConfigured, channel), func(t *testing.T) {
				state := &terraform.InstanceState{
					ID: "org/cluster",
					Attributes: map[string]string{
						"id": "org/cluster", "organization": "org", "name": "cluster",
						"instance_name": "instance", "type": "serverless", "release_channel": "rapid",
					},
				}
				config := map[string]interface{}{
					"organization": "org", "instance_name": "instance", "release_channel": channel,
				}
				if nameConfigured {
					config["name"] = "cluster"
				}
				// A Serverless parent also exercises the existing lakehouse diff suppression.
				factory := previewTestFactory{config: &rest.Config{
					Host: "https://cloud.example.test",
					Transport: previewTestTransport(func(req *http.Request) (*http.Response, error) {
						require.Equal(t, http.MethodGet, req.Method)
						require.Equal(t, "/apis/cloud.streamnative.io/v1alpha1/namespaces/org/pulsarinstances/instance", req.URL.Path)
						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"spec":{"type":"serverless"}}`)), Request: req}, nil
					}),
				}}
				_, err := resourcePulsarCluster().SimpleDiff(context.Background(), state, terraform.NewResourceConfigRaw(config), factory)
				if channel == pulsar50PreviewReleaseChannel {
					require.ErrorContains(t, err, "release_channel must be rapid for serverless instance")
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}
