# The zone sits in a resource group of its own, apart from every batch's
# platform group, so destroying a platform never reaches it.
resource "azurerm_resource_group" "dns" {
  name     = "infraweave-lab-dns"
  location = var.location
}

resource "azurerm_dns_zone" "lab" {
  name                = var.domain
  resource_group_name = azurerm_resource_group.dns.name
}
