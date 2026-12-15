resource "streamnative_identity_pool" "workload" {
  organization  = "o-example"
  name          = "production-workloads"
  provider_name = "workload-issuer"
  description   = "Production workload identities"
  expression    = "claims.sub == \"system:serviceaccount:production:application\""
}
