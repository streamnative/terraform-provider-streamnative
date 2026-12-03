# Requires an existing identity pool and the organization's pulsar-oidc feature enabled.
# Reading, importing and deleting existing bindings do not require the feature to be enabled.
resource "streamnative_rolebinding" "workload_producer" {
  organization        = "o-example"
  name                = "workload-producer"
  cluster_role_name   = "topic-producer"
  identity_pool_names = ["workload-pool"]

  resource_name_restriction {
    common_instance  = "my-instance"
    common_cluster   = "my-cluster"
    common_tenant    = "public"
    common_namespace = "default"
  }
}
