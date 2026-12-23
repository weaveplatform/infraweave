# The module against a mock AWS provider: nothing is read from or
# written to an account.

mock_provider "aws" {
  mock_data "aws_iam_openid_connect_provider" {
    defaults = {
      client_id_list = ["00000000-0000-0000-0000-0000000000d1", "00000000-0000-0000-0000-0000000000d2"]
    }
  }
  mock_resource "aws_iam_openid_connect_provider" {
    defaults = {
      arn = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
    }
  }
}

variables {
  name_prefix = "infraweave-"
  identities = {
    "azure-serve" = {
      provider  = "azure"
      issuer    = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
      subject   = "00000000-0000-0000-0000-0000000000b1"
      client_id = "00000000-0000-0000-0000-0000000000d1"
      audience  = "00000000-0000-0000-0000-0000000000c1"
    }
    "azure-scheduler" = {
      provider  = "azure"
      issuer    = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
      subject   = "00000000-0000-0000-0000-0000000000b2"
      client_id = "00000000-0000-0000-0000-0000000000d2"
      audience  = "00000000-0000-0000-0000-0000000000c1"
    }
    "gcp-serve" = {
      provider = "gcp"
      issuer   = "https://accounts.google.com"
      subject  = "100000000000000000001"
      audience = "100000000000000000001"
    }
  }
}

run "trusts_exactly_the_given_subject" {
  command = apply

  assert {
    condition     = toset(keys(aws_iam_role.this)) == toset(["azure-serve", "azure-scheduler", "gcp-serve"])
    error_message = "The module creates one role per identity."
  }
  assert {
    condition = jsondecode(aws_iam_role.this["azure-serve"].assume_role_policy).Statement == [{
      Effect    = "Allow"
      Action    = "sts:AssumeRoleWithWebIdentity"
      Principal = { Federated = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0" }
      Condition = {
        StringEquals = {
          "login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0:sub"  = "00000000-0000-0000-0000-0000000000b1"
          "login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0:aud"  = "00000000-0000-0000-0000-0000000000d1"
          "login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0:oaud" = "00000000-0000-0000-0000-0000000000c1"
        }
      }
    }]
    error_message = "An Azure identity's role trusts the tenant's OIDC provider for exactly its object ID, its client ID, which STS matches aud to, and the application, which STS matches oaud to."
  }
  assert {
    condition = jsondecode(aws_iam_role.this["gcp-serve"].assume_role_policy).Statement == [{
      Effect    = "Allow"
      Action    = "sts:AssumeRoleWithWebIdentity"
      Principal = { Federated = "accounts.google.com" }
      Condition = {
        StringEquals = {
          "accounts.google.com:sub"  = "100000000000000000001"
          "accounts.google.com:aud"  = "100000000000000000001"
          "accounts.google.com:oaud" = "sts.amazonaws.com"
        }
      }
    }]
    error_message = "A Google identity's role trusts Google's provider for exactly its unique ID, and tokens for STS."
  }
  assert {
    condition     = length(aws_iam_openid_connect_provider.azure) == 1
    error_message = "One OIDC provider serves every identity of one tenant, and Google needs none."
  }
  assert {
    condition = (
      aws_iam_openid_connect_provider.azure["azure-scheduler"].client_id_list
      == toset(["00000000-0000-0000-0000-0000000000d1", "00000000-0000-0000-0000-0000000000d2"])
    )
    error_message = "The OIDC provider lists the client IDs of its tenant's identities."
  }
  assert {
    condition     = alltrue([for r in aws_iam_role.this : r.max_session_duration == 3600])
    error_message = "A chained role's session lasts an hour at most."
  }
  assert {
    condition     = output.role_arns == { for name, r in aws_iam_role.this : name => r.arn }
    error_message = "The module outputs each identity's role ARN."
  }
}

run "grants_only_the_integration_grants" {
  command = apply

  variables {
    integration_role_arns = ["arn:aws:iam::333333333333:role/integration"]
  }

  assert {
    condition = alltrue([for p in aws_iam_role_policy.integration : jsondecode(p.policy).Statement == [{
      Sid      = "AssumeIntegrationRoles"
      Effect   = "Allow"
      Action   = ["sts:AssumeRole", "sts:TagSession"]
      Resource = ["arn:aws:iam::333333333333:role/integration"]
    }]])
    error_message = "Each role may only assume and tag the integration roles."
  }
  assert {
    condition     = length(aws_iam_role_policy.integration) == 3
    error_message = "Each role holds its one policy."
  }
}

run "refuses_an_unknown_provider" {
  command = plan

  variables {
    identities = {
      other = {
        provider = "github"
        issuer   = "https://token.actions.githubusercontent.com"
        subject  = "repo:example/example:ref:refs/heads/main"
        audience = "sts.amazonaws.com"
      }
    }
  }

  expect_failures = [var.identities]
}

run "refuses_a_non_https_issuer" {
  command = plan

  variables {
    identities = {
      plain = {
        provider  = "azure"
        issuer    = "http://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
        subject   = "00000000-0000-0000-0000-0000000000b1"
        client_id = "00000000-0000-0000-0000-0000000000d1"
        audience  = "00000000-0000-0000-0000-0000000000c1"
      }
    }
  }

  expect_failures = [var.identities]
}

run "refuses_the_v1_entra_issuer" {
  command = plan

  variables {
    identities = {
      v1 = {
        provider  = "azure"
        issuer    = "https://sts.windows.net/00000000-0000-0000-0000-00000000000a/"
        subject   = "00000000-0000-0000-0000-0000000000b1"
        client_id = "00000000-0000-0000-0000-0000000000d1"
        audience  = "00000000-0000-0000-0000-0000000000c1"
      }
    }
  }

  expect_failures = [var.identities]
}

run "outputs_each_roles_policy" {
  command = apply

  assert {
    condition     = jsondecode(output.policies["gcp-serve"]).Statement == jsondecode(aws_iam_role_policy.integration["gcp-serve"].policy).Statement && length(output.policies) == 3
    error_message = "The module outputs each role's inline policy."
  }
}

run "keys_each_provider_by_its_tenants_first_identity_name" {
  command = apply

  variables {
    further_client_ids = {
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0" = ["00000000-0000-0000-0000-0000000000d9"]
    }
    identities = {
      "server-serve" = {
        provider  = "azure"
        issuer    = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
        subject   = "00000000-0000-0000-0000-0000000000b1"
        client_id = "00000000-0000-0000-0000-0000000000d1"
        audience  = "00000000-0000-0000-0000-0000000000c1"
      }
      "server-scheduler" = {
        provider  = "azure"
        issuer    = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
        subject   = "00000000-0000-0000-0000-0000000000b2"
        client_id = "00000000-0000-0000-0000-0000000000d2"
        audience  = "00000000-0000-0000-0000-0000000000c2"
      }
      "other-tenant" = {
        provider  = "azure"
        issuer    = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000d/v2.0"
        subject   = "00000000-0000-0000-0000-0000000000b3"
        client_id = "00000000-0000-0000-0000-0000000000d3"
        audience  = "00000000-0000-0000-0000-0000000000c3"
      }
    }
  }

  assert {
    condition     = toset(keys(aws_iam_openid_connect_provider.azure)) == toset(["server-scheduler", "other-tenant"])
    error_message = "Each tenant's provider is keyed by the first of its identity names in lexical order, never by its issuer."
  }
  assert {
    condition = (
      aws_iam_openid_connect_provider.azure["server-scheduler"].url == "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
      && aws_iam_openid_connect_provider.azure["server-scheduler"].client_id_list == toset(["00000000-0000-0000-0000-0000000000d1", "00000000-0000-0000-0000-0000000000d2", "00000000-0000-0000-0000-0000000000d9"])
      && aws_iam_openid_connect_provider.azure["other-tenant"].url == "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000d/v2.0"
      && aws_iam_openid_connect_provider.azure["other-tenant"].client_id_list == toset(["00000000-0000-0000-0000-0000000000d3"])
    )
    error_message = "Each tenant's provider serves its tenant's issuer and lists its identities' client IDs and the further ones it is given."
  }
  assert {
    condition = output.oidc_provider_arns == {
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0" = aws_iam_openid_connect_provider.azure["server-scheduler"].arn
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000d/v2.0" = aws_iam_openid_connect_provider.azure["other-tenant"].arn
    }
    error_message = "The module outputs each tenant's provider by its issuer."
  }
}

run "trusts_an_existing_provider_and_creates_none" {
  command = apply

  variables {
    existing_oidc_provider_arns = {
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0" = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
    }
  }

  assert {
    condition     = length(aws_iam_openid_connect_provider.azure) == 0
    error_message = "Given the tenant's existing provider, the module creates none."
  }
  assert {
    condition = alltrue([
      for name in ["azure-serve", "azure-scheduler"] :
      jsondecode(aws_iam_role.this[name].assume_role_policy).Statement[0].Principal.Federated == "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
    ])
    error_message = "Each of the tenant's roles trusts the existing provider."
  }
  assert {
    condition     = jsondecode(aws_iam_role.this["gcp-serve"].assume_role_policy).Statement[0].Principal.Federated == "accounts.google.com"
    error_message = "A Google identity's role still trusts Google's provider."
  }
  assert {
    condition     = keys(output.oidc_provider_arns) == ["https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"] && output.oidc_provider_arns["https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"] == "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
    error_message = "The module outputs the existing provider for its issuer."
  }
}

run "refuses_an_existing_provider_missing_a_client_id" {
  command = plan

  variables {
    existing_oidc_provider_arns = {
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0" = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
    }
  }

  override_data {
    target = data.aws_iam_openid_connect_provider.existing["azure-scheduler"]
    values = {
      client_id_list = ["00000000-0000-0000-0000-0000000000c9"]
    }
  }

  expect_failures = [data.aws_iam_openid_connect_provider.existing]
}

run "refuses_an_existing_provider_of_another_issuer" {
  command = plan

  variables {
    existing_oidc_provider_arns = {
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0" = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000d/v2.0"
    }
  }

  expect_failures = [var.existing_oidc_provider_arns]
}

run "refuses_an_existing_provider_no_identity_uses" {
  command = plan

  variables {
    existing_oidc_provider_arns = {
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000d/v2.0" = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-00000000000d/v2.0"
    }
  }

  expect_failures = [var.existing_oidc_provider_arns]
}

run "refuses_an_azure_identity_without_its_client_id" {
  command = plan

  variables {
    identities = {
      serve = {
        provider = "azure"
        issuer   = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
        subject  = "00000000-0000-0000-0000-0000000000b1"
        audience = "00000000-0000-0000-0000-0000000000c1"
      }
    }
  }

  expect_failures = [var.identities]
}

run "refuses_further_client_ids_of_an_issuer_it_makes_no_provider_for" {
  command = plan

  variables {
    further_client_ids = {
      "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000d/v2.0" = ["00000000-0000-0000-0000-0000000000d9"]
    }
  }

  expect_failures = [var.further_client_ids]
}
