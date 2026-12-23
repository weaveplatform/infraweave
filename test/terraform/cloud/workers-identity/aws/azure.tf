# The AWS roles of infraweave processes hosted on Azure, from the
# product's aws/cross-cloud-role module: a server or a launcher whose only
# identity is a managed identity, or an AKS workload identity, assumes its
# role with the identity's token for the operator application, through an
# IAM OIDC provider of the tenant's v2.0 issuer that lists each
# identity's own client ID, so neither holds an AWS key. Each role trusts
# one identity by its object ID and client ID and may only assume the roles of
# azure_assumable_roles from its session, chained, so for an hour at most.
#
# The server's role and the tenant's provider come from one module call,
# whose provider key is the identity name server. Every other process's
# role comes from a second call that trusts that provider, since an
# account holds one provider per issuer URL, so adding a process never
# moves the provider.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  azure_issuer    = var.azure_tenant_id == null ? null : "https://login.microsoftonline.com/${var.azure_tenant_id}/v2.0"
  azure_assumable = coalescelist(var.azure_assumable_roles, [local.federation_roles])
  azure_identities = var.azure_tenant_id == null ? {} : {
    for name, object_id in var.azure_managed_identities : name => {
      provider  = "azure"
      issuer    = local.azure_issuer
      subject   = object_id
      client_id = lookup(var.azure_managed_identity_client_ids, name, null)
      audience  = var.azure_application_client_id
    }
  }
  azure_server    = { for name, id in local.azure_identities : name => id if name == "server" }
  azure_processes = { for name, id in local.azure_identities : name => id if name != "server" }
  azure_role_arns = merge(module.azure_server_role.role_arns, module.azure_process_roles.role_arns)
}

module "azure_server_role" {
  source = "../../../../../deploy/terraform/modules/aws/cross-cloud-role"

  name_prefix           = "infraweave-azure-"
  role_scope            = { path = "/infraweave-azure/" }
  integration_role_arns = local.azure_assumable
  identities            = local.azure_server
  further_client_ids    = length(local.azure_server) == 0 ? {} : { (local.azure_issuer) = [for id in values(local.azure_processes) : id.client_id] }
}

module "azure_process_roles" {
  source = "../../../../../deploy/terraform/modules/aws/cross-cloud-role"

  name_prefix                 = "infraweave-azure-"
  role_scope                  = { path = "/infraweave-azure/" }
  integration_role_arns       = local.azure_assumable
  identities                  = local.azure_processes
  existing_oidc_provider_arns = length(local.azure_processes) == 0 ? {} : module.azure_server_role.oidc_provider_arns

  # The provider's ARN never changes, so without this a plan that adds a
  # process reads the provider before its client ID is listed, and refuses it.
  depends_on = [module.azure_server_role]
}

# The tenant's provider and the roles outlive the move onto the module:
# the processes' cloud.aws.role_arn names each role, and the roles' trust
# names the provider.
moved {
  from = aws_iam_openid_connect_provider.azure[0]
  to   = module.azure_server_role.aws_iam_openid_connect_provider.azure["server"]
}

moved {
  from = aws_iam_role.azure["server"]
  to   = module.azure_server_role.aws_iam_role.this["server"]
}

# The roles of infraweave processes hosted on AWS sign in to Entra ID
# with web identity tokens of their own, which the account's outbound
# identity federation issues, so they hold no Entra client secret: the
# server role through server.tf's module, the launcher role through
# launcher.tf, and the roles entra_web_identity_roles adds through the
# policy below. Each may ask only for tokens whose audience is Entra's
# token exchange, or, for the launcher, also the Google providers
# launcher.tf names.
resource "aws_iam_outbound_web_identity_federation" "this" {}

# The federation is a single per-account setting, whatever address a
# state holds it at.
moved {
  from = aws_iam_outbound_web_identity_federation.this[0]
  to   = aws_iam_outbound_web_identity_federation.this
}

locals {
  web_identity_roles = toset([for name in var.entra_web_identity_roles : name if !contains([local.server_role_name, local.launcher_role_name], name)])
}

data "aws_iam_policy_document" "web_identity" {
  statement {
    actions   = ["sts:GetWebIdentityToken"]
    resources = ["*"]

    condition {
      test     = "ForAllValues:StringEquals"
      variable = "sts:IdentityTokenAudience"
      values   = ["api://AzureADTokenExchange"]
    }
  }
}

resource "aws_iam_role_policy" "web_identity" {
  for_each = local.web_identity_roles
  name     = "entra-web-identity"
  role     = each.value
  policy   = data.aws_iam_policy_document.web_identity.json
}
