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
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/streamnative/cloud-api-server/pkg/apis/cloud/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

func resourceIdentityPool() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages an identity pool in a StreamNative Cloud organization.",
		CreateContext: resourceIdentityPoolCreate,
		ReadContext:   resourceIdentityPoolRead,
		UpdateContext: resourceIdentityPoolUpdate,
		DeleteContext: resourceIdentityPoolDelete,
		CustomizeDiff: func(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
			if d.NewValueKnown("auth_type") && d.Get("auth_type") == v1alpha1.AuthTypeToken && d.NewValueKnown("provider_name") && d.Get("provider_name") == "" {
				return fmt.Errorf("provider_name is required when auth_type is token")
			}
			return nil
		},
		Importer: &schema.ResourceImporter{StateContext: schema.ImportStatePassthroughContext},
		Schema: map[string]*schema.Schema{
			"organization": {
				Type: schema.TypeString, Required: true, ForceNew: true,
				Description: descriptions["organization"], ValidateFunc: validateNotBlank,
			},
			"name": {
				Type: schema.TypeString, Required: true, ForceNew: true,
				Description: "The identity pool name and authenticated principal.", ValidateFunc: validateNotBlank,
			},
			"provider_name": {
				Type: schema.TypeString, Optional: true,
				Description:  "The OIDC provider name in the same organization. Required by the Cloud API when auth_type is token.",
				ValidateFunc: validateNotBlank,
			},
			"expression": {
				Type: schema.TypeString, Required: true,
				Description:  "The CEL condition matching workload identities. Sent to the Cloud API without rewriting.",
				ValidateFunc: validateNotBlank,
			},
			"description": {
				Type: schema.TypeString, Optional: true,
				Description: "The description of the identity pool.",
			},
			"auth_type": {
				Type: schema.TypeString, Optional: true, Default: v1alpha1.AuthTypeToken,
				Description:  "Authentication type: token, mtls, or basic. Defaults to token.",
				ValidateFunc: validation.StringInSlice([]string{v1alpha1.AuthTypeToken, v1alpha1.AuthTypeMTLS, v1alpha1.AuthTypeBasic}, false),
			},
		},
	}
}

func identityPoolSpec(d *schema.ResourceData) v1alpha1.IdentityPoolSpec {
	return v1alpha1.IdentityPoolSpec{
		Description:  d.Get("description").(string),
		ProviderName: d.Get("provider_name").(string),
		Expression:   d.Get("expression").(string),
		AuthType:     d.Get("auth_type").(string),
	}
}

func resourceIdentityPoolCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := getClientSet(getFactoryFromMeta(meta))
	if err != nil {
		return diag.FromErr(err)
	}
	pool := &v1alpha1.IdentityPool{
		ObjectMeta: metav1.ObjectMeta{Name: d.Get("name").(string), Namespace: d.Get("organization").(string)},
		Spec:       identityPoolSpec(d),
	}
	created, err := client.CloudV1alpha1().IdentityPools(pool.Namespace).Create(ctx, pool, metav1.CreateOptions{FieldManager: "terraform-create"})
	if err != nil {
		return diag.FromErr(fmt.Errorf("create identity pool %s/%s: %w", pool.Namespace, pool.Name, err))
	}
	d.SetId(created.Namespace + "/" + created.Name)
	return setIdentityPoolState(d, created)
}

func resourceIdentityPoolRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	organization, name, ok := strings.Cut(d.Id(), "/")
	if !ok || organization == "" || name == "" || strings.Contains(name, "/") {
		return diag.Errorf("invalid identity pool ID %q, expected <organization>/<name>", d.Id())
	}
	client, err := getClientSet(getFactoryFromMeta(meta))
	if err != nil {
		return diag.FromErr(err)
	}
	pool, err := client.CloudV1alpha1().IdentityPools(organization).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		d.SetId("")
		return nil
	}
	if err != nil {
		return diag.FromErr(fmt.Errorf("read identity pool %s: %w", d.Id(), err))
	}
	return setIdentityPoolState(d, pool)
}

func resourceIdentityPoolUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := getClientSet(getFactoryFromMeta(meta))
	if err != nil {
		return diag.FromErr(err)
	}
	pools := client.CloudV1alpha1().IdentityPools(d.Get("organization").(string))
	pool, err := pools.Get(ctx, d.Get("name").(string), metav1.GetOptions{})
	if err != nil {
		return diag.FromErr(fmt.Errorf("read identity pool %s before update: %w", d.Id(), err))
	}
	pool.Spec = identityPoolSpec(d)
	updated, err := pools.Update(ctx, pool, metav1.UpdateOptions{FieldManager: "terraform-update"})
	if err != nil {
		return diag.FromErr(fmt.Errorf("update identity pool %s: %w", d.Id(), err))
	}
	return setIdentityPoolState(d, updated)
}

func resourceIdentityPoolDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := getClientSet(getFactoryFromMeta(meta))
	if err != nil {
		return diag.FromErr(err)
	}
	pools := client.CloudV1alpha1().IdentityPools(d.Get("organization").(string))
	name := d.Get("name").(string)
	err = pools.Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		d.SetId("")
		return nil
	}
	if err != nil {
		return diag.FromErr(fmt.Errorf("delete identity pool %s: %w", d.Id(), err))
	}
	// Finalizers may delay deletion; do not finish until the name can be reused.
	err = wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		_, err := pools.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("wait for identity pool %s to be deleted: %w", d.Id(), err))
	}
	d.SetId("")
	return nil
}

func setIdentityPoolState(d *schema.ResourceData, pool *v1alpha1.IdentityPool) diag.Diagnostics {
	for key, value := range map[string]string{
		"organization": pool.Namespace, "name": pool.Name,
		"provider_name": pool.Spec.ProviderName, "expression": pool.Spec.Expression,
		"description": pool.Spec.Description, "auth_type": pool.Spec.AuthType,
	} {
		if err := d.Set(key, value); err != nil {
			return diag.FromErr(err)
		}
	}
	return nil
}
