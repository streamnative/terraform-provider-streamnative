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
	"encoding/json"
	"testing"

	ctyjson "github.com/hashicorp/go-cty/cty/json"
	"github.com/hashicorp/go-cty/cty/msgpack"
	"github.com/hashicorp/terraform-plugin-go/tfprotov5"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	cloudapi "github.com/streamnative/cloud-api-server/pkg/apis/cloud"
	"github.com/streamnative/cloud-api-server/pkg/apis/cloud/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestManagedSecretStateMigration(t *testing.T) {
	for _, tc := range []struct {
		name        string
		annotations map[string]string
		priorData   map[string]interface{}
		priorInput  map[string]interface{}
		remoteData  map[string]string
		wantInput   map[string]interface{}
	}{
		{
			name:       "matching legacy plaintext seeds the baseline",
			priorData:  map[string]interface{}{"token": "sample", "literal": "YWJj"},
			remoteData: map[string]string{"token": "sample", "literal": "YWJj"},
			wantInput:  map[string]interface{}{"token": "sample", "literal": "YWJj"},
		},
		{
			name:       "changed plaintext does not seed the baseline",
			priorData:  map[string]interface{}{"token": "old"},
			remoteData: map[string]string{"token": "new"},
		},
		{
			name:        "matching plaintext with text encodings seeds the baseline",
			annotations: map[string]string{"cloud.streamnative.io/secret-data-encodings": `{"token":"string"}`},
			priorData:   map[string]interface{}{"token": "sample"},
			remoteData:  map[string]string{"token": "sample"},
			wantInput:   map[string]interface{}{"token": "sample"},
		},
		{
			name:        "binary encoding is ineligible",
			annotations: map[string]string{"cloud.streamnative.io/secret-data-encodings": `{"token":"binary"}`},
			priorData:   map[string]interface{}{"token": "sample"},
			remoteData:  map[string]string{"token": "sample"},
		},
		{
			name:       "saved baseline follows observed plaintext drift",
			priorData:  map[string]interface{}{"token": "old"},
			priorInput: map[string]interface{}{"token": "old"},
			remoteData: map[string]string{"token": "rotated"},
			wantInput:  map[string]interface{}{"token": "rotated"},
		},
		{
			name:       "missing prior state does not seed the baseline",
			remoteData: map[string]string{"token": "sample"},
		},
		{
			name:        "encrypted state preserves the baseline",
			annotations: map[string]string{cloudapi.AnnotationSecretEncryption: "true"},
			priorData:   map[string]interface{}{"token": "sample"},
			priorInput:  map[string]interface{}{"token": "sample"},
			remoteData:  map[string]string{"token": "fixture-ciphertext"},
			wantInput:   map[string]interface{}{"token": "sample"},
		},
		{
			name:        "encrypted state without a baseline does not copy ciphertext",
			annotations: map[string]string{cloudapi.AnnotationSecretEncryption: "true"},
			priorData:   map[string]interface{}{"token": "fixture-ciphertext"},
			remoteData:  map[string]string{"token": "fixture-ciphertext"},
		},
		{
			name:        "partial encryption metadata prevents capture",
			annotations: map[string]string{cloudapi.AnnotationKMSEncryptedDEK: "fixture-dek"},
			priorData:   map[string]interface{}{"token": "sample"},
			remoteData:  map[string]string{"token": "sample"},
		},
		{
			name:        "ambiguous legacy encryption marker prevents capture",
			annotations: map[string]string{"cloud.streamnative.io/encrypted": "true"},
			priorData:   map[string]interface{}{"token": "sample"},
			remoteData:  map[string]string{"token": "sample"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := resourceSecret().TestResourceData()
			d.SetId("org/credentials")
			if tc.priorData != nil {
				require.NoError(t, d.Set("data", tc.priorData))
			}
			if tc.priorInput != nil {
				require.NoError(t, d.Set("string_data", tc.priorInput))
			}
			secret := &v1alpha1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "credentials",
					Namespace:   "org",
					Annotations: tc.annotations,
				},
				Data: tc.remoteData,
			}

			require.False(t, setManagedSecretState(d, secret).HasError())
			input, ok := d.GetOk("string_data")
			require.Equal(t, tc.wantInput != nil, ok)
			if ok {
				require.Equal(t, tc.wantInput, input)
			}
			require.Equal(t, tc.remoteData, convertToStringMap(d.Get("data").(map[string]interface{})))
			require.Equal(t, "org/credentials", d.Id())
		})
	}
}

func TestSecretStateMigrationPlan(t *testing.T) {
	empty := map[string]string{}
	original := map[string]string{"token": "original"}
	rotated := map[string]string{"token": "rotated"}
	explicitlyEmpty := map[string]string{"token": ""}
	for _, tc := range []struct {
		name         string
		priorData    map[string]string
		priorString  map[string]string
		configData   map[string]string
		configString map[string]string
		proposed     map[string]string
		refreshEmpty bool
		wantReplace  bool
	}{
		{name: "omitted string_data on empty legacy state", priorData: empty, configData: empty},
		{name: "switch from empty data after refreshing plaintext", priorData: empty, configString: empty, proposed: empty, refreshEmpty: true},
		{name: "switch from an empty baseline after encryption", priorData: empty, priorString: empty, configString: empty, proposed: empty},
		{name: "omitted string_data when no baseline was captured", priorData: original, configData: original},
		{name: "migrate matching text with a saved baseline", priorData: original, priorString: original, configString: original, proposed: original},
		{name: "current plaintext value after drift", priorData: rotated, priorString: rotated, configString: rotated, proposed: rotated},
		{name: "stale plaintext value after drift", priorData: rotated, priorString: rotated, configString: original, proposed: original, wantReplace: true},
		{name: "explicit empty is a value change", priorData: original, priorString: original, configString: explicitlyEmpty, proposed: explicitlyEmpty, wantReplace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource := resourceSecret()
			stateType := resource.CoreConfigSchema().ImpliedType()
			newValue := func(values map[string]interface{}) *tfprotov5.DynamicValue {
				t.Helper()
				payload, err := json.Marshal(values)
				require.NoError(t, err)
				value, err := ctyjson.Unmarshal(payload, stateType)
				require.NoError(t, err)
				encoded, err := msgpack.Marshal(value, stateType)
				require.NoError(t, err)
				return &tfprotov5.DynamicValue{MsgPack: encoded}
			}
			resource.ReadContext = func(_ context.Context, d *schema.ResourceData, _ interface{}) diag.Diagnostics {
				return setManagedSecretState(d, &v1alpha1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "secret", Namespace: "org"},
				})
			}
			server := schema.NewGRPCProviderServer(&schema.Provider{ResourcesMap: map[string]*schema.Resource{
				"streamnative_secret": resource,
			}})
			priorState := newValue(map[string]interface{}{
				"id": "org/secret", "organization": "org", "name": "secret",
				"data": tc.priorData, "string_data": tc.priorString,
			})
			if tc.refreshEmpty {
				refreshed, err := server.ReadResource(t.Context(), &tfprotov5.ReadResourceRequest{
					TypeName: "streamnative_secret", CurrentState: priorState,
				})
				require.NoError(t, err)
				require.Empty(t, refreshed.Diagnostics)
				state, err := msgpack.Unmarshal(refreshed.NewState.MsgPack, stateType)
				require.NoError(t, err)
				input := state.GetAttr("string_data")
				require.False(t, input.IsNull())
				require.Zero(t, input.LengthInt())
				priorState = refreshed.NewState
			}
			result, err := server.PlanResourceChange(t.Context(), &tfprotov5.PlanResourceChangeRequest{
				TypeName:   "streamnative_secret",
				PriorState: priorState,
				Config: newValue(map[string]interface{}{
					"organization": "org", "name": "secret", "data": tc.configData, "string_data": tc.configString,
				}),
				ProposedNewState: newValue(map[string]interface{}{
					"id": "org/secret", "organization": "org", "name": "secret",
					"data": tc.priorData, "string_data": tc.proposed,
				}),
			})
			require.NoError(t, err)
			for _, diagnostic := range result.Diagnostics {
				require.NotEqual(t, tfprotov5.DiagnosticSeverityError, diagnostic.Severity, "%s: %s", diagnostic.Summary, diagnostic.Detail)
			}
			if tc.wantReplace {
				require.NotEmpty(t, result.RequiresReplace)
				require.Contains(t, result.RequiresReplace[0].String(), "string_data")
			} else {
				require.Empty(t, result.RequiresReplace)
			}
		})
	}
}
