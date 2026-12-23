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
	"os"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/streamnative/terraform-provider-streamnative/internal/workload"
	"k8s.io/client-go/rest"
)

func oidcOption(name, description string) *schema.Schema {
	env := "STREAMNATIVE_OIDC_" + name
	return &schema.Schema{
		Type:        schema.TypeString,
		Optional:    true,
		DefaultFunc: schema.EnvDefaultFunc(env, nil),
		Description: description + " Environment: " + env + ".",
	}
}

func workloadConfig(d *schema.ResourceData) (workload.Config, bool) {
	if len(d.Get("workload_identity").([]interface{})) == 0 {
		return workload.Config{}, false
	}
	cfg := workload.Config{
		Provider:  d.Get("workload_identity.0.provider").(string),
		TokenFile: d.Get("workload_identity.0.token_file").(string),
		TokenEnv:  d.Get("workload_identity.0.token_env").(string),
		Audience:  d.Get("workload_identity.0.audience").(string),
		Issuer:    d.Get("workload_identity.0.issuer").(string),
		Scope:     d.Get("workload_identity.0.scope").(string),
	}
	if cfg.Provider == "" && (cfg.TokenEnv != "" || (cfg.TokenFile == "" && os.Getenv(workload.EnvOIDCToken) != "")) {
		cfg.Provider = "env"
	}
	return cfg, true
}

type workloadClient struct{ config *rest.Config }

func (c workloadClient) ToRESTConfig() (*rest.Config, error) { return rest.CopyConfig(c.config), nil }

func configureWorkload(server string, cfg workload.Config) (interface{}, diag.Diagnostics) {
	wrap, err := workload.NewTransport(server, cfg)
	if err != nil {
		return nil, diag.FromErr(err)
	}
	return workloadClient{&rest.Config{Host: server, WrapTransport: wrap}}, nil
}
