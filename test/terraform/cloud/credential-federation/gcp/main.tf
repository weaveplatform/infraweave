# The relying parties a cloud-credential-federation run deploys into on
# gcp, in the federation project landing-zone/gcp creates beside the lab
# project, where no CI, reaper or key-encryption identity lives: one
# workload identity pool with a provider per issuer a run's credential
# comes from, the service accounts a run or a launcher impersonates, and
# one bucket per relying party holding one object of random content, whose
# SHA-256 a run that read it answers to prove which principal it holds.
# Each credential issuing path has relying parties that grant and one that
# refuses:
#
#   infraweave-issued-oidc-token  the deployment provider admits the
#                                 issuer's tokens of the run space;
#                                 token-impersonated is read as the token
#                                 service account, which fed-gcp-token's
#                                 runs may impersonate, and token-direct
#                                 by those runs' federated principal
#                                 itself; token-other-space is read
#                                 through the other-space provider, whose
#                                 condition names a space no run is in.
#   server-assumed-cloud-role     server is read as the stack's dedicated
#                                 service account, which the product
#                                 creates when the run creates the
#                                 integration, so a gherkin step grants
#                                 it the bucket at run time;
#                                 server-ungranted is never granted.
#   worker-assumed-cloud-role     the worker-<cloud> providers admit each
#                                 attached pool's launcher by its exact
#                                 issuer, subject and token audience,
#                                 which may impersonate the worker service account;
#                                 worker-untrusted's provider admits a
#                                 subject no launcher has.
#
# Each refusal differs from its granting twin in the one value that
# refuses it, so a run it refuses is refused for that value alone.

locals {
  owner = var.ownership.owner
  # journal.ShortID(owner). A service account ID is at most 30 characters
  # and a pool ID 32, so every ID carries the short ID, never the owner.
  # A deleted pool keeps its ID for 30 days; the owner is new for every
  # run, so no run reuses one.
  short   = substr(sha256(local.owner), 0, 10)
  pool_id = "iwfed-${local.short}"

  # The hosting root's labels: Google label keys and values admit only
  # lowercase letters, digits, underscores and hyphens, up to 63
  # characters, so io.infraweave.lab.owner is io_infraweave_lab_owner here,
  # which the reaper's asset search queries.
  labels = merge(
    {
      for k, v in var.ownership.labels :
      substr(replace(lower(k), "/[^a-z0-9_-]/", "_"), 0, 63) => substr(replace(lower(v), "/[^a-z0-9_-]/", "_"), 0, 63)
    },
    {
      io_infraweave_lab_owner      = local.owner
      io_infraweave_lab_expires_at = substr(replace(lower(var.ownership.expires_at), "/[^a-z0-9_-]/", "_"), 0, 63)
    },
  )

  # The stacks whose runs the proofs make. The token stack's callerId is
  # the principal set the token service account admits, and its default
  # subject, space:<space_id>:stack:fed-gcp-token:run_type:<type>:scope:
  # <scope>, stays within the 127 bytes of google.subject.
  token_stack  = "fed-gcp-token"
  server_stack = "fed-gcp-server"

  # The pool as a principal identifier names the project by its number.
  pool_principal = "iam.googleapis.com/projects/${var.project_number}/locations/global/workloadIdentityPools/${google_iam_workload_identity_pool.federation.workload_identity_pool_id}"

  # A run's token as test/fixtures/federation/gcp/provider.json maps it.
  token_mapping = {
    "google.subject"   = "assertion.sub"
    "attribute.space"  = "assertion.spaceId"
    "attribute.caller" = "assertion.callerId"
    "attribute.scope"  = "assertion.scope"
  }

  # A launcher's token names only its identity.
  worker_mapping = {
    "google.subject" = "assertion.sub"
  }

  # Every provider of the pool by its ID. audiences null leaves a
  # provider its default audience, its own full resource name, which no
  # worker identity's token is issued for.
  providers = merge(
    {
      deployment = {
        issuer    = var.issuer
        audiences = [var.audience]
        mapping   = local.token_mapping
        condition = "attribute.space == '${var.space_id}'"
      }
      other-space = {
        issuer    = var.issuer
        audiences = [var.audience]
        mapping   = local.token_mapping
        condition = "attribute.space == 'other-${local.short}'"
      }
      worker-untrusted = {
        issuer    = "https://accounts.google.com"
        audiences = null
        mapping   = local.worker_mapping
        condition = "assertion.sub == 'nobody-${local.short}'"
      }
    },
    {
      for cloud, w in var.worker_identities : "worker-${cloud}" => {
        issuer    = w.issuer
        audiences = [w.token_audience]
        mapping   = local.worker_mapping
        condition = "assertion.sub == '${w.subject}'"
      } if w != null
    },
  )

  # One bucket per relying party but the worker ones, which read one
  # bucket whatever pool a run is on.
  buckets = [
    "token-impersonated", "token-direct", "token-other-space",
    "server", "server-ungranted",
    "worker", "worker-untrusted",
  ]

  # The service accounts by key, and the buckets each may read.
  accounts = {
    token  = ["token-impersonated", "token-other-space"]
    worker = ["worker", "worker-untrusted"]
  }

  # Each bucket a principal reads, by "<bucket>/<principal key>": the
  # service accounts' own, and token-direct for the token stack's runs'
  # federated principal set, with no service account between.
  readers = merge(
    merge([
      for key, buckets in local.accounts : {
        for b in buckets : "${b}/${key}" => { bucket = b, member = google_service_account.party[key].member }
      }
    ]...),
    {
      "token-direct/token-runs" = { bucket = "token-direct", member = "principalSet://${local.pool_principal}/attribute.caller/${local.token_stack}" }
    },
  )

  # Who may impersonate each service account: the token stack's runs, and
  # each attached pool's launcher by its subject.
  impersonators = merge(
    {
      "token/token-runs" = { account = "token", member = "principalSet://${local.pool_principal}/attribute.caller/${local.token_stack}" }
    },
    {
      for cloud, w in var.worker_identities : "worker/${cloud}" => {
        account = "worker"
        member  = "principal://${local.pool_principal}/subject/${w.subject}"
      } if w != null
    },
  )
}

resource "google_iam_workload_identity_pool" "federation" {
  workload_identity_pool_id = local.pool_id
  display_name              = local.pool_id
  description               = "The credential federation relying parties of ${local.owner}"
}

resource "google_iam_workload_identity_pool_provider" "party" {
  for_each                           = local.providers
  workload_identity_pool_id          = google_iam_workload_identity_pool.federation.workload_identity_pool_id
  workload_identity_pool_provider_id = each.key
  display_name                       = each.key
  attribute_mapping                  = each.value.mapping
  attribute_condition                = each.value.condition

  oidc {
    issuer_uri        = each.value.issuer
    allowed_audiences = each.value.audiences
  }
}

# The reaper deletes an account only when its display name or description
# carries the owner as a word.
resource "google_service_account" "party" {
  for_each     = local.accounts
  account_id   = "${local.pool_id}-${each.key}"
  display_name = "infraweave federation ${each.key} ${local.owner}"
}

resource "google_service_account_iam_member" "impersonate" {
  for_each           = local.impersonators
  service_account_id = google_service_account.party[each.value.account].name
  role               = "roles/iam.workloadIdentityUser"
  member             = each.value.member
}

# The hosting root's bucket settings: uniform access, so every read is
# decided by the bucket's IAM alone, no public access, and emptied on
# destroy.
resource "google_storage_bucket" "party" {
  for_each                    = toset(local.buckets)
  name                        = "${local.owner}-fed-${each.key}"
  location                    = var.region
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  force_destroy               = true
  labels                      = local.labels
}

resource "random_id" "value" {
  for_each    = toset(local.buckets)
  byte_length = 32
}

resource "google_storage_bucket_object" "value" {
  for_each     = toset(local.buckets)
  name         = "value"
  bucket       = google_storage_bucket.party[each.key].name
  content_type = "text/plain"
  content      = random_id.value[each.key].hex
}

resource "google_storage_bucket_iam_member" "reader" {
  for_each = local.readers
  bucket   = google_storage_bucket.party[each.value.bucket].name
  role     = "roles/storage.objectViewer"
  member   = each.value.member
}
