# The create branch's network: one VNet whose node subnet leaves through a
# NAT gateway with a static public address, and no inbound path to the
# nodes. Azure CNI Overlay gives Pods and Services addresses outside the
# VNet, so the node subnet needs room only for nodes.

locals {
  create_network = var.network.mode == "create"
}

resource "azurerm_virtual_network" "workers" {
  count               = local.create_network ? 1 : 0
  name                = var.cluster.name
  resource_group_name = local.group
  location            = local.location
  address_space       = [var.network.create.vnet_cidr]
  tags                = local.tags
}

# The lower half of the VNet: a /24 VNet still fits 120 nodes, more than
# the user pool's bound.
resource "azurerm_subnet" "nodes" {
  count                = local.create_network ? 1 : 0
  name                 = "nodes"
  resource_group_name  = local.group
  virtual_network_name = azurerm_virtual_network.workers[0].name
  address_prefixes     = [cidrsubnet(var.network.create.vnet_cidr, 1, 0)]
  # Egress is the NAT gateway alone, never Azure's implicit default
  # outbound address.
  default_outbound_access_enabled = false
}

resource "azurerm_public_ip" "nat" {
  count               = local.create_network ? 1 : 0
  name                = "${var.cluster.name}-nat"
  resource_group_name = local.group
  location            = local.location
  allocation_method   = "Static"
  sku                 = "Standard"
  tags                = local.tags
}

resource "azurerm_nat_gateway" "workers" {
  count               = local.create_network ? 1 : 0
  name                = var.cluster.name
  resource_group_name = local.group
  location            = local.location
  sku_name            = "Standard"
  tags                = local.tags
}

resource "azurerm_nat_gateway_public_ip_association" "workers" {
  count                = local.create_network ? 1 : 0
  nat_gateway_id       = azurerm_nat_gateway.workers[0].id
  public_ip_address_id = azurerm_public_ip.nat[0].id
}

resource "azurerm_subnet_nat_gateway_association" "nodes" {
  count          = local.create_network ? 1 : 0
  subnet_id      = azurerm_subnet.nodes[0].id
  nat_gateway_id = azurerm_nat_gateway.workers[0].id

  depends_on = [azurerm_nat_gateway_public_ip_association.workers]
}

locals {
  subnet_id     = local.create_network ? azurerm_subnet.nodes[0].id : var.network.existing.subnet_id
  vnet_id       = local.create_network ? azurerm_virtual_network.workers[0].id : var.network.existing.vnet_id
  outbound_type = local.create_network ? "userAssignedNATGateway" : var.network.existing.outbound_type
}
