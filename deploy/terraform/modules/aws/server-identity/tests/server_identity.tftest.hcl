# The module against a mock AWS provider: nothing is read from or
# written to an account.

mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = {
      account_id = "111111111111"
    }
  }
  mock_data "aws_iam_outbound_web_identity_federation" {
    defaults = {
      issuer_identifier = "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws"
    }
  }
  mock_resource "aws_iam_role" {
    defaults = {
      arn = "arn:aws:iam::111111111111:role/infraweave-mode"
    }
  }
}

variables {
  name_prefix = "infraweave-"
}

run "creates_one_identity_per_process_mode" {
  command = apply

  assert {
    condition     = toset(keys(aws_iam_role.this)) == toset(["serve", "scheduler"])
    error_message = "The module creates a role for each default process mode and no other."
  }
  assert {
    condition     = aws_iam_role.this["serve"].name == "infraweave-serve" && aws_iam_role.this["scheduler"].name == "infraweave-scheduler"
    error_message = "Each role's name is name_prefix followed by its process mode."
  }
  assert {
    condition = jsondecode(aws_iam_role.this["serve"].assume_role_policy).Statement == [{
      Effect    = "Allow"
      Principal = { Service = "pods.eks.amazonaws.com" }
      Action    = ["sts:AssumeRole", "sts:TagSession"]
    }]
    error_message = "EKS Pod Identity assumes and tags the role, under no other condition."
  }
  assert {
    condition     = toset(keys(aws_iam_role_policy.integration)) == toset(["serve", "scheduler"])
    error_message = "Each process mode's role gets its integration grants."
  }
}

run "another_service_is_held_to_the_account" {
  command = apply

  variables {
    service_principal = "ecs-tasks.amazonaws.com"
    process_modes     = ["server"]
    role_scope = {
      path                 = "/infraweave/"
      name_prefix          = "infraweave-"
      permissions_boundary = "arn:aws:iam::111111111111:policy/boundary"
    }
  }

  assert {
    condition = jsondecode(aws_iam_role.this["server"].assume_role_policy).Statement == [{
      Effect    = "Allow"
      Principal = { Service = "ecs-tasks.amazonaws.com" }
      Action    = ["sts:AssumeRole"]
      Condition = { StringEquals = { "aws:SourceAccount" = "111111111111" } }
    }]
    error_message = "Another service may only assume the role for this account's resources."
  }
  assert {
    condition     = aws_iam_role.this["server"].path == "/infraweave/" && aws_iam_role.this["server"].permissions_boundary == "arn:aws:iam::111111111111:policy/boundary"
    error_message = "The role carries role_scope's path and permissions boundary."
  }
}

run "refuses_a_name_outside_the_role_scope" {
  command = plan

  variables {
    role_scope = { name_prefix = "other-" }
  }

  expect_failures = [aws_iam_role.this]
}

run "takes_existing_identities_and_creates_none" {
  command = apply

  variables {
    roles = {
      serve     = "arn:aws:iam::222222222222:role/platform/existing-serve"
      scheduler = "arn:aws:iam::222222222222:role/existing-scheduler"
    }
  }

  assert {
    condition     = length(aws_iam_role.this) == 0
    error_message = "Given roles, the module creates none."
  }
  assert {
    condition     = aws_iam_role_policy.integration["serve"].role == "existing-serve" && aws_iam_role_policy.integration["scheduler"].role == "existing-scheduler"
    error_message = "The integration grants go on the given roles, named by their ARNs' last segment."
  }
  assert {
    condition     = output.identities.serve.role_arn == "arn:aws:iam::222222222222:role/platform/existing-serve"
    error_message = "The output names the given role."
  }
}

run "refuses_roles_for_other_process_modes" {
  command = plan

  variables {
    roles = { serve = "arn:aws:iam::222222222222:role/existing-serve" }
  }

  expect_failures = [var.roles]
}

run "grants_only_the_integration_grants" {
  command = apply

  variables {
    integration_role_arns = ["arn:aws:iam::333333333333:role/integration"]
  }

  assert {
    condition = jsondecode(aws_iam_role_policy.integration["serve"].policy).Statement == [{
      Sid      = "AssumeIntegrationRoles"
      Effect   = "Allow"
      Action   = ["sts:AssumeRole", "sts:TagSession"]
      Resource = ["arn:aws:iam::333333333333:role/integration"]
    }]
    error_message = "Without outbound_web_identity, a role may only assume and tag the integration roles."
  }
  assert {
    condition     = alltrue([for p in aws_iam_role_policy.integration : p.policy == aws_iam_role_policy.integration["serve"].policy])
    error_message = "Every process mode holds the same integration grants."
  }
}

run "grants_web_identity_tokens_with_outbound_web_identity" {
  command = apply

  variables {
    outbound_web_identity = true
  }

  assert {
    condition = jsondecode(aws_iam_role_policy.integration["scheduler"].policy).Statement == [
      {
        Sid      = "AssumeIntegrationRoles"
        Effect   = "Allow"
        Action   = ["sts:AssumeRole", "sts:TagSession"]
        Resource = ["arn:aws:iam::*:role/*"]
      },
      {
        Sid      = "GetWebIdentityToken"
        Effect   = "Allow"
        Action   = ["sts:GetWebIdentityToken"]
        Resource = "*"
      },
    ]
    error_message = "With outbound_web_identity, a role may also ask for web identity tokens, and nothing else."
  }
}

run "grants_web_identity_tokens_for_every_audience_without_named_audiences" {
  command = apply

  variables {
    outbound_web_identity = true
  }

  assert {
    condition     = alltrue([for s in jsondecode(aws_iam_role_policy.integration["serve"].policy).Statement : !can(s.Condition)])
    error_message = "Without web_identity_token_audiences, no condition limits the audiences a role may ask a token for."
  }
}

run "grants_web_identity_tokens_only_for_named_audiences" {
  command = apply

  variables {
    outbound_web_identity = true
    web_identity_token_audiences = [
      "api://AzureADTokenExchange",
      "https://iam.googleapis.com/projects/000000000000/locations/global/workloadIdentityPools/infraweave/providers/server",
    ]
  }

  assert {
    condition = jsondecode(aws_iam_role_policy.integration["serve"].policy).Statement[1] == {
      Sid      = "GetWebIdentityToken"
      Effect   = "Allow"
      Action   = ["sts:GetWebIdentityToken"]
      Resource = "*"
      Condition = {
        "ForAllValues:StringEquals" = {
          "sts:IdentityTokenAudience" = [
            "api://AzureADTokenExchange",
            "https://iam.googleapis.com/projects/000000000000/locations/global/workloadIdentityPools/infraweave/providers/server",
          ]
        }
        Null = { "sts:IdentityTokenAudience" = "false" }
      }
    }
    error_message = "With web_identity_token_audiences, a role may ask a token only for those audiences, and a request naming no audience is refused."
  }
  assert {
    condition     = alltrue([for p in aws_iam_role_policy.integration : p.policy == aws_iam_role_policy.integration["serve"].policy])
    error_message = "Every process mode holds the same audience limit."
  }
}

run "refuses_an_empty_audience_list" {
  command = plan

  variables {
    outbound_web_identity        = true
    web_identity_token_audiences = []
  }

  expect_failures = [var.web_identity_token_audiences]
}

run "refuses_audiences_without_outbound_web_identity" {
  command = plan

  variables {
    web_identity_token_audiences = ["api://AzureADTokenExchange"]
  }

  expect_failures = [var.web_identity_token_audiences]
}

run "outputs_issuer_and_subject" {
  command = apply

  variables {
    outbound_web_identity = true
  }

  assert {
    condition     = output.identities.serve.issuer == "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws"
    error_message = "The issuer is the account's outbound identity federation issuer."
  }
  assert {
    condition     = alltrue([for mode, id in output.identities : id.subject == id.role_arn && id.role_name == aws_iam_role.this[mode].name])
    error_message = "Each identity's subject is its role's ARN."
  }
}

run "outputs_no_issuer_without_outbound_web_identity" {
  command = apply

  assert {
    condition     = alltrue([for id in output.identities : id.issuer == ""])
    error_message = "Without outbound_web_identity the roles sign no token, so no issuer is output."
  }
}
