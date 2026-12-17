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
	"fmt"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	cloudv1alpha1 "github.com/streamnative/cloud-api-sdk-go/apis/cloud/v1alpha1"
	cloudclient "github.com/streamnative/cloud-api-sdk-go/clientset/versioned"
)

func init() {
	if err := cloudv1alpha1.AddToScheme(scheme.Scheme); err != nil {
		panic(err)
	}
}

// providerMeta is what the provider's ConfigureContextFunc returns: the
// rest.Config for the Cloud API, with its token source.
type providerMeta struct {
	restConfig *rest.Config
}

// ToRESTConfig returns a copy of the provider's rest.Config.
func (m *providerMeta) ToRESTConfig() (*rest.Config, error) {
	return rest.CopyConfig(m.restConfig), nil
}

// restConfigGetter is implemented by providerMeta.
type restConfigGetter interface {
	ToRESTConfig() (*rest.Config, error)
}

func getFactoryFromMeta(meta interface{}) restConfigGetter {
	return meta.(restConfigGetter)
}

func getClientSet(factory restConfigGetter) (*cloudclient.Clientset, error) {
	config, err := factory.ToRESTConfig()
	if err != nil {
		return nil, fmt.Errorf("ToRESTConfig: %v", err)
	}
	clientSet, err := cloudclient.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("ClientSet NewForConfig: %v", err)
	}
	return clientSet, nil
}

func getDynamicClient(factory restConfigGetter) (dynamic.Interface, error) {
	config, err := factory.ToRESTConfig()
	if err != nil {
		return nil, fmt.Errorf("ToRESTConfig: %v", err)
	}

	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("DynamicClient NewForConfig: %v", err)
	}
	return dynamicClient, nil
}
