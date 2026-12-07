# The dedicated Azure subscription of the cloud tests. Lab subscriptions
# come from the tenant's administrators rather than from a billing scope,
# so this root adopts an existing one by ID and creates nothing; its state
# carries the subscription and tenant the other Azure roots apply into.
# Their resource providers are registered by the roots that use them.

data "azurerm_subscription" "lab" {
  subscription_id = var.subscription_id
}
