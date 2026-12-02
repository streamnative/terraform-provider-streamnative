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

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	cloudv1alpha1 "github.com/streamnative/cloud-api-server/pkg/apis/cloud/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	cmdutil "k8s.io/kubectl/pkg/cmd/util"
)

type previewTestFactory struct {
	cmdutil.Factory
	config *rest.Config
}

func (f previewTestFactory) ToRESTConfig() (*rest.Config, error) { return f.config, nil }

type previewTestTransport func(*http.Request) (*http.Response, error)

func (f previewTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPulsarClusterReleaseChannelValidation(t *testing.T) {
	for _, channel := range []string{"lts", "rapid", "pulsar-5.0-preview", "pulsar-5.0", "unknown"} {
		t.Run(channel, func(t *testing.T) {
			diagnostics := resourcePulsarCluster().Validate(terraform.NewResourceConfigRaw(map[string]interface{}{
				"organization": "test-org", "instance_name": "test-instance", "release_channel": channel,
			}))
			assert.Equal(t, channel == "pulsar-5.0" || channel == "unknown", diagnostics.HasError())
		})
	}
}

func TestPulsarClusterPreviewCreate(t *testing.T) {
	for _, tt := range []struct {
		name            string
		channel         string
		ursa            bool
		serverless      bool
		admission       string
		wantError       string
		rewriteChannel  bool
		maintenance     bool
		dropMaintenance bool
	}{
		{name: "classic preview", channel: "pulsar-5.0-preview"},
		{name: "ursa preview", channel: "pulsar-5.0-preview", ursa: true},
		{name: "old ursa admission rewrites preview", channel: "pulsar-5.0-preview", ursa: true, rewriteChannel: true, wantError: "API server did not preserve release_channel"},
		{name: "preview with maintenance window", channel: "pulsar-5.0-preview", maintenance: true},
		{name: "preview with dropped maintenance window", channel: "pulsar-5.0-preview", maintenance: true, dropMaintenance: true, wantError: "maintenance_window is not enabled"},
		{name: "classic lts", channel: "lts"},
		{name: "rapid with maintenance window", channel: "rapid", maintenance: true},
		{name: "ursa rapid", channel: "rapid", ursa: true},
		{name: "ursa lts rejected", channel: "lts", ursa: true, wantError: "release_channel must be rapid or pulsar-5.0-preview for ursa engine"},
		{name: "serverless preview rejected", channel: "pulsar-5.0-preview", serverless: true, wantError: "release_channel must be rapid for serverless instance"},
		{name: "serverless ursa preview rejected", channel: "pulsar-5.0-preview", serverless: true, ursa: true, wantError: "release_channel must be rapid for serverless instance"},
		{name: "preview feature disabled", channel: "pulsar-5.0-preview", admission: `feature "pulsar-5.0-preview" is not enabled for this organization`, wantError: `feature "pulsar-5.0-preview" is not enabled`},
		{name: "oxia feature disabled", channel: "pulsar-5.0-preview", admission: `feature "oxia" is not enabled for this organization`, wantError: `feature "oxia" is not enabled`},
		{name: "existing instance without oxia", channel: "pulsar-5.0-preview", admission: "Pulsar 5.0 preview requires Oxia metadata", wantError: "requires Oxia metadata"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const base = "/apis/cloud.streamnative.io/v1alpha1/namespaces/test-org"
			instance := &cloudv1alpha1.PulsarInstance{
				ObjectMeta: metav1.ObjectMeta{Name: "test-instance", Namespace: "test-org", Annotations: map[string]string{"cloud.streamnative.io/use-oxia-as-metadata": "true"}},
				Spec:       cloudv1alpha1.PulsarInstanceSpec{Type: cloudv1alpha1.PulsarInstanceTypeDedicated},
			}
			if tt.admission == "Pulsar 5.0 preview requires Oxia metadata" {
				delete(instance.Annotations, "cloud.streamnative.io/use-oxia-as-metadata")
			}
			if tt.ursa {
				instance.Annotations[UrsaEngineAnnotation] = UrsaEngineValue
			}
			if tt.serverless {
				instance.Spec.Type = cloudv1alpha1.PulsarInstanceTypeServerless
			}
			var created *cloudv1alpha1.PulsarCluster
			dryRuns, realCreates := 0, 0
			factory := previewTestFactory{config: &rest.Config{
				Host: "https://cloud.example.test",
				Transport: previewTestTransport(func(req *http.Request) (*http.Response, error) {
					status := http.StatusOK
					var body interface{}
					switch {
					case req.Method == http.MethodGet && req.URL.Path == base+"/pulsarinstances/test-instance":
						body = instance
					case req.Method == http.MethodPost && req.URL.Path == base+"/pulsarclusters":
						submitted := &cloudv1alpha1.PulsarCluster{}
						require.NoError(t, json.NewDecoder(req.Body).Decode(submitted))
						assert.Equal(t, tt.channel, submitted.Spec.ReleaseChannel)
						assert.Equal(t, "test-instance", submitted.Spec.InstanceName)
						assert.Empty(t, submitted.Spec.Broker.Image, "the channel resolves the image on the server")
						assert.NotContains(t, submitted.Annotations, "cloud.streamnative.io/use-oxia-as-metadata")
						assert.NotContains(t, submitted.Annotations, "cloud.streamnative.io/pulsar-5.0-preview")
						if req.URL.Query().Get("dryRun") == metav1.DryRunAll {
							dryRuns++
						} else {
							realCreates++
							created = submitted
						}
						if tt.admission != "" {
							status = http.StatusForbidden
							body = &metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: http.StatusForbidden, Message: tt.admission}
						} else {
							if tt.rewriteChannel {
								submitted.Spec.ReleaseChannel = "rapid"
							}
							if tt.dropMaintenance {
								submitted.Spec.MaintenanceWindow = nil
							}
							submitted.Name = "test-cluster"
							submitted.Status.Conditions = []cloudv1alpha1.Condition{{Type: "Ready", Status: "True"}}
							status, body = http.StatusCreated, submitted
						}
					case req.Method == http.MethodGet && req.URL.Path == base+"/pulsarclusters/test-cluster":
						require.NotNil(t, created)
						body = created
					default:
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					}
					encoded, err := json.Marshal(body)
					require.NoError(t, err)
					return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(encoded))), Request: req}, nil
				}),
			}}
			config := map[string]interface{}{
				"organization": "test-org", "instance_name": "test-instance", "name": "test-cluster",
				"location": "us-east-2", "release_channel": tt.channel,
			}
			if tt.maintenance {
				config["maintenance_window"] = []interface{}{map[string]interface{}{
					"recurrence": "0,6",
					"window":     []interface{}{map[string]interface{}{"start_time": "00:00", "duration": "1h"}},
				}}
			}
			data := schema.TestResourceDataRaw(t, resourcePulsarCluster().Schema, config)
			diagnostics := resourcePulsarClusterCreate(context.Background(), data, factory)
			if tt.wantError != "" {
				require.True(t, diagnostics.HasError())
				assert.Contains(t, diagnostics[0].Summary, tt.wantError)
				assert.Empty(t, data.Id())
				assert.Nil(t, created)
				assert.Zero(t, realCreates, "failed validation must not create a cluster")
			} else {
				require.False(t, diagnostics.HasError(), "%+v", diagnostics)
				assert.Equal(t, "test-org/test-cluster", data.Id())
				assert.Equal(t, tt.channel, data.Get("release_channel"))
				assert.Equal(t, "True", data.Get("ready"))
				assert.Equal(t, 1, realCreates)
				if tt.channel == pulsar50PreviewReleaseChannel || tt.maintenance {
					assert.Equal(t, 1, dryRuns, "Preview and maintenance share one admission dry-run")
				} else {
					assert.Zero(t, dryRuns, "ordinary channels do not require a dry-run")
				}
				if tt.channel == pulsar50PreviewReleaseChannel {
					// Import starts without the channel from the creation configuration.
					fresh := schema.TestResourceDataRaw(t, resourcePulsarCluster().Schema, nil)
					fresh.SetId(data.Id())
					require.Equal(t, "rapid", fresh.Get("release_channel"))
					imported, err := resourcePulsarCluster().Importer.StateContext(context.Background(), fresh, factory)
					require.NoError(t, err)
					require.Len(t, imported, 1)
					assert.Equal(t, pulsar50PreviewReleaseChannel, imported[0].Get("release_channel"))
				}
			}
		})
	}
}
