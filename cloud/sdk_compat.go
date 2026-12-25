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
	cloudv1alpha1 "github.com/streamnative/cloud-api-sdk-go/apis/cloud/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Helpers for checks the provider makes on API objects. The SDK publishes the
// API types without methods, so these live here.

// orgFeatureAuthV2 is the Organization.Spec.CloudFeature key for API key v2.
const orgFeatureAuthV2 = "AuthV2"

// instanceIsServerless reports whether the instance is a serverless instance.
func instanceIsServerless(pi *cloudv1alpha1.PulsarInstance) bool {
	return pi.Spec.Type == cloudv1alpha1.PulsarInstanceTypeServerless
}

// usesUrsaEngine reports whether a PulsarInstance or PulsarCluster runs the Ursa engine.
func usesUrsaEngine(obj metav1.Object) bool {
	return obj.GetAnnotations()[cloudv1alpha1.AnnotationCloudEngine] == cloudv1alpha1.URSAEngine
}

// orgAuthV2Enabled reports whether the organization has API key v2 (AuthV2) enabled.
func orgAuthV2Enabled(o *cloudv1alpha1.Organization) bool {
	return o.Spec.CloudFeature[orgFeatureAuthV2]
}
