# Platform scenario on Google Cloud

One infraweave platform in the dedicated lab project that
[`landing-zone/gcp`](../landing-zone/gcp) creates, behind public HTTPS
on a lab domain. The acceptance runner calls it at `server.public_url`, and
the worker clusters of every cloud attach to it there. The
[`test/managed-cloud-platform/hosting-environment-gcp` diagram](../../../../docs/diagrams/test/managed-cloud-platform/hosting-environment-gcp.drawio.svg)
draws it.

## What it creates

Every name carries `iw-platform-<suffix>` or `iw-<suffix>`, where the
suffix is the first eight hex digits of the owner's SHA-256, so runs in
the same project never collide.

| Component | Resources |
|---|---|
| Network | A VPC and subnet with Private Google Access; Cloud Run reaches it through Direct VPC egress, for private ranges only. Private services access (a reserved `/20` and the Service Networking peering) holds Cloud SQL's private IP. |
| Load balancer | A global external Application Load Balancer (`EXTERNAL_MANAGED`): a global address, a forwarding rule on 443, a target HTTPS proxy with a Google-managed certificate for `domain_name`, a URL map that sends every host to the server, and a backend service on a serverless NEG to the Cloud Run service. With `dns_managed_zone`, the name's A record in that Cloud DNS zone. |
| Cloud Run | A service running `infraweave all`, reachable only through the load balancer, its run.app URL disabled. CPU is always allocated and the instance count is fixed at two, because the scheduler runs in the background of each instance. |
| Dex | With `identity_provider`, a second Cloud Run service of one instance, the identity provider the run signs its test user in through, at the run.app name and certificate Cloud Run gives it. Its issuer is `https://<service>-<project number>.<region>.run.app/dex`. |
| Artifact Registry | A remote Docker repository proxying `https://ghcr.io`, since Cloud Run cannot pull from GHCR. Cloud Run pulls the pinned digest through it. |
| Cloud SQL | PostgreSQL 18, Enterprise edition, zonal, private IP only, TLS required, IAM database authentication on. The database `infraweave` and the service account's IAM user, a member of `cloudsqlsuperuser`. |
| GCS | A bucket with uniform access and public access prevention, emptied on destroy. |
| Cloud KMS | A key ring with a symmetric key, `kek`, an `EC_SIGN_P256_SHA256` key, `signing`, for API tokens, and an `RSA_SIGN_PKCS1_3072_SHA256` key, `federation`, for OIDC federation tokens. |
| Secret Manager | The server's configuration file, mounted into the service, and Dex's, mounted into its own. |
| Identity | One runtime service account: `roles/cloudsql.instanceUser` conditioned to the instance; a custom role with `storage.objects.get`, `create` and `delete` on the bucket; Token Creator on itself, for keyless V4 signed URLs; Encrypter/Decrypter on `kek`; Signer and Public Key Viewer on `signing` and `federation`; Secret Accessor on the configuration. |

The root also enables the APIs it uses, and leaves them enabled on destroy.

### Server configuration

`auth.signing.kms_keys` and `auth.federation.kms_keys` are lists of
mappings, which no `INFRAWEAVE_*` variable can carry, so the whole configuration is one strict YAML file in
Secret Manager, mounted at `/etc/infraweave/infraweave.yaml` and passed as
`--config`. It holds no credential:

| Key | Value |
|---|---|
| `server.listen` | `:8080`, the port Cloud Run routes to |
| `server.admin_listen` | `:9090`; the startup, liveness and readiness probes call `/startupz`, `/livez` and `/readyz` there |
| `server.public_url` | `https://<domain_name>` |
| `database.url` | `postgres://<user>@<private IP>:5432/infraweave?sslmode=require` |
| `database.iam_auth` | `gcp`: each connection's password is the service account's OAuth token |
| `objectstore.driver`, `objectstore.gcs.bucket` | `gcs`, the bucket |
| `secrets.kek.provider`, `secrets.kek.gcpkms.key_name` | `gcpkms`, the `kek` key |
| `auth.signing.backend`, `auth.signing.kms_keys` | `kms`, `gcpkms` with the `signing` key's first version |
| `auth.federation.algorithm`, `auth.federation.kms_keys` | `RS256`, `gcpkms` with the `federation` key's first version |
| `auth.operator.keys` | `operator_keys` |
| `server.shutdown.ready_delay`, `server.shutdown.timeout` | with `coverage` only: `1s` and `4s`; otherwise unset, the defaults of 5 and 30 seconds |

### Coverage

With `coverage`, `image` is the instrumented server image (the `-cover`
build the release publishes alongside it) and each instance gains a
`coverage` volume in memory (`empty_dir`, `MEMORY`, `64Mi`) mounted at
`/coverage` in the server container, which writes its coverage there. A
`coverage` sidecar from the same image, declaring no port, runs
`infraweave-coverflush upload` as the service account, whose grant on
the bucket already covers the upload.

Cloud Run sends SIGTERM to every container of an instance and SIGKILL ten
seconds later, so `coverage` shortens the server's shutdown to fit:
`server.shutdown.ready_delay` `1s` and `server.shutdown.timeout` `4s`.
The sidecar waits up to six seconds for the server's counters and writes
the directory to the bucket under `coverage/<instance host name>/` in what
remains. Without `coverage` the server keeps its default shutdown. If
counters go missing, the fallback is a Cloud Storage volume
(`gcs { bucket, mount_options = ["only-dir=coverage"] }`, which the
second-generation execution environment supports) in place of the
in-memory volume and the sidecar, so the server writes straight to the
bucket.

Cloud Run has no restart, so the run's collection replaces the revision:
it sets the server container's `COVERAGE_GENERATION`, which starts at
`coverage_generation`, to the current time through the Cloud Run Admin
API, waits until the new revision serves all traffic, deletes the old
revision so none of its instances lingers, waits until the bucket holds
a counters file for each of the old revision's instances, and downloads
and deletes the objects. The service's `lifecycle` ignores the server
container's `env` and the `client` and `client_version` gcloud stamps,
so `terraform plan` stays clean after a collection and the teardown
destroys what is there without re-applying the stage. `env` is a set,
which `ignore_changes` cannot index, but only `coverage` gives the
container any entry, and a deployment keeps its `coverage` for its life.

## Image

`image` is the server image on GHCR, pinned by digest:
`ghcr.io/<path>@sha256:<digest>`. The root maps it to
`<region>-docker.pkg.dev/<project>/iw-ghcr-<suffix>/<path>@sha256:<digest>`.
Its entrypoint must be `infraweave all`. `image` is the `image` field of
`server-image.json`, which `.github/workflows/server-image.yml` publishes
for `ghcr.io/weaveplatform/infraweave`: a release's asset
(`gh release download v<version> --pattern server-image.json`), or the
`server-image` artifact of a dispatch on `main`, which publishes main's
head. In a cloud run the run sets `image` to the server image it
is given, and on a coverage run `coverage`, so the run's inputs file
leaves both out.

## Variables

| Variable | Default | |
|---|---|---|
| `project_id` | | `landing-zone/gcp`'s `project_id` |
| `region` | `us-central1` | every regional resource |
| `ownership` | | `{owner, hosting_environment, expires_at, labels}`, which the cloud run supplies to every stage |
| `image` | | the digest-pinned GHCR image |
| `domain_name` | | the lab domain, `server.public_url`'s host |
| `dns_managed_zone` | `null` | a Cloud DNS zone in the project holding `domain_name`, `dns/gcp`'s `dns_managed_zone`; null leaves both A records to you |
| `identity_provider` | `null` | `{image, config}`, sensitive: the Dex image pinned by digest, and its configuration as JSON without the issuer. The run passes it in `TF_VAR_identity_provider`, since it holds the client secret. Null runs no Dex |
| `operator_keys` | `[]` | `auth.operator.keys`: `{id, secret_sha256}` |
| `service_accounts` | `null` | `{platform}`, an email, `workers-identity/gcp`'s `platform_service_accounts`, when its CI service account applies the root; it holds one run's platform at a time. Null makes the account here |
| `cloud_identity` | `{}` | `{aws, azure, gcp}`, each optional, written as the server's `cloud` section with null fields left out; on gcp the run sets `cloud.gcp.identity` `default` with the integration project, where the platform service account holds Service Account Admin and Token Creator through the product's `gcp/integration-project` module, `cloud.aws.identity` `gcp` with `workers-identity/aws`'s `infraweave-gcp-server` role, and `cloud.azure.identity` `gcp` with the operator application's client ID. The platform service account, which `workers-identity/gcp` creates, is the server's stable identity |
| `network` | `null` | `{network, subnetwork}`, `workers-identity/gcp`'s `platform_network`: a network that outlives the root, behind a private services peering. Cloud Run keeps a deleted service's egress addresses reserved in its subnet for one to two hours, so a lab run passes it for its cleanup to finish. Null makes a network here |
| `subnet_cidr` | `10.20.0.0/24` | the Direct VPC egress subnet, `/26` or larger, when `network` is null |
| `database_tier` | `db-custom-1-3840` | the Cloud SQL machine type |
| `coverage` | `false` | a coverage run sets it, with the `-cover` server image as `image`. See [Coverage](#coverage) |
| `fips140` | `off` | `off` sets nothing and leaves the image's default mode, `on`; `on` or `only` sets `GODEBUG=fips140=<mode>` in the server container. A `--fips` run sets `only` |
| `coverage_generation` | `"0"` | the server container's first `COVERAGE_GENERATION` with `coverage` |

Every resource that takes labels carries `ownership.labels` with each key
and value lowercased and other characters than letters, digits, `_` and
`-` turned into `_`, so `io.infraweave.lab.owner` is
`io_infraweave_lab_owner`, which the cleanup's asset search queries, plus
`io_infraweave_lab_expires_at`. The KMS keys carry every label but the
owner's: Cloud KMS keeps a destroyed key, labels included, for good, and
the owner search would never read the run absent.

## Outputs

- `platform`: `schema`, `kind`, `provider`, the ownership, `project_id`,
  `region`, `public_url`, Dex's `issuer` with `identity_provider`, otherwise
  null, the `api`, `worker` and `state` endpoints under
  it, `domain_name`, `load_balancer_ip`, the Cloud Run `service`, the
  `service_account`, the mapped `image`, the `bucket`, the `kms` key ring,
  `kek`, and the `signing_key` and `federation_key` versions, the `database` instance, connection
  name, private IP, name and user, and the `network` and `subnetwork`.
  Worker clusters reach `public_url` and trust it through the system roots.
- `inventory`: `{kind, id, scope, owned, owner, lifecycle}` for every
  resource, as the cloud run reads inventories; each `id` is a suffix of
  the resource's Cloud Asset Inventory name. The key ring is listed
  `owned = false`, `lifecycle = "external"`: Cloud KMS never deletes one.

## Apply

```sh
cd test/terraform/cloud/gcp
terraform init -backend-config=backend.s3.tfbackend
terraform plan -out=lab.tfplan
terraform apply lab.tfplan
terraform output platform
```

The root keeps its state in the S3 backend. A cloud run writes
`backend.s3.tfbackend`, the bucket, key, region, lock and role, in the
stage's directory and passes it at `init`; an apply by hand passes a file
of the same settings.

The certificate provisions only once the A record of `domain_name` holds
`load_balancer_ip`; without `dns_managed_zone`, create it after the first
apply. Until the certificate is `ACTIVE`, HTTPS to the name fails.

### Time and cost

An apply takes about 15 to 25 minutes, most of it Cloud SQL and private
services access; the certificate then takes 15 to 60 minutes after DNS
resolves. A destroy takes about 10 minutes.

At list prices in `us-central1` the platform costs about $0.25 an hour,
about $6 a day: two always-allocated 1 vCPU, 1 GiB Cloud Run instances
about $0.14, the Cloud SQL instance about $0.05, the forwarding rule about
$0.03, and the rest (KMS key versions, Secret Manager, storage, Artifact
Registry and egress) cents. Destroy it when the run ends.

## Destroy

```sh
terraform destroy
```

Cloud SQL drops its database and IAM user with the instance, which Terraform
leaves to it. The Service Networking connection is removed with its
peering, since Cloud SQL releases it only some time after the instance
goes. The bucket is emptied first. The key ring and both keys stay in the
project, as Cloud KMS keeps them; their versions are destroyed a day later.
The custom role is deleted and its ID stays reserved for some weeks, which
the per-owner suffix makes harmless. The APIs stay enabled.
