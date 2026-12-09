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
	"testing"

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
