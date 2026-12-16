# cloud-credential-federation

## What it proves

That real runs reach every cloud along each path infraweave offers,
whichever cloud hosts the deployment and whichever pool runs them. Each
hosting environment attaches an EKS, an AKS and a GKE pool and proves
every credential issuing path from runs on each worker pool cloud into
roles in each run deploys into cloud (`aws`, `azure`, `gcp`): all 27
combinations, none excluded.

- **`infraweave-issued-oidc-token`:** a run assumes a cloud role that
  trusts the deployment's issuer, with tokens the server signs with its
  cloud KMS key, and a phase that outlives its token federates again with
  the refreshed file;
- **`server-assumed-cloud-role`:** an integration whose role trusts the
  server's own cloud identity, the hosting environment's, including roles
  in the other two clouds;
- **`worker-assumed-cloud-role`:** an integration in worker mode, assumed
  by the identity of the pool the run executes on (EKS Pod Identity, AKS
  workload identity, GKE workload identity), into each of the three
  clouds.

Every refusal, such as a role whose condition names another space, is
refused by the cloud itself.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `aws` | none | `managed-cloud-platform` and the relying-party roots | not built |
| `azure` | none | `managed-cloud-platform` and the relying-party roots | not built |
| `gcp` | none | `managed-cloud-platform` and the relying-party roots | not built |

## Run trigger cadence

`weekly-if-changed`, with the other cloud capability profiles, each run
approved once by a maintainer, and skipped when nothing the capability
profile covers changed since its last pass. `pre-release` and
`manual-dispatch` always run.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never: pull requests run run credentials against `awsfake`, `entrafake` and `gcpfake` in the `run-credentials` parallel job partition |
| `main-publish`, `nightly-if-changed` | nothing |
| `weekly-if-changed`, `pre-release`, `manual-dispatch` | `aws/cloud-credential-federation`, `azure/cloud-credential-federation` and `gcp/cloud-credential-federation` |

## Provisioned test infrastructure and prerequisites

[`managed-cloud-platform`](provisioned-test-infrastructure.md#managed-cloud-platform)
applies the hosting environment's cloud deployment in its dedicated
account, then in each of the three clouds' dedicated accounts the worker
pool and the relying parties: roles and their trust of the deployment's
issuer, the hosting environment's server identity and all three pools'
identities, and one readable value per role, so each run proves which
role it holds. The `aws` relying-party root is built, below; the `azure` and
`gcp` roots are not, and no run applies any of them yet. The one-time roots
and their secrets come from [bootstrap](bootstrap.md). Everything
[`cross-cloud-workers`](cross-cloud-workers.md#provisioned-test-infrastructure-and-prerequisites)
needs applies. No cloud is optional.

### Relying parties on `aws`

[`test/terraform/cloud/credential-federation/aws`](../../test/terraform/cloud/credential-federation/aws/README.md)
creates an IAM OIDC provider for the deployment's issuer and one role per
relying party, `<owner>-fed-<key>`, whose only permission is
`ssm:GetParameter` on its own String parameter `/<owner>/federation/<key>`,
which holds 32 random bytes as hex. Each refusing role's trust is its
granting twin's with one value changed:

| Credential issuing path | Granted | Refused |
|---|---|---|
| `infraweave-issued-oidc-token` | `token`: the issuer's tokens for the run space's `fed-aws-token` runs, with the account's audience | `token-other-space`: the same for the space `other-<owner>`, which no run is in |
| `server-assumed-cloud-role` | `server`: the hosting environment's server role with the external IDs of `fed-aws-server` | `server-other-stack`: the same for the stack `fed-aws-elsewhere` |
| `worker-assumed-cloud-role` | `worker-aws`, `worker-azure`, `worker-gcp`: each attached pool's launcher role with the custom external ID `<owner>-worker` | `worker-untrusted`: the account with an external ID no integration is given, so no launcher |

Its `relying_parties` output is what the deployment manifest carries: per
role the path, `expect`, the role ARN, the region and the custom external ID,
the parameter's name and its value's SHA-256, never the value. Its
`inventory` output lists the provider, the roles and the parameters, and the
[reaper](provisioned-test-infrastructure.md#what-the-reaper-deletes-on-aws)
deletes all three kinds by the owner tag. The unit tests in
`internal/devtools/lab/relyingparty` evaluate the root and hold each trust to
the requests a run sends.

## Entry point

```sh
infraweave-lab run --hosting-environment aws --capability-profile cloud-credential-federation
infraweave-lab run --hosting-environment azure --capability-profile cloud-credential-federation
infraweave-lab run --hosting-environment gcp --capability-profile cloud-credential-federation
```

None of these is runnable yet, and no Make target or CI job calls them.

## System under test

The cloud deployment, reached at its public URL, and real OpenTofu runs
on each of the three pools, each with the run deploys into cloud's
provider from the registry. Onboarding alone signs in through the
runner's Dex, over the tunnel, and writes the tenants' key files;
gherkin feature scenarios authenticate with those key files and create
everything in the run space.

## Evidence

The run's journal: exact revisions and image digests, Cucumber counts
with every step passing, the cloud's audit records of each assumed
session (CloudTrail on `aws`; the `azure` and `gcp` tickets choose their
sources), and the post-destroy inventory. Account and tenant IDs are
redacted.

The coverage the run copies out of the server's containers and the
workers' Pods before destroying them merges into `main`'s coverage
baseline.

## Cleanup and readback

Copy out coverage, then destroy in reverse, per cloud: the relying
parties, then the pool; the hosting environment's cloud deployment last.
Readback by owner tag or label shows no role, provider, parameter or key
the run owned.

## Pass, skip and fail rules

- Pass: every credential issuing path succeeds from every pool into every
  cloud with the expected role per phase, every refusal is the cloud's,
  and cleanup readback is clean.
- Fail: a missing credential or quota, any failed step, or a failed
  cleanup.
- Skip: none; a missing prerequisite fails.

## Cost and approval

Billable: the hosting environment's cloud deployment, three clusters and
the relying parties in all three clouds, for the run's length. A
maintainer approves each run once in the GitHub environment
`managed-cloud-platform`.

## Owning tickets

- FEDERATION-01 ([#1281](https://github.com/weaveplatform/infraweave/issues/1281)),
  FEDERATION-02 ([#1282](https://github.com/weaveplatform/infraweave/issues/1282)),
  FEDERATION-03 ([#1283](https://github.com/weaveplatform/infraweave/issues/1283)):
  the `aws`, `azure` and `gcp` relying-party roots.
- FEDERATION-04a ([#1289](https://github.com/weaveplatform/infraweave/issues/1289)) to
  FEDERATION-04c ([#1291](https://github.com/weaveplatform/infraweave/issues/1291)):
  the capability profile, its dimensions and its relying parties, and the
  three credential issuing paths on fakes and on clouds.
- FEDERATION-05 ([#1292](https://github.com/weaveplatform/infraweave/issues/1292)) to
  FEDERATION-08 ([#1295](https://github.com/weaveplatform/infraweave/issues/1295)):
  the live runs on `aws`, `azure` and `gcp`, and the delivery proof.
- FEDERATION-12 ([#1286](https://github.com/weaveplatform/infraweave/issues/1286)):
  a stable server identity the other two clouds trust.
- FEDERATION-13 ([#1288](https://github.com/weaveplatform/infraweave/issues/1288)):
  a cloud identity for each worker pool's launchers.
