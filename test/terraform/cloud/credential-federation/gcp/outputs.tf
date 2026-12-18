# What a run is handed for each relying party. On the token path the
# principal is the provider a run's token is exchanged at, and the service
# account it then impersonates unless it reads with the federated token
# itself; on the server-assumed path it is the bucket a gherkin step
# grants the stack's dedicated service account; on the worker-assumed
# path it is the provider the launcher presents its token to, the service
# account it impersonates and the audience its token is asked for.
locals {
  provider_name = { for key, p in google_iam_workload_identity_pool_provider.party : key => p.name }

  # Every relying party by its name: bucket is the bucket it reads, and
  # stack the stack whose runs a proof makes against it.
  parties = merge(
    {
      token-impersonated = {
        credential_issuing_path = "infraweave-issued-oidc-token"
        worker_pool_cloud       = null
        expect                  = "granted"
        grant                   = "direct"
        stack                   = local.token_stack
        bucket                  = "token-impersonated"
        principal = {
          workload_identity_provider = local.provider_name["deployment"]
          service_account            = google_service_account.party["token"].email
        }
      }
      token-direct = {
        credential_issuing_path = "infraweave-issued-oidc-token"
        worker_pool_cloud       = null
        expect                  = "granted"
        grant                   = "direct"
        stack                   = local.token_stack
        bucket                  = "token-direct"
        principal = {
          workload_identity_provider = local.provider_name["deployment"]
        }
      }
      token-other-space = {
        credential_issuing_path = "infraweave-issued-oidc-token"
        worker_pool_cloud       = null
        expect                  = "refused"
        grant                   = "direct"
        stack                   = local.token_stack
        bucket                  = "token-other-space"
        principal = {
          workload_identity_provider = local.provider_name["other-space"]
          service_account            = google_service_account.party["token"].email
        }
      }
      server = {
        credential_issuing_path = "server-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "granted"
        grant                   = "granted-at-run-time"
        stack                   = local.server_stack
        bucket                  = "server"
        principal = {
          project = var.project_id
          bucket  = google_storage_bucket.party["server"].name
        }
      }
      server-ungranted = {
        credential_issuing_path = "server-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "refused"
        grant                   = "never"
        stack                   = local.server_stack
        bucket                  = "server-ungranted"
        principal = {
          project = var.project_id
          bucket  = google_storage_bucket.party["server-ungranted"].name
        }
      }
      # Every pool's launchers are refused it, so it names no pool. Its
      # audience is the provider's default, the one it admits.
      worker-untrusted = {
        credential_issuing_path = "worker-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "refused"
        grant                   = "direct"
        stack                   = "fed-gcp-worker-untrusted"
        bucket                  = "worker-untrusted"
        principal = {
          workload_identity_provider = local.provider_name["worker-untrusted"]
          service_account            = google_service_account.party["worker"].email
          audience                   = "https://iam.googleapis.com/${local.provider_name["worker-untrusted"]}"
        }
      }
    },
    {
      for cloud, w in var.worker_identities : "worker-${cloud}" => {
        credential_issuing_path = "worker-assumed-cloud-role"
        worker_pool_cloud       = cloud
        expect                  = "granted"
        grant                   = "direct"
        stack                   = "fed-gcp-worker-${cloud}"
        bucket                  = "worker"
        principal = {
          workload_identity_provider = local.provider_name["worker-${cloud}"]
          service_account            = google_service_account.party["worker"].email
          audience                   = w.audience
        }
      } if w != null
    },
  )
}

# The relying parties a run proves, as the deployment manifest carries
# them. value.sha256 is what a run that read the object must answer; the
# content itself is no output.
output "relying_parties" {
  value = [for key, p in local.parties : {
    cloud                   = "gcp"
    credential_issuing_path = p.credential_issuing_path
    worker_pool_cloud       = p.worker_pool_cloud
    name                    = key
    expect                  = p.expect
    grant                   = p.grant
    stack                   = p.stack
    principal               = p.principal
    value = {
      locator = "https://storage.googleapis.com/storage/v1/b/${google_storage_bucket.party[p.bucket].name}/o/${google_storage_bucket_object.value[p.bucket].name}?alt=media"
      sha256  = sha256(random_id.value[p.bucket].hex)
    }
  }]

  # A run handed a principal before it may read its bucket, or before it
  # may impersonate its service account, would be refused for the wrong
  # reason.
  depends_on = [google_storage_bucket_iam_member.reader, google_service_account_iam_member.impersonate]
}

# Every resource this root creates that the reaper deletes, for cleanup's
# readback, in the hosting root's format. The buckets carry the owner
# label, which the asset search finds them by; the pool and the service
# accounts take no labels, so the readback describes each by its ID. The
# providers go with the pool, the objects with their bucket and the IAM
# members with what they are set on.
locals {
  owned = concat(
    [for b in google_storage_bucket.party : { kind = "bucket", id = b.name }],
    [{ kind = "workload-identity-pool", id = google_iam_workload_identity_pool.federation.id }],
    [for a in google_service_account.party : { kind = "service-account", id = a.id }],
  )
}

output "inventory" {
  value = [for e in local.owned : merge(e, {
    scope     = "projects/${var.project_id}"
    owned     = true
    owner     = var.ownership.owner
    lifecycle = "deployment"
  })]
}
