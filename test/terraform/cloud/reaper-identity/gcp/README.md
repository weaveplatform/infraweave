# reaper-identity/gcp

The Google Cloud identity of the cloud resource reaper: a service
account, `infraweave-lab-reaper`, that only
`.github/workflows/cloud-resource-reaper.yml` run from `main` in this
repository's `cloud-cleanup` environment can impersonate. The workload
identity pool `infraweave-reaper` has one provider, `github`, whose
condition names the repository ID, the environment and the workflow on
`refs/heads/main`, and no `cloud-run/*` branch. The service account admits
the pool's tokens of that environment. Renaming the workflow file takes a
re-apply of this root, since the condition names it.

| Grant | Where | What it allows |
|---|---|---|
| `roles/cloudasset.viewer`, `roles/browser` | the project | the owner search (`gcloud asset search-all-resources`) and the project's metadata |
| `infraweaveLabReaper` | the project | get, list and delete of GKE clusters, VPC networks, subnetworks and routers, the load balancer's parts, global addresses, Cloud Run services, Cloud SQL instances, Secret Manager secrets, Artifact Registry repositories, service accounts, among them any stack's integration account in the project, custom roles and workload identity pools, and delete of their providers; removing a network's peering; get and resize of the managed instance groups of a GKE cluster's node pools, which the reaper scales to 0 and reads back stable before the cluster's delete; the operation reads a delete or a resize waits on |
| `infraweaveLabReaperBuckets` | the project, except each bucket in `protected_bucket_names` | get, list and delete of buckets and their objects |
| `infraweaveLabReaperKeys` | the project, except the key ring `protected_key_ring` | get and list of keys, and list and destroy of key versions |
| `infraweaveLabReaperRecords` | the zone `lab_dns_managed_zone` | list and delete of record sets through a change; never the zone |
| `roles/cloudasset.viewer`, `infraweaveLabReaperFederation` | the federation project `federation_project_id` | the owner search there, and get, list and delete of workload identity pools, service accounts, buckets and their objects, and delete of the pools' providers; a project's custom role binds in that project alone, so the federation project has its own |
| `infraweaveLabReaperIntegration` | the integration project `integration_project_id` | get, list and delete of service accounts, the stacks' integration accounts the runs' servers create there; the project holds nothing else, and no condition can name a service account, so the reaper's own check of the account ID is the limit |

No role holds a permission on the project, managed zones, service account
keys or any IAM policy, and none holds a create or update permission but
`dns.changes.create`, through which Cloud DNS deletes a record set, and
`compute.instanceGroupManagers.update`, through which a node pool's
instance groups are scaled to 0: a group whose zone cannot supply its
machines stays unstable, and the delete of its cluster waits on it.

## Why the limit is the project and the names

IAM conditions cannot test a resource's labels, and resource-name
conditions exist for Cloud Storage and Cloud KMS but not for GKE, Cloud
Run or IAM, whose service accounts, custom roles and workload identity
pools no condition can name. So the identity is limited by
the dedicated project, the permission list, the two name exclusions and
`infraweave-lab reap`'s own check of the owner label before every
delete. Cloud KMS never deletes a key ring and keeps a destroyed key's
record, so the reaper never counts a key ring or a key as remaining.

The residual, the one-time resources in the project the roles can still
delete:

- `workers-identity/gcp`'s service accounts `infraweave-workers-ci`,
  `infraweave-workers-node` and `infraweave-workers-platform`, and its
  platform network `infraweave-workers-platform`, that network's
  subnetwork, the global address `infraweave-workers-platform-services`
  and the private services peering;
- `objectstore/gcp`'s service accounts `objectstore-ci-writer` and
  `objectstore-ci-deleter` and its custom roles
  `infraweaveObjectstoreWriter` and `infraweaveObjectstoreDeleter`;
- `kek/gcp`'s service account `infraweave-kek-ci`;
- the workload identity pools and their providers of the one-time roots:
  `workers-identity/gcp`'s `infraweave-workers`, `objectstore/gcp`'s
  `infraweave-ci`, `kek/gcp`'s `infraweave-kek` and this root's
  `infraweave-reaper`;
- this root's own service account and custom roles.

None of them carries the owner label, the relying-party pool's ID
`iwfed-<short ID>` or an integration account's ID, `iw-` and a ULID,
so `infraweave-lab reap` never deletes one;
re-applying its root restores any of them but a pool, whose ID Google
keeps for 30 days after a delete: `gcloud iam workload-identity-pools
undelete` restores it, with its providers.

The federation project holds only the credential federation relying
parties, none of them one-time, so the reaper's role there needs no
exclusion.

## Inputs

`terraform.tfvars`, which stays out of the repository:

| Variable | From |
|---|---|
| `project_id`, `project_number` | `landing-zone/gcp`'s outputs of those names |
| `federation_project_id`, `federation_project_number` | `landing-zone/gcp`'s outputs of those names, which `REAPER_GCP_IDENTIFIERS` carries so the reaper reads and cleans that project too |
| `integration_project_id` | `landing-zone/gcp`'s output of that name, which `REAPER_GCP_IDENTIFIERS` carries so the reaper sweeps that project's integration accounts too |
| `lab_dns_managed_zone` | `dns/gcp`'s `dns_managed_zone` |
| `protected_bucket_names` | `[<objectstore/gcp's bucket>]` |

Apply it as a project owner:

```sh
infraweave-lab bootstrap reaper-identity/gcp
```

It writes `REAPER_GCP_WORKLOAD_IDENTITY_PROVIDER`,
`REAPER_GCP_SERVICE_ACCOUNT` and `REAPER_GCP_IDENTIFIERS` as secrets of
`cloud-cleanup`.
