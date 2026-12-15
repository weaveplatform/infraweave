# One public origin: the hostname joins its app unbound, the managed
# certificate validates through it and the CNAME, and the Azure CLI binds
# them. Each step changes the app's environment, which takes one change at
# a time and refuses another while one is in progress ("modification is in
# progress"), so a root with several origins applies them one after the other.

terraform {
  required_providers {
    azurerm = {
      source = "hashicorp/azurerm"
    }
  }
}

variable "domain" {
  description = "The origin's hostname."
  type        = string
}

variable "app" {
  description = "The Container App the hostname serves."
  type        = object({ id = string, name = string })
}

variable "environment_id" {
  description = "The Container Apps environment that issues the certificate."
  type        = string
}

variable "subscription_id" {
  description = "The subscription the Azure CLI binds in."
  type        = string
}

variable "resource_group" {
  description = "The app's resource group."
  type        = string
}

variable "tags" {
  description = "The owner tags."
  type        = map(string)
}

resource "azurerm_container_app_custom_domain" "origin" {
  name             = var.domain
  container_app_id = var.app.id

  lifecycle {
    ignore_changes = [certificate_binding_type, container_app_environment_certificate_id]
  }
}

resource "azurerm_container_app_environment_managed_certificate" "origin" {
  name                         = var.app.name
  container_app_environment_id = var.environment_id
  subject_name                 = var.domain
  domain_control_validation    = "CNAME"
  tags                         = var.tags

  depends_on = [azurerm_container_app_custom_domain.origin]
}

# azurerm_container_app_custom_domain binds only certificates uploaded to
# the environment, never a managed one, so the Azure CLI binds it; the
# applying shell must be signed in with az. Destroy unbinds it first,
# since Container Apps refuses to delete a certificate a hostname uses;
# the hostname's own resource then finds nothing to remove.
resource "terraform_data" "certificate_binding" {
  triggers_replace = [
    azurerm_container_app_custom_domain.origin.id,
    azurerm_container_app_environment_managed_certificate.origin.id,
  ]

  input = {
    subscription   = var.subscription_id
    resource_group = var.resource_group
    app            = var.app.name
    domain         = azurerm_container_app_custom_domain.origin.name
    certificate    = azurerm_container_app_environment_managed_certificate.origin.id
  }
  provisioner "local-exec" {
    command = "az containerapp hostname bind --subscription \"$SUBSCRIPTION\" --resource-group \"$RESOURCE_GROUP\" --name \"$APP\" --hostname \"$DOMAIN\" --certificate \"$CERTIFICATE\" --output none"
    environment = {
      SUBSCRIPTION   = self.input.subscription
      RESOURCE_GROUP = self.input.resource_group
      APP            = self.input.app
      DOMAIN         = self.input.domain
      CERTIFICATE    = self.input.certificate
    }
  }

  # A hostname the app no longer lists, or an app already gone, leaves
  # nothing to unbind; a failed sign-in surfaces as the certificate's
  # failed delete.
  provisioner "local-exec" {
    when    = destroy
    command = "if az containerapp hostname list --subscription \"$SUBSCRIPTION\" --resource-group \"$RESOURCE_GROUP\" --name \"$APP\" --query \"[?name=='$DOMAIN'].name\" --output tsv | grep -qx \"$DOMAIN\"; then az containerapp hostname delete --subscription \"$SUBSCRIPTION\" --resource-group \"$RESOURCE_GROUP\" --name \"$APP\" --hostname \"$DOMAIN\" --yes --output none; fi"
    environment = {
      SUBSCRIPTION   = self.input.subscription
      RESOURCE_GROUP = self.input.resource_group
      APP            = self.input.app
      DOMAIN         = self.input.domain
    }
  }
}

output "certificate_id" {
  description = "The managed certificate's ID, for cleanup's readback."
  value       = azurerm_container_app_environment_managed_certificate.origin.id
  depends_on  = [terraform_data.certificate_binding]
}
