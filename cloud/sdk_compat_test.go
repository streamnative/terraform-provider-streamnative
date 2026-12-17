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

	cloudv1alpha1 "github.com/streamnative/cloud-api-sdk-go/apis/cloud/v1alpha1"
	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestInstanceIsServerless(t *testing.T) {
	for typ, want := range map[cloudv1alpha1.PulsarInstanceType]bool{
		cloudv1alpha1.PulsarInstanceTypeServerless: true,
		"":          false,
		"dedicated": false,
		"byoc":      false,
	} {
		pi := &cloudv1alpha1.PulsarInstance{Spec: cloudv1alpha1.PulsarInstanceSpec{Type: typ}}
		assert.Equal(t, want, instanceIsServerless(pi), "type %q", typ)
	}
}

func TestUsesUrsaEngine(t *testing.T) {
	for _, tt := range []struct {
		annotations map[string]string
		want        bool
	}{
		{map[string]string{"cloud.streamnative.io/engine": "ursa"}, true},
		{map[string]string{"cloud.streamnative.io/engine": "classic"}, false},
		{map[string]string{"cloud.streamnative.io/engine": "URSA"}, false},
		{map[string]string{}, false},
		{nil, false},
	} {
		meta := metav1.ObjectMeta{Annotations: tt.annotations}
		assert.Equal(t, tt.want, usesUrsaEngine(&cloudv1alpha1.PulsarInstance{ObjectMeta: meta}), "instance %v", tt.annotations)
		assert.Equal(t, tt.want, usesUrsaEngine(&cloudv1alpha1.PulsarCluster{ObjectMeta: meta}), "cluster %v", tt.annotations)
	}
}

func TestOrgAuthV2Enabled(t *testing.T) {
	for _, tt := range []struct {
		features map[string]bool
		want     bool
	}{
		{map[string]bool{"AuthV2": true}, true},
		{map[string]bool{"AuthV2": false}, false},
		{map[string]bool{"Other": true}, false},
		{nil, false},
	} {
		org := &cloudv1alpha1.Organization{Spec: cloudv1alpha1.OrganizationSpec{CloudFeature: tt.features}}
		assert.Equal(t, tt.want, orgAuthV2Enabled(org), "features %v", tt.features)
	}
}
