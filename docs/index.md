---
layout: ""
page_title: "Provider: StreamNative Cloud"
description: |-
  The StreamNative Cloud provider allows you to interact with the StreamNative Cloud API.
---

# StreamNative Cloud Provider

Use the StreamNative Cloud provider to interact with the many resources supported by StreamNative Cloud. You must configure the provider with the proper credentials before you can use it.

## Example Usage

```terraform
terraform {
  required_providers {
    streamnative = {
      source  = "streamnative/streamnative"
    }
  }
}

provider "streamnative" {
  # Please replace path use your own key file path
  key_file_path = "/path/to/your/service/account/key.json"
}
```

## Workload identity

Use an external JWT when the Cloud API accepts your issuer and your organization has a matching identity pool and role binding.

Keep the `required_providers` configuration above and replace the service account provider block with **one** of the examples below. Unset `KEY_FILE_PATH`, `GLOBAL_DEFAULT_CLIENT_ID` and `GLOBAL_DEFAULT_CLIENT_SECRET` if they are set. Without a `workload_identity` block, the provider ignores `STREAMNATIVE_OIDC_*` variables.

For sources that request an audience, replace `your-audience` with the value expected by your identity pool.

### Kubernetes service account

If your Terraform runner mounts a projected service account token, point `token_file` to the file inside the container. Configure the audience on the token projection. The provider rereads the file on refresh.

```terraform
provider "streamnative" {
  workload_identity {
    token_file = "/var/run/secrets/oidc/token"
  }
}
```

### GitHub Actions

For GitHub Actions, grant the job `id-token: write` and set the audience accepted by your pool.

```terraform
provider "streamnative" {
  workload_identity {
    provider = "github"
    audience = "your-audience"
  }
}
```

### GitLab CI

Declare a job ID token and reference its variable by name.

```yaml
deploy:
  id_tokens:
    GITLAB_ID_TOKEN:
      aud: "your-audience"
  script:
    - terraform init
    - terraform plan
```

```terraform
provider "streamnative" {
  workload_identity {
    token_env = "GITLAB_ID_TOKEN"
  }
}
```

### Environment variables

Use an empty block to configure the token source entirely through the environment. For example, inject a JWT as `STREAMNATIVE_OIDC_TOKEN` from your CI job. A fixed token must remain valid for the entire run.

```terraform
provider "streamnative" {
  workload_identity {}
}
```

### Google Cloud

For a Google service account, use Application Default Credentials (ADC) and specify the audience for the ID token.

```terraform
provider "streamnative" {
  workload_identity {
    provider = "gcp"
    audience = "your-audience"
  }
}
```

For local development with personal ADC, run `gcloud auth application-default login` and omit `audience`. The ID token uses the Google OAuth client ID as its audience.

```terraform
provider "streamnative" {
  workload_identity {
    provider = "gcp"
  }
}
```

### AWS IAM role

Run Terraform with an AWS role that can call `sts:GetWebIdentityToken`. The AWS account must have outbound identity federation enabled.

```terraform
provider "streamnative" {
  workload_identity {
    provider = "aws"
    audience = "your-audience"
  }
}
```

### Azure

Use the Azure resource URI as the audience. The Azure SDK's [DefaultAzureCredential](https://learn.microsoft.com/en-us/azure/developer/go/sdk/authentication/credential-chains) tries environment credentials, workload identity, managed identity, and then developer tools such as Azure CLI.

```terraform
provider "streamnative" {
  workload_identity {
    provider = "azure"
    audience = "api://your-application-id"
  }
}
```

- For local development, run `az login`. Set `AZURE_TOKEN_CREDENTIALS=AzureCLICredential` to use only that login.
- On AKS with Microsoft Entra Workload ID, the webhook supplies `AZURE_CLIENT_ID`, `AZURE_TENANT_ID` and `AZURE_FEDERATED_TOKEN_FILE`. Set `AZURE_TOKEN_CREDENTIALS=WorkloadIdentityCredential` to require this source.
- To use only managed identity, set `AZURE_TOKEN_CREDENTIALS=ManagedIdentityCredential`. Unset `AZURE_CLIENT_ID` for a system-assigned identity or set it to the client ID of a user-assigned identity.

### External OAuth2 client credentials

Set `STREAMNATIVE_OIDC_CLIENT_ID` and `STREAMNATIVE_OIDC_CLIENT_SECRET` in the runner's environment. Use the issuer URL for discovery. The issuer must return a JWT access token. Set `scope` to the scopes your issuer requires, or omit it if unnecessary.

```terraform
provider "streamnative" {
  workload_identity {
    provider = "oauth2"
    issuer   = "https://idp.example.com/oauth2/default"
    scope    = "workloads.read"
  }
}
```

### Token refresh

Tokens stay in memory. The provider refreshes on demand before JWT expiry or the earlier OAuth2 expiry. HTTP 401 clears the provider cache for the next request without retrying the failed operation. HTTP 403 leaves the token cache intact.

If you receive HTTP 401, check that the token's issuer matches your configured
identity provider and that its audience and other claims satisfy your identity
pool's matching condition. Azure Managed Identity may reuse a cached token
until it expires. Retrying the command does not guarantee a new token.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `client_id` (String) Client ID of the service account, you can set it to 'GLOBAL_DEFAULT_CLIENT_ID' environment variable
- `client_secret` (String) Client Secret of the service account, you can set it to 'GLOBAL_DEFAULT_CLIENT_SECRET' environment variable
- `key_file_path` (String) The path of the private key file, you can set it to 'KEY_FILE_PATH' environment variable, find it in the cloud console under the service account with admin permission
- `workload_identity` (Block List, Max: 1) Authenticate with an external JWT instead of StreamNative service account credentials. (see [below for nested schema](#nestedblock--workload_identity))

<a id="nestedblock--workload_identity"></a>
### Nested Schema for `workload_identity`

Optional:

- `audience` (String) Audience requested from the external identity provider. Environment: STREAMNATIVE_OIDC_AUDIENCE.
- `issuer` (String) HTTPS issuer for external OAuth2 client credentials. Environment: STREAMNATIVE_OIDC_ISSUER.
- `provider` (String) External token source: env, github, aws, gcp, azure or oauth2. Environment: STREAMNATIVE_OIDC_PROVIDER.
- `scope` (String) Space-separated scopes for external OAuth2 client credentials. Environment: STREAMNATIVE_OIDC_SCOPE.
- `token_env` (String) Environment variable name containing the JWT. Defaults to STREAMNATIVE_OIDC_TOKEN for env. Environment: STREAMNATIVE_OIDC_TOKEN_ENV.
- `token_file` (String) Path to a rotating JWT file. Environment: STREAMNATIVE_OIDC_TOKEN_FILE.
