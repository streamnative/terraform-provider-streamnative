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
		name       string
		channel    string
		ursa       bool
		serverless bool
		admission  string
		wantError  string
	}{
		{name: "classic preview", channel: "pulsar-5.0-preview"},
		{name: "ursa preview", channel: "pulsar-5.0-preview", ursa: true},
		{name: "classic lts", channel: "lts"},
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
			factory := previewTestFactory{config: &rest.Config{
				Host: "https://cloud.example.test",
				Transport: previewTestTransport(func(req *http.Request) (*http.Response, error) {
					status := http.StatusOK
					var body interface{}
					switch {
					case req.Method == http.MethodGet && req.URL.Path == base+"/pulsarinstances/test-instance":
						body = instance
					case req.Method == http.MethodPost && req.URL.Path == base+"/pulsarclusters":
						created = &cloudv1alpha1.PulsarCluster{}
						require.NoError(t, json.NewDecoder(req.Body).Decode(created))
						assert.Equal(t, tt.channel, created.Spec.ReleaseChannel)
						assert.Equal(t, "test-instance", created.Spec.InstanceName)
						assert.Empty(t, created.Spec.Broker.Image, "the channel resolves the image on the server")
						assert.NotContains(t, created.Annotations, "cloud.streamnative.io/use-oxia-as-metadata")
						assert.NotContains(t, created.Annotations, "cloud.streamnative.io/pulsar-5.0-preview")
						if tt.admission != "" {
							status = http.StatusForbidden
							body = &metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: http.StatusForbidden, Message: tt.admission}
						} else {
							created.Name = "test-cluster"
							created.Status.Conditions = []cloudv1alpha1.Condition{{Type: "Ready", Status: "True"}}
							status, body = http.StatusCreated, created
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
			data := schema.TestResourceDataRaw(t, resourcePulsarCluster().Schema, map[string]interface{}{
				"organization": "test-org", "instance_name": "test-instance", "name": "test-cluster",
				"location": "us-east-2", "release_channel": tt.channel,
			})
			diagnostics := resourcePulsarClusterCreate(context.Background(), data, factory)
			if tt.wantError != "" {
				require.True(t, diagnostics.HasError())
				assert.Contains(t, diagnostics[0].Summary, tt.wantError)
				assert.Empty(t, data.Id())
				if tt.admission == "" {
					assert.Nil(t, created)
				}
			} else {
				require.False(t, diagnostics.HasError(), "%+v", diagnostics)
				assert.Equal(t, "test-org/test-cluster", data.Id())
				assert.Equal(t, tt.channel, data.Get("release_channel"))
				assert.Equal(t, "True", data.Get("ready"))
			}
		})
	}
}
