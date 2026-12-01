# The Entra sign-in of an infraweave server hosted on AWS: a federated
# identity credential on the lab's existing Entra application admits the
# server's role by its ARN, under the AWS account's outbound identity
# federation issuer, so the server signs in as that application with the
# role's web identity token for api://AzureADTokenExchange and holds no
# client secret. With cloud.azure.identity platform the credential
# trusts the server's own federation issuer and the subject
# infraweave.server instead. Launchers need no credential here: a
# WORKER_IDENTITY integration's own application trusts the pool's
# AWS_IAM_ROLE when the integration is attached.
# ref: decision 0020 § "Hosting across AWS and Azure"

resource "azuread_application_federated_identity_credential" "aws" {
  for_each       = var.entra_application_object_id == null || var.aws_web_identity_issuer == null ? {} : var.aws_roles
  application_id = "/applications/${var.entra_application_object_id}"
  display_name   = "infraweave-aws-${each.key}"
  description    = "The infraweave ${each.key} hosted on AWS as the role ${each.value}."
  issuer         = var.aws_web_identity_issuer
  subject        = each.value
  audiences      = ["api://AzureADTokenExchange"]
}

resource "azuread_application_federated_identity_credential" "platform" {
  count          = var.entra_application_object_id == null || var.platform_federation_issuer == null ? 0 : 1
  application_id = "/applications/${var.entra_application_object_id}"
  display_name   = "infraweave-platform"
  description    = "The infraweave server's own assertions under its federation issuer."
  issuer         = var.platform_federation_issuer
  subject        = "infraweave.server"
  audiences      = ["api://AzureADTokenExchange"]
}
