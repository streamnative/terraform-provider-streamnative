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
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/streamnative/cloud-api-server/pkg/apis/cloud/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
)

func resourceOIDCProvider() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages an OIDC provider in a StreamNative Cloud organization.",
		CreateContext: resourceOIDCProviderCreate,
		ReadContext:   resourceOIDCProviderRead,
		UpdateContext: resourceOIDCProviderUpdate,
		DeleteContext: resourceOIDCProviderDelete,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		CustomizeDiff: func(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
			if d.Get("delete_with_cloud_environment").(bool) && d.NewValueKnown("cloud_environment_name") &&
				d.Get("cloud_environment_name").(string) == "" {
				return fmt.Errorf("delete_with_cloud_environment requires cloud_environment_name")
			}
			if d.Id() == "" {
				return nil
			}
			// Replacement destroys the old instance with its prior delegation setting.
			delegated, _ := d.GetChange("delete_with_cloud_environment")
			if delegated == true && !d.HasChanges("organization", "name") && d.HasChanges("discovery_url", "cloud_environment_name") {
				return fmt.Errorf("before replacing OIDC provider %s under the same name, apply delete_with_cloud_environment = false in a separate step to avoid leaving the old provider in use", d.Id())
			}
			if d.Get("cloud_environment_name").(string) != "" && d.HasChange("discovery_url") {
				return d.ForceNew("discovery_url")
			}
			return nil
		},
		Schema: map[string]*schema.Schema{
			"organization": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				Description:  descriptions["organization"],
				ValidateFunc: validateNotBlank,
			},
			"name": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				Description:  "The name of the OIDC provider.",
				ValidateFunc: validateNotBlank,
			},
			"discovery_url": {
				Type:         schema.TypeString,
				Required:     true,
				Description:  "The HTTPS issuer or OpenID Connect discovery document URL. Changing it for a provider associated with a CloudEnvironment requires replacement.",
				ValidateFunc: validateNotBlank,
			},
			"description": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "The description of the OIDC provider.",
			},
			"cloud_environment_name": {
				Type:        schema.TypeString,
				Optional:    true,
				ForceNew:    true,
				Description: "The CloudEnvironment to enroll for data-plane agent authentication. The environment and its same-name PoolMember must already exist in the organization.",
			},
			"delete_with_cloud_environment": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "Allow the AWS self-hosted CloudEnvironment controller to delete this OIDC provider during environment teardown. Requires cloud_environment_name and a Cloud API deployment that supports this cleanup. Defaults to false.",
			},
		},
	}
}

func oidcProviders(meta interface{}, organization string) (dynamic.ResourceInterface, error) {
	// The pinned typed client predates spec.cloudEnvironmentName.
	client, err := getDynamicClient(getFactoryFromMeta(meta))
	if err != nil {
		return nil, fmt.Errorf("initialize OIDC provider client: %w", err)
	}
	return client.Resource(v1alpha1.SchemeGroupVersion.WithResource("oidcproviders")).Namespace(organization), nil
}

func resourceOIDCProviderCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	organization := d.Get("organization").(string)
	name := d.Get("name").(string)
	providers, err := oidcProviders(meta, organization)
	if err != nil {
		return diag.FromErr(err)
	}

	cloudEnvironment := d.Get("cloud_environment_name").(string)
	spec := map[string]interface{}{
		"description":  d.Get("description").(string),
		"discoveryUrl": d.Get("discovery_url").(string),
	}
	if cloudEnvironment != "" {
		spec["cloudEnvironmentName"] = cloudEnvironment
	}
	provider := &unstructured.Unstructured{Object: map[string]interface{}{"spec": spec}}
	provider.SetAPIVersion(v1alpha1.SchemeGroupVersion.String())
	provider.SetKind("OIDCProvider")
	provider.SetNamespace(organization)
	provider.SetName(name)

	created, err := providers.Create(ctx, provider, metav1.CreateOptions{
		FieldManager:    "terraform-create",
		FieldValidation: metav1.FieldValidationStrict,
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("create OIDC provider %s/%s: %w", organization, name, err))
	}
	d.SetId(created.GetNamespace() + "/" + created.GetName())
	environment, _, err := unstructured.NestedString(created.Object, "spec", "cloudEnvironmentName")
	if err != nil {
		return diag.FromErr(err)
	}
	if environment != cloudEnvironment {
		return diag.Errorf("OIDC provider %s: Cloud API returned cloudEnvironmentName %q, expected %q", d.Id(), environment, cloudEnvironment)
	}
	return setOIDCProviderState(d, created)
}

func resourceOIDCProviderRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	organization, name, ok := strings.Cut(d.Id(), "/")
	if !ok || organization == "" || name == "" || strings.Contains(name, "/") {
		return diag.Errorf("invalid OIDC provider ID %q, expected <organization>/<name>", d.Id())
	}
	providers, err := oidcProviders(meta, organization)
	if err != nil {
		return diag.FromErr(err)
	}
	provider, err := providers.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		d.SetId("")
		return nil
	}
	if err != nil {
		return diag.FromErr(fmt.Errorf("read OIDC provider %s: %w", d.Id(), err))
	}
	return setOIDCProviderState(d, provider)
}

func resourceOIDCProviderUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	if !d.HasChanges("description", "discovery_url") {
		return nil
	}
	providers, err := oidcProviders(meta, d.Get("organization").(string))
	if err != nil {
		return diag.FromErr(err)
	}
	provider, err := providers.Get(ctx, d.Get("name").(string), metav1.GetOptions{})
	if err != nil {
		return diag.FromErr(fmt.Errorf("read OIDC provider %s before update: %w", d.Id(), err))
	}
	for attribute, field := range map[string]string{"description": "description", "discovery_url": "discoveryUrl"} {
		if d.HasChange(attribute) {
			if err := unstructured.SetNestedField(provider.Object, d.Get(attribute).(string), "spec", field); err != nil {
				return diag.FromErr(err)
			}
		}
	}
	updated, err := providers.Update(ctx, provider, metav1.UpdateOptions{FieldManager: "terraform-update"})
	if err != nil {
		return diag.FromErr(fmt.Errorf("update OIDC provider %s: %w", d.Id(), err))
	}
	return setOIDCProviderState(d, updated)
}

func resourceOIDCProviderDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	organization := d.Get("organization").(string)
	providers, err := oidcProviders(meta, organization)
	if err != nil {
		return diag.FromErr(err)
	}
	name := d.Get("name").(string)
	err = providers.Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		environment := d.Get("cloud_environment_name").(string)
		if d.Get("delete_with_cloud_environment").(bool) && environment != "" &&
			oidcProviderDeleteBlockedByEnvironment(err, name, organization+"/"+environment) {
			if checkErr := checkOIDCProviderDelegation(ctx, meta, providers, organization, name, environment); checkErr != nil {
				return diag.FromErr(fmt.Errorf("cannot delegate deletion of OIDC provider %s: %w", d.Id(), checkErr))
			}
			return diag.Diagnostics{{
				Severity: diag.Warning,
				Summary:  "OIDC provider deletion delegated to the CloudEnvironment",
				Detail: fmt.Sprintf("Terraform is removing OIDC provider %s from state. The CloudEnvironment controller is responsible for deleting it during teardown of %s/%s. Cloud API response: %s",
					d.Id(), organization, environment, err),
			}}
		}
		return diag.FromErr(fmt.Errorf("delete OIDC provider %s: %w", d.Id(), err))
	}
	// Managed providers can have finalizers. Wait for the name to become available for replacement.
	err = wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		_, err := providers.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("wait for OIDC provider %s to be deleted: %w", d.Id(), err))
	}
	return nil
}

func checkOIDCProviderDelegation(ctx context.Context, meta interface{}, providers dynamic.ResourceInterface, organization, name, environment string) error {
	client, err := getClientSet(getFactoryFromMeta(meta))
	if err != nil {
		return err
	}
	api := client.CloudV1alpha1()
	env, err := api.CloudEnvironments(organization).Get(ctx, environment, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read CloudEnvironment %s/%s: %w", organization, environment, err)
	}
	connection, err := api.CloudConnections(organization).Get(ctx, env.Spec.CloudConnectionName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read CloudConnection %s/%s: %w", organization, env.Spec.CloudConnectionName, err)
	}
	// Only this connection type runs the self-hosted cleanup controller.
	if connection.Spec.ConnectionType != "aws-selfhosted" {
		return fmt.Errorf("CloudEnvironment %s/%s requires an aws-selfhosted CloudConnection for delegated deletion, got %q", organization, environment, connection.Spec.ConnectionType)
	}

	// The controller matches both name and enrollment UID. A recreated
	// environment with the same name will not clean up the old provider.
	provider, err := providers.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read OIDC provider: %w", err)
	}
	uid, _, err := unstructured.NestedString(provider.Object, "status", "cloudEnvironmentUID")
	if err != nil {
		return err
	}
	if uid == "" || uid != string(env.UID) {
		return fmt.Errorf("CloudEnvironment %s/%s does not match the enrolled CloudEnvironment UID", organization, environment)
	}

	// Admission reports the active environment before checking IdentityPools.
	opts := metav1.ListOptions{}
	for {
		pools, err := api.IdentityPools(organization).List(ctx, opts)
		if err != nil {
			return fmt.Errorf("list IdentityPools in %s: %w", organization, err)
		}
		for _, pool := range pools.Items {
			if pool.Spec.ProviderName == name {
				return fmt.Errorf("OIDC provider is still referenced by IdentityPool %s/%s", organization, pool.Name)
			}
		}
		if pools.Continue == "" {
			return nil
		}
		opts.Continue = pools.Continue
	}
}

func oidcProviderDeleteBlockedByEnvironment(err error, name, environment string) bool {
	var apiStatus apierrors.APIStatus
	if !errors.As(err, &apiStatus) {
		return false
	}
	status := apiStatus.Status()
	if status.Code != http.StatusForbidden || status.Reason != metav1.StatusReasonForbidden {
		return false
	}
	resource := v1alpha1.SchemeGroupVersion.WithResource("oidcproviders").GroupResource()
	message, ok := strings.CutPrefix(status.Message, fmt.Sprintf("%s %q is forbidden: ", resource, name))
	if !ok {
		return false
	}
	switch message {
	case "OIDCProvider is still associated with CloudEnvironment " + environment,
		"OIDCProvider is still used by PoolMember " + environment,
		"PoolMember " + environment + " still has DataPlaneDesiredState records":
		return true
	}
	return false
}

func setOIDCProviderState(d *schema.ResourceData, provider *unstructured.Unstructured) diag.Diagnostics {
	state := map[string]string{"organization": provider.GetNamespace(), "name": provider.GetName()}
	for attribute, field := range map[string]string{
		"description":            "description",
		"discovery_url":          "discoveryUrl",
		"cloud_environment_name": "cloudEnvironmentName",
	} {
		value, _, err := unstructured.NestedString(provider.Object, "spec", field)
		if err != nil {
			return diag.FromErr(err)
		}
		state[attribute] = value
	}
	for attribute, value := range state {
		if err := d.Set(attribute, value); err != nil {
			return diag.FromErr(err)
		}
	}
	return nil
}
