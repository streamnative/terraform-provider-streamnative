data "streamnative_rolebinding" "workload_producer" {
  organization = "o-example"
  name         = "workload-producer"
}

output "identity_pool_names" {
  value = data.streamnative_rolebinding.workload_producer.identity_pool_names
}
