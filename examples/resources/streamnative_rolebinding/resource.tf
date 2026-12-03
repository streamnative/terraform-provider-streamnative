# The identity pool must already exist in this organization.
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
