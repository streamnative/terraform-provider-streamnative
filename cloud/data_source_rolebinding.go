package cloud

import (
	"context"
	"fmt"

	"strings"

	"github.com/streamnative/cloud-api-server/pkg/apis/cloud/v1alpha1"
	"github.com/streamnative/terraform-provider-streamnative/cloud/rbac"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func dataSourceRoleBinding() *schema.Resource {
	return &schema.Resource{
		ReadContext: DataSourceRoleBindingRead,
		Importer: &schema.ResourceImporter{
			StateContext: func(
				ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
				organizationRoleBinding := strings.Split(d.Id(), "/")
				_ = d.Set("organization", organizationRoleBinding[0])
				_ = d.Set("name", organizationRoleBinding[1])
				err := DataSourceRoleBindingRead(ctx, d, meta)
				if err.HasError() {
					return nil, fmt.Errorf("import %q: %s", d.Id(), err[0].Summary)
				}
				return []*schema.ResourceData{d}, nil
			},
		},
		Schema: map[string]*schema.Schema{
			"organization": {
				Type:         schema.TypeString,
				Required:     true,
				Description:  descriptions["organization"],
				ValidateFunc: validateNotBlank,
			},
			"name": {
				Type:         schema.TypeString,
				Required:     true,
				Description:  descriptions["rolebinding_name"],
				ValidateFunc: validateNotBlank,
			},
			"ready": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: descriptions["rolebinding_ready"],
			},
			"cluster_role_name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions["rolebinding_cluster_role_name"],
			},
			"service_account_names": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["rolebinding_service_account_names"],
				Elem: &schema.Schema{
					Type: schema.TypeString,
				},
			},
			"identity_pool_names": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["rolebinding_identity_pool_names"],
				Elem: &schema.Schema{
					Type: schema.TypeString,
				},
			},
			"user_names": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["rolebinding_user_names"],
				Elem: &schema.Schema{
					Type: schema.TypeString,
				},
			},
			"resource_name_restriction": {
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{
					Schema: rbac.GenerateDataRoleBinding(),
				},
			},
			"condition_resource_names": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: descriptions["rolebinding_condition_resource_names"],
				Deprecated:  "condition_resource_names has deprecated, please use resource_name_restriction instead.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"organization": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_organization"],
						},
						"instance": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_instance"],
						},
						"cluster": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_cluster"],
						},
						"tenant": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_tenant"],
						},
						"namespace": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_namespace"],
						},
						"topic_domain": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_topic_domain"],
						},
						"topic_name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_topic_name"],
						},
						"subscription": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: descriptions["rolebinding_condition_resource_names_subscription"],
						},
						"service_account": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: descriptions["rolebinding_condition_resource_names_service_account"],
						},
						"secret": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: descriptions["rolebinding_condition_resource_names_secret"],
						},
					},
				},
			},
			"condition_cel": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions["rolebinding_condition_cel"],
			},
		},
	}
}

func DataSourceRoleBindingRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	return readRoleBinding(ctx, d, meta, false)
}

func readRoleBinding(ctx context.Context, d *schema.ResourceData, meta interface{}, resource bool) diag.Diagnostics {
	organization := d.Get("organization").(string)
	name := d.Get("name").(string)
	clientSet, err := getClientSet(getFactoryFromMeta(meta))
	if err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_INIT_CLIENT_ON_READ_ROLEBINDING: %w", err))
	}
	roleBinding, err := clientSet.CloudV1alpha1().RoleBindings(organization).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(fmt.Errorf("ERROR_READ_ROLEBINDING: %w", err))
	}
	if err = d.Set("organization", roleBinding.Namespace); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_SET_ORGANIZATION: %w", err))
	}
	if err = d.Set("name", roleBinding.Name); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_SET_NAME: %w", err))
	}

	if roleBinding.Spec.RoleRef.Kind == "ClusterRole" {
		if err = d.Set("cluster_role_name", roleBinding.Spec.RoleRef.Name); err != nil {
			return diag.FromErr(fmt.Errorf("ERROR_SET_CLUSTER_ROLE_NAME: %w", err))
		}
	}

	var serviceAccountNames, userNames, identityPoolNames []string
	for _, subject := range roleBinding.Spec.Subjects {
		switch subject.Kind {
		case "ServiceAccount":
			serviceAccountNames = append(serviceAccountNames, subject.Name)
		case "User":
			userNames = append(userNames, subject.Name)
		case "IdentityPool":
			identityPoolNames = append(identityPoolNames, subject.Name)
		}
	}
	if err = d.Set("service_account_names", serviceAccountNames); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_SET_SERVICE_ACCOUNT_NAMES: %w", err))
	}
	if err = d.Set("user_names", userNames); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_SET_USER_NAMES: %w", err))
	}
	if err = d.Set("identity_pool_names", identityPoolNames); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_SET_IDENTITY_POOL_NAMES: %w", err))
	}

	if err = conditionParse(organization, roleBinding, d); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_SET_CONDITION: %w", err))
	}

	if roleBinding.Spec.ResourceNameRestriction != nil {
		if rawData, updated := rbac.ParseToRaw(roleBinding.Spec.ResourceNameRestriction); updated {
			if resource {
				// Optional resource fields use sentinel defaults; computed data-source fields do not.
				for name, field := range rbac.GenerateResourceRoleBinding() {
					if _, present := rawData[name]; !present {
						rawData[name] = field.Default
					}
				}
			}
			if err = d.Set("resource_name_restriction", []interface{}{rawData}); err != nil {
				return diag.FromErr(fmt.Errorf("ERROR_SET_RESOURCE_NAME_RESTRICTION: %w", err))
			}
		}
	}

	if err = d.Set("ready", false); err != nil {
		return diag.FromErr(fmt.Errorf("ERROR_SET_READY: %w", err))
	}
	if len(roleBinding.Status.Conditions) >= 1 {
		for _, condition := range roleBinding.Status.Conditions {
			if condition.Type == "Ready" && condition.Status == "True" {
				if err = d.Set("ready", true); err != nil {
					return diag.FromErr(fmt.Errorf("ERROR_SET_READY: %w", err))
				}
			}
		}
	}

	d.SetId(fmt.Sprintf("%s/%s", roleBinding.Namespace, roleBinding.Name))
	return nil
}

func conditionParse(organization string, binding *v1alpha1.RoleBinding, d *schema.ResourceData) error {
	celExpression := binding.Spec.CEL
	if celExpression != nil {
		if err := d.Set("condition_cel", celExpression); err != nil {
			return err
		}
	}

	resourceNames := binding.Spec.ResourceNames
	if resourceNames != nil {
		var resourceNamesData []interface{}
		for idx := range resourceNames {
			resourceName := resourceNames[idx]
			resourceNamesData = append(resourceNamesData, map[string]string{
				"organization":    organization,
				"instance":        resourceName.Instance,
				"cluster":         resourceName.Cluster,
				"tenant":          resourceName.Tenant,
				"namespace":       resourceName.Namespace,
				"topic_domain":    resourceName.TopicDomain,
				"topic_name":      resourceName.TopicName,
				"subscription":    resourceName.Subscription,
				"service_account": resourceName.ServiceAccount,
				"secret":          resourceName.Secret,
			})
		}
		if err := d.Set("condition_resource_names", resourceNamesData); err != nil {
			return err
		}
	}
	return nil
}
