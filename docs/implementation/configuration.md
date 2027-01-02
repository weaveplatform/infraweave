# Configuration

Every process mode of `infraweave` reads the same settings, from flags,
`INFRAWEAVE_*` environment variables and a YAML file named by `--config`.
A flag beats the environment, which beats the YAML file named by
`--config`. The file is strict: an unknown key fails startup.

The decisions behind each group of settings are linked from the
[decision index](../research/decisions/README.md); this page is the one
list of the settings themselves.

## Settings

| Setting | Flag | Environment | Default |
|---|---|---|---|
| `server.listen` | `--listen` | `INFRAWEAVE_SERVER_LISTEN` | `:8080` |
| `server.admin_listen` | `--admin-listen` | `INFRAWEAVE_SERVER_ADMIN_LISTEN` | `:9090` |
| `server.admin_pprof` | | `INFRAWEAVE_SERVER_ADMIN_PPROF` | `false`. `true` serves Go's profiling routes under `/debug/pprof/` on the admin listener. A profile can hold secrets from the process's memory, so enable it only while you need one |
| `server.shutdown.ready_delay` | | `INFRAWEAVE_SERVER_SHUTDOWN_READY_DELAY` | `5s` |
| `server.shutdown.timeout` | `--shutdown-timeout` | `INFRAWEAVE_SERVER_SHUTDOWN_TIMEOUT` | `30s` |
| `server.rate_limit.standard.rate` | | `INFRAWEAVE_SERVER_RATE_LIMIT_STANDARD_RATE` | `10` (per second) |
| `server.rate_limit.standard.burst` | | `INFRAWEAVE_SERVER_RATE_LIMIT_STANDARD_BURST` | `100` |
| `server.rate_limit.expensive.rate` | | `INFRAWEAVE_SERVER_RATE_LIMIT_EXPENSIVE_RATE` | `1` (per second) |
| `server.rate_limit.expensive.burst` | | `INFRAWEAVE_SERVER_RATE_LIMIT_EXPENSIVE_BURST` | `10` |
| `server.rate_limit.disabled_callers` | | `INFRAWEAVE_SERVER_RATE_LIMIT_DISABLED_CALLERS` (comma-separated) | none |
| `server.idempotency.ttl` | | `INFRAWEAVE_SERVER_IDEMPOTENCY_TTL` | `24h` |
| `server.idempotency.lock` | | `INFRAWEAVE_SERVER_IDEMPOTENCY_LOCK` | `5m` |
| `server.public_url` | | `INFRAWEAVE_SERVER_PUBLIC_URL` | required by `serve` and `all`: the http or https origin clients reach infraweave at, such as `https://infraweave.example.com` |
| `auth.api_issuer` | | `INFRAWEAVE_AUTH_API_ISSUER` | `server.public_url`: the `iss` of every API token |
| `auth.tokens.api.ttl` | | `INFRAWEAVE_AUTH_TOKENS_API_TTL` | `10h`: the lifetime of the token an API key or operator key exchanges for; must be positive |
| `auth.tokens.oauth_access.ttl` | | `INFRAWEAVE_AUTH_TOKENS_OAUTH_ACCESS_TTL` | `1h`: the most an MCP client's access token lasts, never past its grant; must be positive |
| `auth.tokens.oauth_refresh.ttl` | | `INFRAWEAVE_AUTH_TOKENS_OAUTH_REFRESH_TTL` | `720h`: how long an MCP client's grant lasts after its last refresh; must be positive |
| `auth.tokens.oauth_code.ttl` | | `INFRAWEAVE_AUTH_TOKENS_OAUTH_CODE_TTL` | `1m`: how long an authorization code waits to be redeemed; must be positive |
| `auth.tokens.terraform_cli.ttl` | | `INFRAWEAVE_AUTH_TOKENS_TERRAFORM_CLI_TTL` | `10h`: how long the token `terraform login` and `tofu login` store, and its session, live; counted in how long a retiring signing key stays published; must be positive |
| `auth.tokens.worker.ttl` | | `INFRAWEAVE_AUTH_TOKENS_WORKER_TTL` | `1h`: a worker session token's lifetime, which each poll renews before it ends; must be positive |
| `auth.tokens.run.ttl` | | `INFRAWEAVE_AUTH_TOKENS_RUN_TTL` | `24h`: the most a run token lasts; the worker protocol accepts it only while its run is with a worker; must be positive |
| `auth.tokens.run_api.ttl` | | `INFRAWEAVE_AUTH_TOKENS_RUN_API_TTL` | `3h`: an in-run API token's lifetime; it authenticates only while its run is initializing, planning, applying, destroying or performing; must be positive |
| `auth.tokens.federation.ttl` | | `INFRAWEAVE_AUTH_TOKENS_FEDERATION_TTL` | `1h`: an OIDC federation token's lifetime, which also keeps a retiring federation key published until its last token has expired plus 24 hours; must be positive |
| `auth.run_api_token.issuer` | | `INFRAWEAVE_AUTH_RUN_API_TOKEN_ISSUER` | `server.public_url`: the `iss` of in-run API tokens |
| `auth.session.idle_timeout` | | `INFRAWEAVE_AUTH_SESSION_IDLE_TIMEOUT` | `10h`: how long a browser session lasts without a request; must be positive |
| `auth.session.max_age` | | `INFRAWEAVE_AUTH_SESSION_MAX_AGE` | `10h`: a browser session's absolute lifetime, which its CLI tokens share; must be positive |
| `auth.signing.backend` | | `INFRAWEAVE_AUTH_SIGNING_BACKEND` | `local`: signing keys generated in process and sealed under the keyring; `kms` signs through the KMS keys of `auth.signing.kms_keys`, whose private halves never enter infraweave |
| `auth.signing.rotation` | | `INFRAWEAVE_AUTH_SIGNING_ROTATION` | `automatic`: the daily `authn.keys.rotate` task replaces each local signing key, `api-token` and `federation` alike, every 90 days, and moves to a KMS key added to `auth.signing.kms_keys` or `auth.federation.kms_keys`; `manual` never replaces one, and is refused with `kms` |
| `auth.federation.issuer` | | `INFRAWEAVE_AUTH_FEDERATION_ISSUER` | `server.public_url`: the `iss` of OIDC federation tokens and the `issuer` of their discovery document; an absolute `http` or `https` URL without a query or fragment, `https` for a cloud relying party. A path, of segments of letters, digits and `-._~`, serves the discovery routes under it too |
| `auth.federation.jwks_uri` | | `INFRAWEAVE_AUTH_FEDERATION_JWKS_URI` | `<issuer>/.well-known/jwks`: the discovery document's `jwks_uri`, answered verbatim; an absolute `http` or `https` URL without a query or fragment, for a JWKS the operator serves elsewhere |
| `auth.federation.audience` | | `INFRAWEAVE_AUTH_FEDERATION_AUDIENCE` | the issuer's host: the prefix of a federation token's `aud`, which the account's slug follows |
| `auth.federation.algorithm` | | `INFRAWEAVE_AUTH_FEDERATION_ALGORITHM` | `RS256`: what the federation signing keys sign, `RS256` or `PS256` on RSA 3072, or `ES256` on P-256. The first federation token signed, or the first read of the published keys, creates the first federation key; the daily rotation never does. Each successor is published 48 hours before it signs. A change applies to the next key under `local`; under `kms` every reference opens for the new algorithm at start, and a key created for another refuses to sign |
| `auth.oidc_api_keys.allowed_issuers` | | `INFRAWEAVE_AUTH_OIDC_API_KEYS_ALLOWED_ISSUERS` (comma-separated) | none: an OIDC API key may name any `https` issuer; when set, only these, at creation and at every exchange |
| `auth.oidc_api_keys.ca_file` | | `INFRAWEAVE_AUTH_OIDC_API_KEYS_CA_FILE` | none: a PEM file of certificate authorities trusted beside the system's when fetching an OIDC issuer's documents, for an issuer under a private CA; read at start |
| `auth.operator.keys` | | file only | none: a list of `{id, secret_sha256}`, each an operator key's ULID, named once, and the lower-case hex SHA-256 of its secret. Each exchanges at `POST /api/v1/auth/token` for an operator token, which only the operator API under `/operator/v1` accepts |
| `auth.signing.kms_keys` | | file only | none; required by `kms`: a list of `{provider, ref}`, oldest first, whose newest key signs once it has been published for 48 hours. `awskms`: a key ID or key ARN of an `ECC_NIST_P256` `SIGN_VERIFY` key, not an alias. `gcpkms`: an `EC_SIGN_P256_SHA256` CryptoKeyVersion's resource name. `azurekv`: an EC P-256 key's ID with its version, `https://<vault>/keys/<name>/<version>`. `vault`: `<mount>/<key name>/<version>` of an `ecdsa-p256` Transit key, on the Vault `secrets.kek.vault.address` and `.auth` reach. Credentials are each KEK provider's. Every key is read at start, and one that cannot sign ES256 stops it, naming the key |
| `auth.federation.kms_keys` | | file only | none; required by `kms`, which otherwise stops the start, naming the setting: the federation signing keys, a list of `{provider, ref}` in `auth.signing.kms_keys`' forms, oldest first, none of them in that list, whose newest key signs once it has been published for 48 hours. Each must sign `auth.federation.algorithm`: under `RS256` and `PS256` an RSA key of at least 3072 bits (`awskms`: `RSA_3072` or `RSA_4096` `SIGN_VERIFY`; `gcpkms`: `RSA_SIGN_PKCS1_3072_SHA256` or its 4096 form for `RS256`, `RSA_SIGN_PSS_3072_SHA256` or its 4096 form for `PS256`; `azurekv`: an RSA key; `vault`: `rsa-3072` or `rsa-4096`), under `ES256` a P-256 key as above. Every key is read at start, and one that cannot sign the algorithm stops it, naming the key |
| `database.url` | | `INFRAWEAVE_DATABASE_URL` | required |
| `database.max_conns` | | `INFRAWEAVE_DATABASE_MAX_CONNS` | `20`: the connection pool of each replica, which opens one more connection to listen on; see [Sizing the database](#sizing-the-database) |
| `features.disabled` | | `INFRAWEAVE_FEATURES_DISABLED` (comma-separated) | none: the capabilities and options of [the catalogue](tiers.md) switched off for every organization of the installation, read at start; an operation of one answers `403 feature-disabled`, and an unknown name, a limit, `billing` or `operator` fails startup |
| `secrets.kek.provider` | | `INFRAWEAVE_SECRETS_KEK_PROVIDER` | required by `serve`, `scheduler` and `all`: `local`, `awskms`, `gcpkms`, `azurekv` or `vault` |
| `secrets.kek.local.key_file` | | `INFRAWEAVE_SECRETS_KEK_LOCAL_KEY_FILE` | a file holding the KEK, base64 of 32 bytes; or the KEK itself in `INFRAWEAVE_SECRETS_KEK` |
| `secrets.kek.awskms.key_id`, `.region` | | `INFRAWEAVE_SECRETS_KEK_AWSKMS_KEY_ID` and so on | a KMS key ID, ARN or alias; the SDK's region; credentials from the AWS SDK's default chain |
| `secrets.kek.gcpkms.key_name` | | `INFRAWEAVE_SECRETS_KEK_GCPKMS_KEY_NAME` | a CryptoKey resource name; Application Default Credentials |
| `secrets.kek.azurekv.vault_url`, `.key_name`, `.key_version` | | `INFRAWEAVE_SECRETS_KEK_AZUREKV_VAULT_URL` and so on | an RSA key; the key's current version; `azidentity`'s default chain |
| `secrets.kek.vault.address`, `.mount`, `.key_name` | | `INFRAWEAVE_SECRETS_KEK_VAULT_ADDRESS` and so on | mount `transit`; a Transit key of an AEAD type, such as the default `aes256-gcm96`; the `vault` signing keys use the address and auth whatever the KEK provider |
| `secrets.rotation_interval` | | `INFRAWEAVE_SECRETS_ROTATION_INTERVAL` | `8760h` (365 days): the age at which the daily `secrets.rotate` task rotates the data key; `0` never rotates |
| `secrets.kek.vault.auth.method`, `.mount`, `.token_file`, `.role`, `.jwt_file`, `.role_id`, `.secret_id_file` | | `INFRAWEAVE_SECRETS_KEK_VAULT_AUTH_METHOD` and so on | `token`, from `token_file` or `VAULT_TOKEN`; `kubernetes` with `role` and `jwt_file` (`/var/run/secrets/kubernetes.io/serviceaccount/token`); `approle` with `role_id` and `secret_id_file`; the auth mount defaults to the method's name |
| `objectstore.driver` | | `INFRAWEAVE_OBJECTSTORE_DRIVER` | required by `serve`, `scheduler` and `all`: `s3`, `gcs`, `azureblob` or `fs` |
| `objectstore.s3.bucket`, `.endpoint`, `.region`, `.path_style` | | `INFRAWEAVE_OBJECTSTORE_S3_BUCKET` and so on | region `us-east-1`; credentials from the AWS SDK's default chain |
| `objectstore.s3.encryption`, `.kms_key_id` | | `INFRAWEAVE_OBJECTSTORE_S3_ENCRYPTION`, `INFRAWEAVE_OBJECTSTORE_S3_KMS_KEY_ID` | `none` (`s3`, or `kms` with a key) |
| `objectstore.gcs.bucket` | | `INFRAWEAVE_OBJECTSTORE_GCS_BUCKET` | Application Default Credentials |
| `objectstore.azureblob.account_url`, `.container` | | `INFRAWEAVE_OBJECTSTORE_AZUREBLOB_ACCOUNT_URL`, `INFRAWEAVE_OBJECTSTORE_AZUREBLOB_CONTAINER` | `azidentity`'s default chain |
| `objectstore.fs.root`, `.url` | | `INFRAWEAVE_OBJECTSTORE_FS_ROOT`, `INFRAWEAVE_OBJECTSTORE_FS_URL` | a directory every replica shares, and the API listener's public URL for signed URLs |
| `objectstore.buckets.<store>` | | `INFRAWEAVE_OBJECTSTORE_BUCKETS_RUN_LOGS` and so on | the driver's bucket; not with `fs` |
| `objectstore.retention.<store>` | | `INFRAWEAVE_OBJECTSTORE_RETENTION_RUN_LOGS` and so on | `run-logs` and `run-observability` `1440h`, `run-artifacts` `720h`, `workspaces` and `policy-inputs` `168h`, `inbox` `48h`, `uploads` `24h`; `0` keeps objects; `states` and `modules` take none and fail startup when set, since their objects live as long as their rows |
| `objectstore.part_size` | | `INFRAWEAVE_OBJECTSTORE_PART_SIZE` | `16777216` (16 MiB; at least 5 MiB) |
| `objectstore.signed_url_ttl` | | `INFRAWEAVE_OBJECTSTORE_SIGNED_URL_TTL` | `15m` |
| `registry.modules.max_archive_size` | | `INFRAWEAVE_REGISTRY_MODULES_MAX_ARCHIVE_SIZE` | `67108864` (64 MiB), above 0; bounds a module version's fetched tree and its archive, and a version past it is `FAILED`; bounds a `versionPush` tarball, and a push past it is refused |
| `registry.modules.ca_file` | | `INFRAWEAVE_REGISTRY_MODULES_CA_FILE` | none: a PEM file of certificate authorities trusted beside the system's when fetching a `versionPush` tarball, for a host under a private CA; read at start |
| `registry.download.mode` | | `INFRAWEAVE_REGISTRY_DOWNLOAD_MODE` | `presigned`, or `proxy`; `presigned` answers a module download with the object store's signed URL, and `proxy` with a signed URL of this server, `server.public_url` and `/registry/files/`, which streams the archive, for networks where Terraform clients cannot reach the store; any other value fails startup |
| `registry.providers.max_archive_size` | | `INFRAWEAVE_REGISTRY_PROVIDERS_MAX_ARCHIVE_SIZE` | `536870912` (512 MiB), above 0; bounds the zip archive a provider version declares for a platform |
| `registry.providers.max_sums_size` | | `INFRAWEAVE_REGISTRY_PROVIDERS_MAX_SUMS_SIZE` | `1048576` (1 MiB), above 0; bounds the `SHA256SUMS` file a provider version declares, whose signature is bounded at 64 KiB |
| `registry.providers.max_docs_size` | | `INFRAWEAVE_REGISTRY_PROVIDERS_MAX_DOCS_SIZE` | `10485760` (10 MiB), above 0; bounds a provider version's documentation archive once decoded from base64, and with it the upload's request body in place of `server.max_body_bytes`; an archive holds at most 1,000 files of at most 1 MiB each, whatever the setting |
| `registry.download.url_ttl` | | `INFRAWEAVE_REGISTRY_DOWNLOAD_URL_TTL` | `10m`, above 0; how long the signed URL of a module version's archive that the registry protocol's download answers lives, and that of a provider version's artifact the API answers |
| `registry.download.provider_url_ttl` | | `INFRAWEAVE_REGISTRY_DOWNLOAD_PROVIDER_URL_TTL` | `1m`, above 0; how long the signed URLs of a provider's archive, checksums and signature that the registry protocol's download answers live |
| `vcs.ca_file` | | `INFRAWEAVE_VCS_CA_FILE` | none: a PEM file of certificate authorities trusted beside the system's when reaching a repository's host, for a host under a private CA; read at start |
| `vcs.deliveries.retention` | | `INFRAWEAVE_VCS_DELIVERIES_RETENTION` | `168h`, positive; delivery rows are pruned hourly, separately from the inbox bodies' `48h` object retention |
| `vcs.webhook_secret_overlap` | | `INFRAWEAVE_VCS_WEBHOOK_SECRET_OVERLAP` | `24h`, positive; regenerating a webhook secret keeps the preceding secret valid for this window; another regenerate replaces that preceding secret |
| `vcs.event_runs_ceiling` | | `INFRAWEAVE_VCS_EVENT_RUNS_CEILING` | `500`, at least 1; bounds the runs created by one delivery, including when its account has no configured cap; account limits can be null or 1 through this ceiling |
| `policy.timeouts.push_event` | | `INFRAWEAVE_POLICY_TIMEOUTS_PUSH_EVENT` | `10m`, positive; verified deliveries keep a received-time deadline across queue attempts |
| `events.deliveries.retention` | | `INFRAWEAVE_EVENTS_DELIVERIES_RETENTION` | `168h`, above `events.retention`; how long the record of each event's deliveries, with the requests sent to webhooks and their answers, is kept |
| `events.notifications.retention` | | `INFRAWEAVE_EVENTS_NOTIFICATIONS_RETENTION` | `336h`, more than `0`: how long an entry of the notification inbox stays after its last occurrence |
| `audit.retention` | | `INFRAWEAVE_AUDIT_RETENTION` | `720h`, whole days, at least `24h`: how long an entry of an account's or an organization's audit trail is kept. A daily job deletes older ones |
| `audit.webhook.max_attempts` | | `INFRAWEAVE_AUDIT_WEBHOOK_MAX_ATTEMPTS` | `20`, above 0: how often an entry is sent to the audit webhook before the failure is reported in the inbox and the next entry is sent. The waits double from 10 seconds to an hour |
| `audit.destination.max_attempts` | | `INFRAWEAVE_AUDIT_DESTINATION_MAX_ATTEMPTS` | `20`, above 0: how often a batch is sent to an OpenTelemetry destination before the destination is paused. The waits are the audit webhook's |
| `events.streams.buffer` | | `INFRAWEAVE_EVENTS_STREAMS_BUFFER` | `1048576` (1 MiB), above 0: the bytes a server-sent event stream holds for a client that reads slowly. A client that makes no room for 10 seconds is sent `end` with the reason `slow-consumer` |
| `events.streams.max_per_identity` | | `INFRAWEAVE_EVENTS_STREAMS_MAX_PER_IDENTITY` | `20`, above 0: the streams one user or key may have open on one server; the next answers 429 |
| `events.streams.max_per_replica` | | `INFRAWEAVE_EVENTS_STREAMS_MAX_PER_REPLICA` | `10000`, above 0: the streams one server has open; the next answers 429 |
| `events.webhooks.blocked_cidrs` | | `INFRAWEAVE_EVENTS_WEBHOOKS_BLOCKED_CIDRS` | none: address ranges no webhook is sent to. Loopback, link-local and unspecified addresses, `fd00:ec2::254` and `168.63.129.16` are always blocked. The address connected to is what counts, so webhooks ignore `HTTP_PROXY` |
| `events.webhooks.fips` | | `INFRAWEAVE_EVENTS_WEBHOOKS_FIPS` | `false`; `true` leaves the SHA-1 signature `X-Signature` out of webhook requests, as `GODEBUG=fips140=only` does |
| `events.webhooks.max_body` | | `INFRAWEAVE_EVENTS_WEBHOOKS_MAX_BODY` | `5242880` (5 MiB), above 0: a webhook request with a larger body fails without being sent |
| `events.webhooks.timeout` | | `INFRAWEAVE_EVENTS_WEBHOOKS_TIMEOUT` | `10s`, above 0 and at most `20s`: how long a webhook may take to answer |
| `events.worker_usage.limit` | | `INFRAWEAVE_EVENTS_WORKER_USAGE_LIMIT` | `0`, no limit: how many private workers one account may keep busy; reaching 60% of it raises a `worker_usage` event, and nothing stops at the limit |
| `events.worker_usage.percentile` | | `INFRAWEAVE_EVENTS_WORKER_USAGE_PERCENTILE` | `95`, from 1 to 100: the percentile of the month's sampled minutes that is compared with the limit |
| `slack.client_id`, `slack.client_secret`, `slack.signing_secret` | | `INFRAWEAVE_SLACK_CLIENT_ID`, `INFRAWEAVE_SLACK_CLIENT_SECRET`, `INFRAWEAVE_SLACK_SIGNING_SECRET` | none: the installation's Slack app, which accounts without an app of their own connect with; set together. Its requests come to `/webhooks/slack/default` and its redirect is `/slack_oauth`, both under `server.public_url`, and a workspace connected with it belongs to one account |
| `slack.govslack.client_id`, `slack.govslack.client_secret`, `slack.govslack.signing_secret` | | `INFRAWEAVE_SLACK_GOVSLACK_CLIENT_ID`, `INFRAWEAVE_SLACK_GOVSLACK_CLIENT_SECRET`, `INFRAWEAVE_SLACK_GOVSLACK_SIGNING_SECRET` | none: the same for GovSlack workspaces, with the address `/webhooks/slack/default-gov` |
| `slack.url`, `slack.answers_url` | | `INFRAWEAVE_SLACK_URL`, `INFRAWEAVE_SLACK_ANSWERS_URL` | `https://slack.com`, `https://hooks.slack.com`: the origins of Slack's web API and of the answers to commands and buttons, for a proxy in front of Slack; nothing Slack sends names another host |
| `slack.govslack.url`, `slack.govslack.answers_url` | | `INFRAWEAVE_SLACK_GOVSLACK_URL`, `INFRAWEAVE_SLACK_GOVSLACK_ANSWERS_URL` | `https://slack-gov.com`, `https://hooks.slack-gov.com` |
| `teams.tenant_id`, `teams.app_id`, `teams.client_secret` | | `INFRAWEAVE_TEAMS_TENANT_ID`, `INFRAWEAVE_TEAMS_APP_ID`, `INFRAWEAVE_TEAMS_CLIENT_SECRET` | none: the installation's Microsoft Teams bot, a single-tenant app in Entra, which accounts without a bot of their own connect with; set together. Its messaging endpoint is `/webhooks/teams/default` under `server.public_url`, and a team connected with it belongs to one account |
| `teams.cloud` | | `INFRAWEAVE_TEAMS_CLOUD` | `COMMERCIAL`; `GCC` for a bot in a GCC tenant. Both use the same addresses |
| `teams.login_url`, `teams.metadata_url` | | `INFRAWEAVE_TEAMS_LOGIN_URL`, `INFRAWEAVE_TEAMS_METADATA_URL` | `https://login.microsoftonline.com`, `https://login.botframework.com/v1/.well-known/openidconfiguration`: the origin that gives the bot its tokens, and the address that names the keys of what Teams sends, for a proxy in front of Microsoft. The keys must be on the same host as the second |
| `worker.public_pool.enabled` | | `INFRAWEAVE_WORKER_PUBLIC_POOL_ENABLED` | `false`: whether the installation runs the public worker pool |
| `worker.public_pool.allowed_registries` | | `INFRAWEAVE_WORKER_PUBLIC_POOL_ALLOWED_REGISTRIES` (comma-separated) | the registries [the public pool](public-worker-pool.md#enablement-and-configuration) lists; empty admits no image |
| `worker.public_pool.outgoing_ip_addresses` | | `INFRAWEAVE_WORKER_PUBLIC_POOL_OUTGOING_IP_ADDRESSES` (comma-separated) | none: the canonical IPv4 and IPv6 addresses public workers' traffic leaves from, which `GET /outgoing-ip-addresses` answers while the public pool is enabled |
| `worker.public_pool.outgoing_ipv6_cidrs` | | `INFRAWEAVE_WORKER_PUBLIC_POOL_OUTGOING_IPV6_CIDRS` (comma-separated) | none: the canonical IPv6 CIDRs public workers' traffic leaves from, which `GET /outgoing-ipv6-cidrs` answers while the public pool is enabled |
| `worker.public_pool.preparing_timeout` | | `INFRAWEAVE_WORKER_PUBLIC_POOL_PREPARING_TIMEOUT` | `15m`, positive whole seconds: how long a public run may prepare |
| `log.format` | | `INFRAWEAVE_LOG_FORMAT` | `json` (or `text`) |
| `log.level` | `--log-level` | `INFRAWEAVE_LOG_LEVEL` | `info` (`debug`, `warn`, `error`) |
| `telemetry.metrics.exporter` | | `INFRAWEAVE_TELEMETRY_METRICS_EXPORTER` | `prometheus`: `GET /metrics` on the admin listener. `otlp` also pushes the same metrics to the OTLP endpoint |
| `telemetry.account_metrics.enabled` | | `INFRAWEAVE_TELEMETRY_ACCOUNT_METRICS_ENABLED` | `true`: `GET /metrics/accounts` on the admin listener of a process that serves the API |
| `telemetry.account_metrics.collectors` | | `INFRAWEAVE_TELEMETRY_ACCOUNT_METRICS_COLLECTORS` | `publicworkerpool`, `workerpools`, `usage`. `aggregates` is not supported, so naming it fails the scrape unless partial scrapes are on |
| `telemetry.account_metrics.scrape_timeout` | | `INFRAWEAVE_TELEMETRY_ACCOUNT_METRICS_SCRAPE_TIMEOUT` | `5s`: one deadline for the whole scrape |
| `telemetry.account_metrics.partial_scrapes` | | `INFRAWEAVE_TELEMETRY_ACCOUNT_METRICS_PARTIAL_SCRAPES` | `false`: a failed collector answers 500 and names itself. `true` serves the others |
| `telemetry.traces.exporter` | | `INFRAWEAVE_TELEMETRY_TRACES_EXPORTER` | `none`; `otlp` sends sampled traces to the OTLP endpoint. With either, log lines of a request or a job name its `trace_id` |
| `telemetry.traces.sample_ratio` | | `INFRAWEAVE_TELEMETRY_TRACES_SAMPLE_RATIO` | `0.1`: the share of traces that are sampled, from `0` to `1` |
| `telemetry.traces.trust_incoming` | | `INFRAWEAVE_TELEMETRY_TRACES_TRUST_INCOMING` | `false`: a client's `traceparent` is linked to. `true` continues the client's trace, which then decides whether the request is sampled |
| `telemetry.logs.exporter` | | `INFRAWEAVE_TELEMETRY_LOGS_EXPORTER` | `none`; `otlp` sends each log line to the OTLP endpoint as well as to stdout |
| `telemetry.environment` | | `INFRAWEAVE_TELEMETRY_ENVIRONMENT` | none: the `deployment.environment.name` of every signal, such as `production` |
| `telemetry.otlp.endpoint` | | `INFRAWEAVE_TELEMETRY_OTLP_ENDPOINT` | none: the standard `OTEL_EXPORTER_OTLP_*` variables then name the collector. An `http` or `https` URL, such as `http://collector:4317` |
| `telemetry.otlp.protocol` | | `INFRAWEAVE_TELEMETRY_OTLP_PROTOCOL` | `grpc`, or what `OTEL_EXPORTER_OTLP_PROTOCOL` names; `http/protobuf` sends to `/v1/metrics`, `/v1/traces` and `/v1/logs` under the endpoint |

## Sizing the database

Set PostgreSQL's `max_connections` to at least the sum over all replicas of
`database.max_conns` plus one listening connection, with 20% headroom: two
servers with the default pool of 20 need 42 connections, so at least 51.

Give the database at least 4 GB of memory for two servers with the default
pool of 20 connections each. Each connection is a PostgreSQL process that
keeps the plans of the statements it prepared, so memory runs out before
`max_connections` does. 4 GB is a cautious figure and not a measured limit:
in infraweave's own lab a database with 1 GB swaps under two such servers. Give a larger pool or more
replicas more memory, and watch the database for swapping.

## Bootstrapping an installation

The operator API under `/operator/v1` creates organizations
([decision 0021](../research/decisions/0021-capability-scope-and-supersession.md#billing)),
and its callers are the operator keys listed in `auth.operator.keys`, so
the operator can act before any organization exists.

To bootstrap an installation:

1. Make an operator key: a ULID and a secret, such as `iwk_` and 43
   base64url characters. Put the ID and the lower-case hex SHA-256 of the
   secret in `auth.operator.keys`, and keep the secret in your secret
   store.
2. Hash the break-glass password with `infraweave auth hash-password`,
   which reads the password's first line from stdin and prints its hash:
   `infraweave auth hash-password < password.txt`.
3. Exchange the operator key at `POST /api/v1/auth/token`, then `POST
   /operator/v1/organizations` with the hash as `breakGlass.passwordHash`.

## Emptying and deleting an organization

The operator token also reaches an organization's stacks and cloud
integrations, across every account, without a break-glass session; an
organization's own tokens and a break-glass session reach none of these
routes.

- `GET /operator/v1/organizations/{organization}/contents` lists the
  organization's accounts, oldest first and a page at a time, each with
  its stacks and its AWS, Azure and Google Cloud integrations as
  `{kind, id, name}`.
- `DELETE /operator/v1/organizations/{organization}/stacks/{stack}`
  deletes a stack as `DELETE /api/v1/stacks/{stack}` does without
  `destroyResources`: with its attachments and its Google Cloud
  integration and service account, leaving the resources it manages. A
  stack protected from deletion, or one other stacks depend on, answers
  `409` and stays.
- `DELETE /operator/v1/organizations/{organization}/integrations/{kind}/{integration}`,
  with `kind` `aws`, `azure` or `gcp`, deletes an integration as the
  account API's delete of that kind does: an Azure integration with its
  Entra application, a Google Cloud integration, named by its stack's
  ID, with its service account. A cloud that fails to delete the
  principal keeps the integration, so the call can be retried.

Each deletion answers `204`, and `404` once the item is gone. With the
organization empty, `DELETE /operator/v1/organizations/{organization}`
deletes it.

## Removing an installation

`infraweave uninstall` removes everything an installation created, through
its own API, while `serve` and `scheduler` still run. It takes `--config`
as the other operator commands do, reads `server.public_url` and the
`cloud` settings from it, and signs in to the operator API with the
operator key `--operator-key` names, whose secret is the first line of
standard input.

1. Run `infraweave uninstall --config infraweave.yaml --operator-key <id>
   < operator-secret.txt`. It prints one line per thing it would delete,
   `<organization> <kind> <ID> <name>`, each organization's stacks, its
   Azure, Google Cloud and AWS integrations and the organization itself,
   and deletes nothing.
2. Run it again with `--delete`. Organization by organization it deletes
   the stacks, each with its Google Cloud integration and service account,
   then the Azure integrations, each with its Entra application, then the
   AWS ones, reading each deletion back as a `404`, and then the
   organization, read back as a `404`. Once every organization is gone it
   deletes the Entra applications the operator application still owns and
   the `iw-` service accounts still in `cloud.gcp.project`, which only a
   call that failed half-way leaves. Under `cloud.azure.identity:
   platform` only a process inside the cluster holds the platform
   identity Microsoft Graph trusts, so the command skips the Entra sweep,
   prints a `skipped` line saying it must run inside the cluster under the
   platform identity, and still exits `0` once the organizations are gone;
   the `iw-` service account sweep runs as before. A deletion the API refuses, such as a
   Microsoft Graph outage, keeps that item and its organization, is named
   as `kept`, and makes the command exit non-zero; run `--delete` again
   once the cause is gone.
3. Stop `serve` and `scheduler`.
4. Destroy the modules, which remove the operator application, the
   integration project and the process identities.

The installation creates no AWS principal. Entra ID keeps a deleted
application restorable for 30 days, and each customer tenant keeps its
service principal of an integration application until that tenant's
administrator removes it.
