# reaper-identity/azure

The Azure identity of the cloud resource reaper, `infraweave-lab-reaper`:
a user-assigned identity in its own group, `infraweave-reaper-ci-rg`, whose
federated credential `github-cloud-cleanup` admits only a job of this
repository on `main` that waits on no environment: its subject is exactly
`repo:…:ref:refs/heads/main`, so no `cloud-run/*` branch reaches this
identity. The subject names no workflow file, so any workflow on `main`
can sign in as it.

| Grant | Scope | What it allows |
|---|---|---|
| `Reader` | the subscription | the readback's search for the owner tag; it changes nothing |
| `infraweave lab reaper` | each group in `run_resource_group_names` | every read and delete, the subnet, NAT gateway and public address writes that detach a NAT gateway before its delete, and deployments; never a lock's delete |
| `infraweave lab record reaper` | the zone `lab_dns_zone_id` names | reading the zone and deleting its A, CNAME and TXT record sets; never the zone |
| `infraweave reaper applications`, a custom directory role holding only `microsoft.directory/applications/delete`, `microsoft.directory/applications/standard/read` and `microsoft.directory/applications/owners/read` | the tenant, `/` | listing every Entra application and its owners, and deleting the integrations' applications a run left; with Microsoft Graph's read-only `Application.Read.All` for the listing, so it cannot add a credential to an application or act as one; `infraweave-lab reap` deletes only one the operator application owns, whose display name starts `infraweave-` and that is older than the longest run |
| `infraweave lab launcher credential reaper`, with `launcher_identity_id` | the identity `launcher_identity_id` names | reading and deleting its federated identity credentials; never the identity |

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
own. The DNS zone's group gets nothing beyond the record role. The
launchers' identity's group, `infraweave-workers-ci-rg`, gets nothing
either: the launcher credential role is defined there and assigned on the
identity alone, where each worker deployment adds a federated credential
named for its run's owner, and `infraweave-lab reap` deletes one only when
that name is a dead run's. AKS and Container Apps create and delete the
node and infrastructure groups themselves when the cluster or environment
is deleted, so the identity needs no right there.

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

## Why the directory role reaches the whole tenant

A run that dies before its teardown leaves the Entra applications the
runs' servers created for its Azure integrations, owned by the
operator application. The reaper does not own them, so it needs a grant
that reads and deletes any application. Microsoft Graph's application
permission for that, `Application.ReadWrite.All`, also lets its holder add
a credential to any application and sign in as it, so the root holds
none. Graph refuses an app-only listing of applications without an
application permission, so the reaper holds the read-only
`Application.Read.All`, the narrowest one
([List applications](https://learn.microsoft.com/en-us/graph/api/application-list?view=graph-rest-1.0)),
and its custom directory role adds only the delete
([app registration permissions](https://learn.microsoft.com/en-us/entra/identity/role-based-access-control/custom-available-permissions)).

The role is assigned at the tenant scope, so it reaches every
application, and the reaper's filter is the limit: an application is
deleted only when its owners include the operator application's service
principal, its display name starts `infraweave-`, the prefix the product
gives an integration's application, and Graph names a creation time
older than the longest run. Every other application is kept and reported
as kept in `reap.json`. The sweep compares owners by object ID; the identifiers
carry the operator service principal's object ID, which this root reads
from `operator_application_client_id`.

A delete is Graph's soft delete. The role holds no permanent delete, so
a deleted application stays in the tenant's deleted items for 30 days,
where an administrator can restore it, and Entra removes it after that.

## Inputs

`terraform.tfvars`, which stays out of the repository:

| Variable | From |
|---|---|
| `subscription_id` | `landing-zone/azure`'s `subscription_id` |
| `run_resource_group_names` | `workers-identity/azure`'s `resource_group_name` and `platform_resource_group_name` |
| `lab_dns_zone_id` | the resource ID of `dns/azure`'s zone: `az network dns zone show -g <dns_zone.resource_group_name> -n <dns_zone.name> --query id -o tsv` |
| `workers_resource_group_name`, `workers_location` | `workers-identity/azure`'s `resource_group_name` and `location` |
| `operator_application_client_id` | `workers-identity/azure`'s `operator_application.client_id` |
| `launcher_identity_id`, optional | `workers-identity/azure`'s `launcher_identity.id`; left out, the root grants nothing on it |

Apply it signed in to the subscription as an Owner, because it creates
role definitions and assignments, and to the tenant as a Privileged Role
Administrator, because it creates and assigns a custom directory role.
Custom directory roles need the tenant to hold Microsoft Entra ID P1:

```sh
infraweave-lab bootstrap reaper-identity/azure
```

It writes `LAB_REAPER_AZURE_CLIENT_ID`, `LAB_REAPER_AZURE_TENANT_ID`,
`LAB_REAPER_AZURE_SUBSCRIPTION_ID` and `LAB_REAPER_AZURE_IDENTIFIERS` as
repository secrets.
