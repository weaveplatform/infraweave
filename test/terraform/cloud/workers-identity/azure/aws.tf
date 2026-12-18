# The Entra sign-in of an infraweave server hosted on AWS: a federated
# identity credential on operator.tf's operator application admits the
# server's role by its ARN, under the AWS account's outbound identity
# federation issuer, so the server signs in as that application with the
# role's web identity token for api://AzureADTokenExchange and holds no
# client secret. With cloud.azure.identity platform the credential
# trusts the server's own federation issuer and the subject
# infraweave.server instead. Launchers need no credential here: a
# WORKER_IDENTITY integration's own application trusts the pool's
# AWS_IAM_ROLE when the integration is attached.
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  aws_credentials = var.aws_web_identity_issuer == null ? {} : {
    for name, arn in var.aws_roles : "infraweave-aws-${name}" => { issuer = var.aws_web_identity_issuer, subject = arn }
  }
  platform_credential = var.platform_federation_issuer == null ? {} : {
    "infraweave-platform" = { issuer = var.platform_federation_issuer, subject = "infraweave.server" }
  }
}

moved {
  from = azuread_application_federated_identity_credential.aws["server"]
  to   = module.operator_application.azuread_application_federated_identity_credential.server["infraweave-aws-server"]
}

moved {
  from = azuread_application_federated_identity_credential.platform[0]
  to   = module.operator_application.azuread_application_federated_identity_credential.server["infraweave-platform"]
}
