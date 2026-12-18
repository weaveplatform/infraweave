# The AWS roles of infraweave processes hosted on Google Cloud, from the
# product's aws/cross-cloud-role module: a server or a launcher whose only
# identity is a Google service account assumes its role with the
# account's ID token for sts.amazonaws.com, through Google's built-in
# provider, so neither holds an AWS key. Each role trusts one service
# account by its unique ID, which no other account can take even after
# the first is deleted, and may only assume the roles of
# gcp_assumable_roles from its session, chained, so for an hour at most.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting on Google Cloud"

module "gcp_roles" {
  source = "../../../../../deploy/terraform/modules/aws/cross-cloud-role"

  name_prefix           = "infraweave-gcp-"
  role_scope            = { path = "/infraweave-gcp/" }
  integration_role_arns = coalescelist(var.gcp_assumable_roles, [local.federation_roles])
  identities = {
    for name, unique_id in var.gcp_service_accounts : name => {
      provider = "gcp"
      issuer   = "https://accounts.google.com"
      subject  = unique_id
      audience = unique_id
    }
  }
}

# The roles outlive the move onto the module: the processes'
# cloud.aws.role_arn names each.
moved {
  from = aws_iam_role.gcp["server"]
  to   = module.gcp_roles.aws_iam_role.this["server"]
}
