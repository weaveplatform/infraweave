# Platform scenario on Google Cloud

One infraweave platform in the dedicated lab project that
[`landing-zone/google`](../landing-zone/google) creates, behind public HTTPS
at the generated Cloud Run URL. The acceptance runner calls it at `server.public_url`, and
the worker clusters of every cloud attach to it there. The
[`test/cloudplatform/platform-google` diagram](../../../../docs/diagrams/test/cloudplatform/platform-google.drawio.svg)
draws it.

## What it creates

Every name carries `iw-platform-<suffix>` or `iw-<suffix>`, where the
suffix is the first eight hex digits of the owner's SHA-256, so batches in
the same project never collide.

| Component | Resources |
|---|---|
| Network | A VPC and subnet with Private Google Access; Cloud Run reaches it through Direct VPC egress, for private ranges only. Private services access (a reserved `/20` and the Service Networking peering) holds Cloud SQL's private IP. |
| Cloud Run | A service running `infraweave all` at its HTTPS `run.app` endpoint. The instance count is fixed at two with CPU allocated for both schedulers. |
| Artifact Registry | A remote Docker repository proxying `https://ghcr.io`, since Cloud Run cannot pull from GHCR. Cloud Run pulls the pinned digest through it. |
| Cloud SQL | PostgreSQL 18, Enterprise edition, zonal, private IP only, TLS required, IAM database authentication on. The database `infraweave` and the service account's IAM user, a member of `cloudsqlsuperuser`. |
| GCS | A bucket with uniform access and public access prevention, emptied on destroy. |
| Cloud KMS | A key ring with a symmetric key, `kek`, an `EC_SIGN_P256_SHA256` key, `signing`, for API tokens, and an `RSA_SIGN_PKCS1_3072_SHA256` key, `federation`, for OIDC federation tokens. |
| Secret Manager | The server's configuration file, mounted into the service. |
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
| `server.public_url` | the deterministic Cloud Run HTTPS origin |
| `database.url` | `postgres://<user>@<private IP>:5432/infraweave?sslmode=require` |
| `database.iam_auth` | `gcp`: each connection's password is the service account's OAuth token |
| `objectstore.driver`, `objectstore.gcs.bucket` | `gcs`, the bucket |
| `secrets.kek.provider`, `secrets.kek.gcpkms.key_name` | `gcpkms`, the `kek` key |
| `auth.signing.backend`, `auth.signing.kms_keys` | `kms`, `gcpkms` with the `signing` key's first version |
| `auth.federation.algorithm`, `auth.federation.kms_keys` | `RS256`, `gcpkms` with the `federation` key's first version |
| `auth.operator.keys` | `operator_keys` |

## Image

`image` is the server image on GHCR, pinned by digest:
`ghcr.io/<path>@sha256:<digest>`. The root maps it to
`<region>-docker.pkg.dev/<project>/iw-ghcr-<suffix>/<path>@sha256:<digest>`.
Its entrypoint must be `infraweave all`. `image` is the `image` field of
`server-image.json`, which `.github/workflows/server-image.yml` publishes
for `ghcr.io/weaveplatform/infraweave`: a release's asset
(`gh release download v<version> --pattern server-image.json`), or the
`server-image` artifact of a dispatch on `main`, which publishes main's
head. The lab coordinator supplies `image` for the run.

## Variables

| Variable | Default | |
|---|---|---|
| `project_id` | | `landing-zone/google`'s `project_id` |
| `region` | `us-central1` | every regional resource |
| `ownership` | | `{owner, batch, expires_at, labels}`, supplied by the lab run |
| `image` | | the digest-pinned GHCR image |
| `oidc_issuer` | | Public HTTPS origin of the runner's Dex tunnel. The runner configures Dex with the redirect URI `<public_url>/auth/oidc/callback` |
| `operator_keys` | `[]` | `auth.operator.keys`: `{id, secret_sha256}` |
| `service_accounts` | `null` | `{platform}`, the server's service account email from `workers-identity/google`'s `platform_service_accounts` when the CI identity applies the root. Null creates the account here |
| `network` | `null` | `{network, subnetwork}`, `workers-identity/google`'s `platform_network`: a network that outlives the root, behind a private services peering. Cloud Run keeps a deleted service's egress addresses reserved in its subnet for one to two hours, so a lab batch passes it for its cleanup to finish. Null makes a network here |
| `subnet_cidr` | `10.20.0.0/24` | the Direct VPC egress subnet, `/26` or larger, when `network` is null |
| `database_tier` | `db-custom-1-3840` | the Cloud SQL machine type |

Every resource that takes labels carries `ownership.labels` with each key
and value lowercased and other characters than letters, digits, `_` and
`-` turned into `_`, so `io.infraweave.lab.owner` is
`io_infraweave_lab_owner`, which the cleanup's asset search queries, plus
`io_infraweave_lab_expires_at`. The KMS keys carry every label but the
owner's: Cloud KMS keeps a destroyed key, labels included, for good, and
the owner search would never read the batch absent.

## Outputs

- `platform`: `schema`, `kind`, `provider`, the ownership, `project_id`,
  `region`, `public_url`, the `api`, `worker` and `state` endpoints under
  it, the Cloud Run `service`, the
  `service_account`, the mapped `image`, the `bucket`, the `kms` key ring,
  `kek`, and the `signing_key` and `federation_key` versions, the `database` instance, connection
  name, private IP, name and user, and the `network` and `subnetwork`.
  Worker clusters reach `public_url` and trust it through the system roots.
- `inventory`: `{kind, id, scope, owned, owner, lifecycle}` for every
  resource. Each `id` is a suffix of
  the resource's Cloud Asset Inventory name. The key ring is listed
  `owned = false`, `lifecycle = "external"`: Cloud KMS never deletes one.

## Apply

```sh
cd test/terraform/cloud/google
terraform init
terraform plan -out=lab.tfplan
terraform apply lab.tfplan
terraform output platform
```

The Cloud Run endpoint provides HTTPS once the service is ready. The run’s
Cloud Run instances, Cloud SQL, storage and keys incur charges until
teardown and any provider-scheduled deletion finish.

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
