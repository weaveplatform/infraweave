# The relying parties a cloud-credential-federation run deploys into on
# azure, in the worker stages' resource group of the lab subscription,
# which workers-identity/azure creates and the reaper may delete in: a
# storage account with one private container per relying party, holding
# one blob of random content, whose SHA-256 a run that read it answers to
# prove which principal it holds. Each credential issuing path has
# relying parties that grant and one that refuses:
#
#   infraweave-issued-oidc-token  token is a user-assigned identity whose
#                                 federated credentials trust the issuer
#                                 for each run of the run space's
#                                 fed-azure-token, by exact subject;
#                                 token-other-stack trusts the same runs
#                                 of fed-azure-elsewhere, so Entra refuses
#                                 fed-azure-token the exchange.
#   server-assumed-cloud-role     server and the worker-<cloud> containers
#   worker-assumed-cloud-role     are read as the Entra application the
#                                 server creates for an Azure integration,
#                                 which exists only once the run creates
#                                 the integration, so a gherkin step grants
#                                 it the container at run time;
#                                 server-ungranted and worker-ungranted
#                                 are never granted, so Azure Storage
#                                 refuses the read.
#
# Of the principals a run holds, only the two token identities are granted
# anything here: Storage Blob Data Reader on their own container.

data "azurerm_client_config" "current" {}

locals {
  owner = var.ownership.owner
  # journal.ShortID(owner): a storage account name is global and at most
  # 24 lowercase letters and digits, and iwfed<short> is 15.
  short = substr(sha256(local.owner), 0, 10)
  # The expiry travels beside the labels, so a sweep reads it from the
  # resource alone.
  tags = merge(var.ownership.labels, { "io.infraweave.lab.expires-at" = var.ownership.expires_at })

  # The stacks whose runs the proofs make. Entra compares a subject byte
  # for byte, so the slugs are fixed; the run space is the run's own, so
  # they cannot collide. No stack of the run space is fed-azure-elsewhere.
  token_stack     = "fed-azure-token"
  elsewhere_stack = "fed-azure-elsewhere"
  server_stack    = "fed-azure-server"

  # The run types and scopes a run's token names, by the credential's name:
  # a tracked run reads while it plans and writes while it applies, a
  # proposed run only reads, and a task and a destroy run write.
  runs = {
    tracked-read  = { run_type = "TRACKED", scope = "read" }
    tracked-write = { run_type = "TRACKED", scope = "write" }
    proposed-read = { run_type = "PROPOSED", scope = "read" }
    task-write    = { run_type = "TASK", scope = "write" }
    destroy-write = { run_type = "DESTROY", scope = "write" }
  }

  # The token identities by key, each with the stack its credentials name.
  identities = {
    token             = local.token_stack
    token-other-stack = local.elsewhere_stack
  }

  # One federated credential per identity and run, under the default
  # subject template space:{spaceId}:{callerType}:{callerId}:run_type:
  # {runType}:scope:{scope}.
  credentials = merge([
    for identity, stack in local.identities : {
      for name, run in local.runs : "${identity}/${name}" => {
        identity = identity
        name     = name
        subject  = "space:${var.space_id}:stack:${stack}:run_type:${run.run_type}:scope:${run.scope}"
      }
    }
  ]...)

  # Every relying party by its key, which names its container. grant is
  # how its principal is given the container: direct here, at run time by
  # a gherkin step, or never. stack is the stack whose runs a proof makes
  # against it.
  parties = merge(
    {
      token = {
        credential_issuing_path = "infraweave-issued-oidc-token"
        worker_pool_cloud       = null
        expect                  = "granted"
        grant                   = "direct"
        stack                   = local.token_stack
      }
      token-other-stack = {
        credential_issuing_path = "infraweave-issued-oidc-token"
        worker_pool_cloud       = null
        expect                  = "refused"
        grant                   = "direct"
        stack                   = local.token_stack
      }
      server = {
        credential_issuing_path = "server-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "granted"
        grant                   = "granted-at-run-time"
        stack                   = local.server_stack
      }
      server-ungranted = {
        credential_issuing_path = "server-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "refused"
        grant                   = "never"
        stack                   = local.server_stack
      }
      # Every pool's workers are refused it, so it names no pool.
      worker-ungranted = {
        credential_issuing_path = "worker-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "refused"
        grant                   = "never"
        stack                   = "fed-azure-worker-ungranted"
      }
    },
    {
      for cloud in ["aws", "azure", "gcp"] : "worker-${cloud}" => {
        credential_issuing_path = "worker-assumed-cloud-role"
        worker_pool_cloud       = cloud
        expect                  = "granted"
        grant                   = "granted-at-run-time"
        stack                   = "fed-azure-worker-${cloud}"
      }
    },
  )
}

# The group outlives the run and holds other runs' resources, so every
# name here is the owner's.
data "azurerm_resource_group" "federation" {
  name = var.resource_group_name
}

# The hosting root's account settings: no shared keys, so every read goes
# through Entra ID as the principal a run holds, and no public blob.
resource "azurerm_storage_account" "federation" {
  name                            = "iwfed${local.short}"
  resource_group_name             = data.azurerm_resource_group.federation.name
  location                        = data.azurerm_resource_group.federation.location
  account_kind                    = "StorageV2"
  account_tier                    = "Standard"
  account_replication_type        = "LRS"
  min_tls_version                 = "TLS1_2"
  https_traffic_only_enabled      = true
  shared_access_key_enabled       = false
  allow_nested_items_to_be_public = false
  default_to_oauth_authentication = true
  tags                            = local.tags
}

resource "azurerm_storage_container" "party" {
  for_each              = local.parties
  name                  = each.key
  storage_account_id    = azurerm_storage_account.federation.id
  container_access_type = "private"
}

resource "random_id" "value" {
  for_each    = local.parties
  byte_length = 32
}

# With shared keys off, a blob is written through the data plane, which
# no management role reaches: whoever applies the root writes the blobs
# as Storage Blob Data Contributor on the account.
resource "azurerm_role_assignment" "writer" {
  scope                = azurerm_storage_account.federation.id
  role_definition_name = "Storage Blob Data Contributor"
  principal_id         = data.azurerm_client_config.current.object_id
  principal_type       = var.applier_principal_type
}

resource "azurerm_storage_blob" "value" {
  for_each             = local.parties
  name                 = "value"
  storage_container_id = azurerm_storage_container.party[each.key].id
  type                 = "Block"
  content_type         = "text/plain"
  source_content       = random_id.value[each.key].hex

  # The data plane answers only once the writer's assignment has reached it.
  depends_on = [azurerm_role_assignment.writer]
}

resource "azurerm_user_assigned_identity" "token" {
  for_each            = local.identities
  name                = "${local.owner}-fed-${each.key}"
  resource_group_name = data.azurerm_resource_group.federation.name
  location            = data.azurerm_resource_group.federation.location
  tags                = local.tags
}

# Entra matches a credential's issuer, subject and audience exactly, and
# takes at most 20 credentials per identity; each identity has five.
resource "azurerm_federated_identity_credential" "run" {
  for_each                  = local.credentials
  name                      = each.value.name
  user_assigned_identity_id = azurerm_user_assigned_identity.token[each.value.identity].id
  issuer                    = var.issuer
  audience                  = [var.audience]
  subject                   = each.value.subject
}

resource "azurerm_role_assignment" "reader" {
  for_each             = local.identities
  scope                = azurerm_storage_container.party[each.key].id
  role_definition_name = "Storage Blob Data Reader"
  principal_id         = azurerm_user_assigned_identity.token[each.key].principal_id
  principal_type       = "ServicePrincipal"
}
