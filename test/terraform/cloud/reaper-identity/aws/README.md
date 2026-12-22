# reaper-identity/aws

The reaper's AWS identity: `infraweave-lab-reaper`, a role in the dedicated
AWS account that only a job of this repository on `main`, waiting on no
environment, can assume, through GitHub's OIDC token
(`token.actions.githubusercontent.com:sub` equals `subject`,
`repo:…:ref:refs/heads/main`, and `aud` equals `sts.amazonaws.com`), for
sessions of up to two hours. The subject names the repository and the ref,
not the workflow file, so any workflow on `main` can assume it; the reaper
runs unattended, so the role reads the account's inventory and deletes, and creates, attaches, tags or puts nothing. It trusts the
account's one GitHub OIDC provider, which `workers-identity/aws` owns: by
`github_oidc_provider_arn`, or looked up by its URL when that is null.

| Statement | Actions | Limited by | Why not by the owner tag |
|---|---|---|---|
| `ReadInventory` | `tag:GetResources`; `ec2`, `ecs`, `rds` and `elasticloadbalancing` describes; the EKS cluster, node group, Pod Identity association and access entry reads; KMS, log group, secret, certificate, IAM role, IAM OIDC provider, SSM parameter and bucket reads and tag lists; `sts:GetCallerIdentity` | nothing: reads change nothing | the reaper must see an untagged leftover to report it |
| `DeleteOwned` | the EKS, ECS, RDS, load balancer, VPC, EC2, KMS, log group, secret and certificate deletes; `ecs:UpdateService`, `rds:ModifyDBInstance` and `elasticloadbalancing:ModifyLoadBalancerAttributes`, only to scale a service to zero and clear deletion protection | `aws:ResourceTag/io.infraweave.lab.owner` present, and `aws:RequestedRegion` the one region | tag-conditioned |
| `DeleteOwnedRoles` | `iam:DeleteRole`, `iam:DetachRolePolicy`, `iam:DeleteRolePolicy`, `iam:RemoveRoleFromInstanceProfile` on the account's roles | `aws:ResourceTag/io.infraweave.lab.owner` present | tag-conditioned; IAM is global, so no region condition |
| `DeleteOwnedFederationProviders` | `iam:DeleteOpenIDConnectProvider` on the account's OIDC providers | `aws:ResourceTag/io.infraweave.lab.owner` present | tag-conditioned; a provider's ARN is its issuer's host, which no name pattern knows, and the account's GitHub and Entra providers carry no owner tag |
| `DeleteOwnedFederationParameters` | `ssm:DeleteParameter` | parameters under `/iw-lab-*/federation/` in the one region, and `aws:ResourceTag/io.infraweave.lab.owner` present | tag-conditioned |
| `DisassociateAddresses` | `ec2:DisassociateAddress` | `aws:RequestedRegion` | AWS authorizes it against `*`, by association ID: neither a tag nor an address or interface ARN can scope it. Releasing the address still needs the tag |
| `DeregisterTaskDefinitions` | `ecs:DeregisterTaskDefinition`, `ecs:DeleteTaskDefinitions` | `aws:RequestedRegion`; the reaper deregisters only a family its owner tag search returned | ECS authorizes them without a resource |
| `EmptyAndDeleteLabBuckets` | `s3:ListBucket`, `s3:ListBucketVersions`, `s3:DeleteObject`, `s3:DeleteObjectVersion`, `s3:DeleteBucket` | buckets named `iwlab-*`, the hosting root's names, and their objects; never the state bucket | S3 authorizes a bucket's deletes on its name, not its tags |
| `DeleteLabRecords` | `route53:ChangeResourceRecordSets` | the lab zone `lab_zone_id`, and every change's action `DELETE` | Route 53 records carry no tags |
| `ListLabRecords` | `route53:ListResourceRecordSets` | the lab zone | a read |
| `ReadRecordChanges` | `route53:GetChange` | `change/*`: a change ID is known only to its caller | a read; changes carry no tags |
| `AssumeRunState` | `sts:AssumeRole` | `run_state_role_arn` alone, the run-state role that reads and deletes run state under the state bucket's `runs/` | the role holds no grant on the state bucket itself |
| `DeleteRunPoliciesOnTheServerRole` | `iam:ListRolePolicies`, `iam:DeleteRolePolicy` | `server_role_arn` alone, `workers-identity/aws`'s server role; null grants nothing. The reaper deletes only a policy named `iw-lab-*` for a dead run's exact owner, and never the role | the role outlives every run and carries no run's tag; IAM has no condition on an inline policy's name, so the name rule is the reaper's |

The outputs are repository secrets, which
`infraweave-lab bootstrap reaper-identity/aws` writes:

| Output | Secret |
|---|---|
| `role_arn` | `LAB_REAPER_AWS_ROLE` |
| `region` | `LAB_REAPER_AWS_REGION` |
| `identifiers`, `{"account_id", "region"}` as JSON | `LAB_REAPER_AWS_IDENTIFIERS` |
| `run_state_role_arn`, the input passed through | `LAB_REAPER_AWS_RUN_STATE_ROLE` |

Its `terraform.tfvars` sets `landing_zone_role_arn`, `lab_zone_id`
(`dns/aws`'s `zone_id`), `run_state_role_arn` (`workers-identity/aws`'s
output of that name) and `server_role_arn` (`workers-identity/aws`'s
`server_role.arn`).
