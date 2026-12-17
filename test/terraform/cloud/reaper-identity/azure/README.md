# reaper-identity/azure

The Azure identity of the cloud resource reaper, `infraweave-lab-reaper`:
a user-assigned identity in its own group, `infraweave-reaper-ci-rg`, whose
federated credential `github-cloud-cleanup` admits only a job of this
repository in the `cloud-cleanup` environment. That environment's
deployment branch rule admits `main` alone, so no `cloud-run/*` branch
reaches this identity.

| Grant | Scope | What it allows |
|---|---|---|
| `Reader` | the subscription | the readback's search for the owner tag; it changes nothing |
| `infraweave lab reaper` | each group in `run_resource_group_names` | every read and delete, the subnet, NAT gateway and public address writes that detach a NAT gateway before its delete, and deployments; never a lock's delete |
| `infraweave lab record reaper` | the zone `lab_dns_zone_id` names | reading the zone and deleting its A, CNAME and TXT record sets; never the zone |
| Microsoft Graph `Application.ReadWrite.All` | the tenant | listing every Entra application and its owners, and deleting the integrations' applications a run left; `infraweave-lab reap` deletes only one the operator application owns, whose display name starts `infraweave-` and that is older than the longest run |

## Why the limit is the scope

Azure role assignments cannot be conditioned on a resource's tag:
attribute conditions exist only for storage data actions. So the identity
is limited by where it may delete, the resource groups that hold nothing
but cloud runs' resources and the record sets of the zone, and
`infraweave-lab reap` refuses to delete a resource that does not carry
the owner tag.

`run_resource_group_names` is `workers-identity/azure`'s
`resource_group_name` (`infraweave-workers-lab-rg`, where the worker
stages build) and `platform_resource_group_name`
(`infraweave-workers-platform-rg`, which the `azure` hosting root takes
as its `resource_group_name`). It refuses a name ending `-ci-rg`, the
groups of the one-time roots: `infraweave-workers-ci-rg`,
`infraweave-kek-ci-rg`, `infraweave-objectstore-ci-rg` and this root's
own. The DNS zone's group gets nothing beyond the record role. AKS and
Container Apps create and delete the node and infrastructure groups
themselves when the cluster or environment is deleted, so the identity
needs no right there.

## What else those groups hold

The groups hold no one-time resource, but their scope holds role
assignments and one role definition that `workers-identity/azure` and
this root make, which the role's `*/delete` reaches:

- in both groups, the workers identity's `Contributor` and conditioned
  `Role Based Access Control Administrator` assignments;
- in the platform group, the role definition `infraweave workers
  platform role author` and its assignment;
- in both groups, this root's own `infraweave lab reaper` assignments.

A run's worker stages and platform create role assignments and role
definitions there too, so the role cannot leave them out. Re-applying
`workers-identity/azure` and this root restores any of them.

## Why the Graph grant reaches the whole tenant

A run that dies before its teardown leaves the Entra applications the
runs' servers created for its Azure integrations, owned by the
operator application. The reaper does not own them, and
`Application.ReadWrite.All` is Microsoft Graph's narrowest application
permission that deletes an application its holder does not own. Graph
cannot condition it, so it reaches every application of the tenant, and
the reaper's filter is the limit: an application is deleted only when
its owners include the operator application's service principal, its
display name starts `infraweave-`, the prefix the product gives an
integration's application, and Graph names a creation time older than
the longest run. Every other application is kept and reported as kept
in `reap.json`.

## Inputs

`terraform.tfvars`, which stays out of the repository:

| Variable | From |
|---|---|
| `subscription_id` | `landing-zone/azure`'s `subscription_id` |
| `run_resource_group_names` | `workers-identity/azure`'s `resource_group_name` and `platform_resource_group_name` |
| `lab_dns_zone_id` | the resource ID of `dns/azure`'s zone: `az network dns zone show -g <dns_zone.resource_group_name> -n <dns_zone.name> --query id -o tsv` |
| `workers_resource_group_name`, `workers_location` | `workers-identity/azure`'s `resource_group_name` and `location` |
| `operator_application_client_id` | `workers-identity/azure`'s `operator_application.client_id` |

Apply it signed in to the subscription as an Owner, because it creates
role definitions and assignments, and to the tenant as a Privileged Role
Administrator, because assigning the Graph app role is the tenant's admin
consent to it:

```sh
infraweave-lab bootstrap reaper-identity/azure
```

It writes `REAPER_AZURE_CLIENT_ID`, `REAPER_AZURE_TENANT_ID`,
`REAPER_AZURE_SUBSCRIPTION_ID` and `REAPER_AZURE_IDENTIFIERS` as secrets
of `cloud-cleanup`.
