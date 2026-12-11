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
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/streamnative/cloud-api-server/pkg/apis/cloud/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// selfHostedFields maps the self_hosted attributes to the fields of status.selfHosted.
var selfHostedFields = map[string]string{
	"vm_tenant_id":           "vmTenantID",
	"vminsert_url":           "vminsertURL",
	"vminsert_audience":      "vminsertAudience",
	"loki_bucket":            "lokiBucket",
	"loki_bucket_region":     "lokiBucketRegion",
	"loki_bucket_account_id": "lokiBucketAccountID",
}

func dataSourceCloudEnvironment() *schema.Resource {
	return &schema.Resource{
		ReadContext: dataSourceCloudEnvironmentRead,
		Importer: &schema.ResourceImporter{
			StateContext: func(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
				organizationInstance := strings.Split(d.Id(), "/")
				_ = d.Set("organization", organizationInstance[0])
				_ = d.Set("name", organizationInstance[1])
				err := resourceCloudEnvironmentRead(ctx, d, meta)
				if err.HasError() {
					return nil, fmt.Errorf("import %q: %s", d.Id(), err[0].Summary)
				}
				return []*schema.ResourceData{d}, nil
			},
		},
		Schema: map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Required:     true,
				Description:  descriptions["cloud_environment_name"],
				ValidateFunc: validateNotBlank,
			},
			"organization": {
				Type:         schema.TypeString,
				Required:     true,
				Description:  descriptions["organization"],
				ValidateFunc: validateNotBlank,
			},
			"region": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions["region"],
			},
			"cloud_connection_name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions["cloud_connection_name"],
			},
			"network": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["network"],
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"id": {
							Type:     schema.TypeString,
							Optional: true,
						},
						"cidr": {
							Type:     schema.TypeString,
							Optional: true,
						},
						"subnet_cidr": {
							Type:     schema.TypeString,
							Optional: true,
						},
					},
				},
			},
			"default_gateway": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["default_gateway"],
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"access": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: descriptions["default_gateway_access"],
						},
						"private_service": {
							Type:        schema.TypeList,
							Optional:    true,
							Description: descriptions["default_gateway_private_service"],
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"allowed_ids": {
										Type:        schema.TypeList,
										Optional:    true,
										Description: descriptions["default_gateway_allowed_ids"],
										Elem: &schema.Schema{
											Type: schema.TypeString,
										},
									},
								},
							},
						},
					},
				},
			},
			"private_service_ids": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["default_gateway_private_service_ids"],
				Elem: &schema.Schema{
					Type: schema.TypeString,
				},
			},
			"self_hosted": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["cloud_environment_self_hosted"],
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"vm_tenant_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["self_hosted_vm_tenant_id"],
						},
						"vminsert_url": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["self_hosted_vminsert_url"],
						},
						"vminsert_audience": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["self_hosted_vminsert_audience"],
						},
						"loki_bucket": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["self_hosted_loki_bucket"],
						},
						"loki_bucket_region": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["self_hosted_loki_bucket_region"],
						},
						"loki_bucket_account_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["self_hosted_loki_bucket_account_id"],
						},
					},
				},
			},
		},
	}
}

func dataSourceCloudEnvironmentRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	namespace := d.Get("organization").(string)
	name := d.Get("name").(string)
	// The dynamic client keeps status fields that the vendored API types do not know yet, such as status.selfHosted.
	client, err := getDynamicClient(getFactoryFromMeta(meta))
	if err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_INIT_CLIENT_ON_READ_CLOUD_ENVIRONMENT: %w", err))
	}
	object, err := client.Resource(v1alpha1.SchemeGroupVersion.WithResource("cloudenvironments")).
		Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(fmt.Errorf("ERROR_READ_CLOUD_ENVIRONMENT: %w", err))
	}
	cloudEnvironment := &v1alpha1.CloudEnvironment{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, cloudEnvironment); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_READ_CLOUD_ENVIRONMENT: %w", err))
	}

	_ = d.Set("name", cloudEnvironment.Name)
	_ = d.Set("organization", cloudEnvironment.Namespace)
	_ = d.Set("region", cloudEnvironment.Spec.Region)
	_ = d.Set("cloud_connection_name", cloudEnvironment.Spec.CloudConnectionName)

	if cloudEnvironment.Spec.Network != nil {
		err = d.Set("network", flattenCloudEnvironmentNetwork(cloudEnvironment.Spec.Network))
		if err != nil {
			return diag.FromErr(fmt.Errorf("ERROR_READ_CLOUD_ENVIRONMENT_CONFIG: %w", err))
		}
	}

	if cloudEnvironment.Spec.DefaultGateway != nil {
		_ = d.Set("default_gateway", flattenDefaultGateway(cloudEnvironment.Spec.DefaultGateway))
		if cloudEnvironment.Status.DefaultGateway != nil {
			_ = d.Set("private_service_ids", flattenPrivateServiceIds(cloudEnvironment.Status.DefaultGateway.PrivateServiceIds))
		}
	}

	selfHosted, err := flattenSelfHosted(object)
	if err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_READ_CLOUD_ENVIRONMENT_SELF_HOSTED: %w", err))
	}
	if err := d.Set("self_hosted", selfHosted); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_READ_CLOUD_ENVIRONMENT_SELF_HOSTED: %w", err))
	}

	d.SetId(fmt.Sprintf("%s/%s", cloudEnvironment.Namespace, cloudEnvironment.Name))

	return nil
}

func flattenSelfHosted(object *unstructured.Unstructured) ([]interface{}, error) {
	status, found, err := unstructured.NestedMap(object.Object, "status", "selfHosted")
	if err != nil || !found {
		return nil, err
	}
	selfHosted := map[string]interface{}{}
	for attribute, field := range selfHostedFields {
		value, _, err := unstructured.NestedString(status, field)
		if err != nil {
			return nil, err
		}
		selfHosted[attribute] = value
	}
	return []interface{}{selfHosted}, nil
}
