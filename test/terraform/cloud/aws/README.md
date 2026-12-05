# Platform scenario on AWS

One infraweave platform in the dedicated lab account that
[`landing-zone/aws`](../landing-zone/aws) creates, behind public HTTPS at
`server.public_url`. The acceptance runner drives scenarios against it, and the
worker clusters of all three clouds (`platform/workers/<cloud>`) attach to it.
The [`test/cloudplatform/platform-aws` diagram](../../../../docs/diagrams/test/cloudplatform/platform-aws.drawio.svg)
draws it.

## What it creates

| Component | Resources |
|---|---|
| Network | a VPC with a public and a private /24 in each of two availability zones, an internet gateway, one NAT gateway with its Elastic IP, and an S3 gateway endpoint for the private subnets |
| Ingress | API Gateway HTTP API with its managed HTTPS hostname, VPC link and internal Application Load Balancer. The target group forwards to API port 8080 and checks /readyz on admin port 9090. |
| Server | an ECS Fargate cluster and a service of two tasks running `infraweave all`, each with a bootstrap container that writes the configuration file and creates the database role first; one CloudWatch log group |
| Database | RDS for PostgreSQL 18 in the private subnets, with IAM database authentication, `rds.force_ssl`, encrypted storage, no backups, and its master password in a Secrets Manager secret RDS manages |
| Objects | an S3 bucket that blocks public access, enforces bucket-owner ownership, refuses plain HTTP and empties on destroy |
| Keys | a symmetric KMS key, the KEK, an `ECC_NIST_P256` `SIGN_VERIFY` KMS key for API token signing, and an `RSA_3072` `SIGN_VERIFY` KMS key for OIDC federation token signing, each with an alias |
| Identity | a task execution role (log writes and the master secret) and a task role, the server's identity: the bucket's objects, `kms:Encrypt` and `kms:Decrypt` on the KEK under the `infraweave=data-key` encryption context, `kms:GetPublicKey` and `kms:Sign` on the signing and federation keys, and `rds-db:connect` as the server's database role. Both trust only ECS tasks of this account and region |

Every resource name starts with `iwlab-` and ten hex digits of the owner's
SHA-256, so two owners' platforms fit in one account. Every taggable
resource carries `ownership.labels` through the provider's default tags, the
tasks included through the service's tag propagation.

### Server configuration

The tasks run with `--config /etc/infraweave/config.yaml`. The file is the
only way in for `auth.signing.kms_keys` and `auth.federation.kms_keys`, lists of mappings that no
`INFRAWEAVE_*` variable carries, and Fargate mounts no file from outside a
task. Each task's bootstrap container (`bootstrap_image`, which needs `sh` and
`psql`) writes the file into task storage that the server container mounts
read-only. It also creates the `infraweave` database role with `rds_iam` and
makes the role the database owner, all inside one transaction under an
advisory lock, before the server container starts. The file sets:

| Key | Value | Read by |
|---|---|---|
| `server.public_url` | the API Gateway endpoint | `internal/app/config/config.go` |
| `server.listen`, `server.admin_listen` | `:8080`, `:9090` | `internal/platform/httpkit/serve/serve.go` |
| `server.timeouts.idle` | 90 seconds, longer than the private load balancer’s 60-second idle timeout | `internal/platform/httpkit/serve/serve.go` |
| `worker.poll_timeout_max` | 20 seconds, within API Gateway’s 30-second integration timeout | `internal/workers/assembly/assembly.go` |
| `log.level` | `log_level` | `internal/platform/observe` |
| `database.url`, `database.iam_auth` | `postgres://infraweave@<rds>:5432/infraweave?sslmode=require`, `aws` | `internal/platform/sql/sql.go`, `iam.go` |
| `objectstore.driver`, `objectstore.s3.bucket`, `objectstore.s3.region` | `s3`, the bucket, `region` | `internal/platform/objectstore/config.go` |
| `secrets.kek.provider`, `secrets.kek.awskms.key_id`, `.region` | `awskms`, the KEK's ARN, `region` | `internal/platform/crypt/kek/kek.go` |
| `auth.signing.backend`, `auth.signing.kms_keys` | `kms`, `[{provider: awskms, ref: <signing key ARN>}]` | `internal/access/assembly/settings.go` |
| `auth.federation.algorithm`, `auth.federation.kms_keys` | `RS256`, `[{provider: awskms, ref: <federation key ARN>}]` | `internal/access/assembly/settings.go` |
| `auth.operator.keys` | `operator_keys` | `internal/access/assembly/settings.go` |

The server container's environment adds `AWS_REGION`, which the IAM token
for RDS is signed for.

## Variables

| Variable | Required | Meaning |
|---|---|---|
| `ownership` | yes | `{owner, batch, expires_at, labels}`, supplied by the lab run; `labels` must carry `io.infraweave.lab.owner` with `owner`'s value |
| `image` | yes | the infraweave server image pinned by digest, `<repository>@sha256:<digest>`; its entrypoint must be `infraweave all` |
| `oidc_issuer` | yes | Public HTTPS origin of the runner's Dex tunnel. The runner configures Dex with the redirect URI `<public_url>/auth/oidc/callback` |
| `landing_zone_role_arn` | no | `landing-zone/aws`'s `role_arn`; null applies into the caller's own account |
| `operator_keys` | no | `[{id, secret_sha256}]` for `auth.operator.keys`, where `id` is a ULID and `secret_sha256` the hex SHA-256 of a secret only the runner holds |
| `role_scope` | no | `workers-identity/aws`'s `stage_scope` when its CI role applies the root: the two roles take its name prefix, path and permissions boundary. Null creates them unscoped |
| `region` | no | default `eu-north-1` |
| `bootstrap_image` | no | default the acceptance tests' `postgres:18.7` digest |
| `vpc_cidr` | no | default `10.64.0.0/16`; /20 or larger |
| `cpu_architecture`, `task_cpu`, `task_memory` | no | default `ARM64`, 1024, 2048 |
| `postgres_version`, `db_instance_class` | no | default `18`, `db.t4g.micro` |
| `log_level`, `log_retention_days` | no | default `info`, 7 |

`image` is the `image` field of `server-image.json`, which
`.github/workflows/server-image.yml` publishes: a release's asset
(`gh release download v<version> --pattern server-image.json`), or the
`server-image` artifact of a dispatch on `main`, which publishes main's
head. The image is `ghcr.io/weaveplatform/infraweave` for linux/amd64 and
linux/arm64, so either `cpu_architecture` runs it, with `infraweave all` as
its entrypoint. The image must be public because the execution role holds
no registry credential. The lab coordinator supplies `image` for the run.

## Outputs

`platform` is what the runner and the worker roots attach with:

| Field | Value |
|---|---|
| `schema`, `kind`, `provider` | `1`, `platform`, `aws` |
| `owner`, `batch`, `expires_at` | the `ownership` input |
| `cloud` | `{account_id, region}` |
| `public_url` | `server.public_url` |
| `ca_certificate` | `null`. The API Gateway and S3 certificates use public trust roots. |
| `endpoints` | `{api, operator, worker, state}`: `/api/v1`, `/operator/v1`, `/worker/v1` and `/state/v1` below `public_url` |
| `egress_ips` | the NAT gateway's address, which the tasks reach GHCR and the VCS providers from |
| `bucket` | `{name, region}` |
| `keys` | `{kek, signing, federation}` key ARNs |
| `log_group` | the tasks' log group |

`inventory` lists every resource the root creates as `{kind, id, scope, owned,
owner, lifecycle}`, with the ARN as `id` wherever the resource has one, so
the owner tag search can match it. Cleanup also checks the HTTP API and
VPC link directly.

## Apply

```sh
cd test/terraform/cloud/aws
terraform init
terraform plan -out=lab.tfplan      # terraform.tfvars: the variables above
terraform apply lab.tfplan
terraform output -json platform
```

An apply takes about 15 to 20 minutes, most of it creating RDS. It returns only
once both tasks pass the load balancer's health check, so the first start's
migrations come before it. The service's deployment circuit breaker stops a
start that keeps failing, and the apply then fails; the tasks' logs are in
`log_group`.

## Cost

While applied, the root uses API Gateway, an internal load balancer, NAT,
RDS, two Fargate tasks and KMS keys. The S3 gateway endpoint keeps object
traffic off NAT. Cleanup removes the ingress with the rest of the run.

## Destroy

```sh
terraform destroy
```

A destroy takes about 10 to 15 minutes. It removes the service before the
roles, the database and the network, empties and deletes the bucket, and
deletes RDS without a final snapshot. The KMS keys wait seven days in
`PendingDeletion`, KMS's shortest window, and keep their tags meanwhile. Cleanup records provider-scheduled deletion.
