package rbac

import (
	"testing"

	"github.com/streamnative/cloud-api-sdk-go/apis/cloud/v1alpha1"
	"github.com/stretchr/testify/assert"
	"k8s.io/utils/ptr"
)

func TestParser(t *testing.T) {
	restriction := &v1alpha1.ResourceNameRestriction{
		Common: &v1alpha1.CommonAttributes{
			Organization: ptr.To("org-1"),
			Instance:     ptr.To("ins-1"),
			Cluster:      ptr.To("cluster-1"),
			Tenant:       ptr.To("tenant-1"),
			Namespace:    ptr.To("namespace-1"),
			Topic:        ptr.To("topic-1"),
		},
		Pulsar: &v1alpha1.PulsarAttributes{
			Topic: &v1alpha1.PulsarTopicAttributes{
				Domain: ptr.To("domain-1"),
			},
			Subscription: &v1alpha1.PulsarSubscriptionAttributes{
				Name: ptr.To("subscription-1"),
			},
		},
		Cloud: &v1alpha1.CloudAttributes{
			Apikey: &v1alpha1.CloudApiKeyAttributes{
				Name: ptr.To("api-key-1"),
			},
			SQLWorkspace: &v1alpha1.CloudSQLWorkspaceAttributes{Name: ptr.To("workspace-1")},
			User:         &v1alpha1.CloudUserAttributes{Name: ptr.To("user-1")},
			WorkloadServiceAccount: &v1alpha1.CloudWorkloadServiceAccountAttributes{
				Name: ptr.To("workload-1"),
			},
		},
	}

	raw, updated := ParseToRaw(restriction)
	assert.True(t, updated)
	assert.NotNil(t, raw)
	assert.Equal(t, "workspace-1", raw["cloud_sqlworkspace_name"])
	assert.Equal(t, "user-1", raw["cloud_user_name"])
	assert.Equal(t, "workload-1", raw["cloud_workloadserviceaccount_name"])
	parsedRestriction, updated := ParseToResourceNameRestriction(raw)
	assert.True(t, updated)
	assert.NotNil(t, parsedRestriction)
	assert.EqualValues(t, restriction, parsedRestriction)
}

func TestParserIgnoreUnset(t *testing.T) {
	raw := map[string]interface{}{
		"common_organization":      "org-1",
		"common_instance":          "ins-1",
		"common_cluster":           "cluster-1",
		"cloud_apikey_name":        resourceNotSet,
		"pulsar_subscription_name": resourceNotSet,
	}
	parsedRestriction, updated := ParseToResourceNameRestriction(raw)
	assert.True(t, updated)
	assert.EqualValues(t, &v1alpha1.ResourceNameRestriction{
		Common: &v1alpha1.CommonAttributes{
			Organization: ptr.To("org-1"),
			Instance:     ptr.To("ins-1"),
			Cluster:      ptr.To("cluster-1"),
		},
	}, parsedRestriction)
}
