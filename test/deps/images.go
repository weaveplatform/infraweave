package deps

import (
	"errors"
	"fmt"
	"os"
)

// Every container image the suite pulls, pinned by the digest of its
// multi-platform index so a run is repeatable on any host. deps-refresh.yml
// moves each pin to its image's newest release, a PostgreSQL pin within its
// major; the tag names the release for a reader, and the digest is what
// Docker pulls. internal/platform/sql/sqltest runs on the same pins. The
// runner images the suite builds pin their base in their Dockerfiles under
// deploy/images, which Dependabot moves.
const (
	// ImageK3s is the Terraform-owned local Kubernetes control-plane
	// fixture, and the control plane StartKubernetesAPI starts.
	ImageK3s = "rancher/k3s:v1.37.4-k3s1@sha256:df13d70f3ae9f8b4fc60516ef6c78d6f7da7367e41016611ed9a7f2e9b804f9a"
	// ImagePostgres serves @postgres: PostgreSQL 18, the version floor.
	//
	// ref: decision 0005
	ImagePostgres = "postgres:18.7@sha256:5bf055c7e002b432aea71501b03b09c53097f68e4456a87529efb48637fae579"
	// ImagePostgresNext is the next major, its beta or release candidate
	// until it is generally available, which the postgres-next job runs.
	//
	// ref: decision 0016
	ImagePostgresNext = "postgres:19.0@sha256:f8f9045d6c44914ba11f543c384de341695e210d2af440c6b82a409de20a80c6"
	// ImagePostgresBelowFloor is PostgreSQL 17, one major below the version
	// floor, which every process mode must refuse.
	//
	// ref: decision 0005
	ImagePostgresBelowFloor = "postgres:17.12@sha256:1b1eb5b6a5814539681da4115da7c68dba070af277f94e0a771b05d3b2ff4b3a"
	// ImageObjectStore serves @objectstore: RustFS, the S3-compatible store
	// the suite runs the s3 driver against.
	//
	// ref: decisions 0010 and 0016
	ImageObjectStore = "rustfs/rustfs:1.1.0@sha256:2b7ab5b97481d4670de29826b09999ec809ad94e1825cec39642023477742620"
	// ObjectStoreReady is ImageObjectStore's readiness path, which answers
	// 200 once its storage, IAM and locks are connected. /health answers
	// 200 as soon as the listener is up, while S3 requests still answer
	// 503 for a moment longer on a loaded host.
	ObjectStoreReady = "/health/ready"
	// ImageFakeGCS is the Cloud Storage emulator objectstoretest's gcs
	// suite runs against.
	ImageFakeGCS = "fsouza/fake-gcs-server:1.56.1@sha256:797ce226d62f947c009dc40246b30cfb456b8473d8241407f9d6f2c04e4d69ef"
	// ImageAzurite is the Blob Storage emulator objectstoretest's
	// azureblob suite runs against.
	ImageAzurite = "mcr.microsoft.com/azure-storage/azurite:3.38.0@sha256:c26024d62bf4a5b88a40968afd217234c00e1fc9a4790dc6105d1ca7979f6eec"
	// ImageVault is the Vault whose Transit engine the vault KEK
	// provider's suite, the vault start and @vault run against.
	ImageVault = "hashicorp/vault:2.2.2@sha256:dfa48c2fa2b0099ccb47681ec5c4804bf5aec9d6879ecfee07ad4b92a5427ad6"
	// ImageGitea serves @vcs: a Git host with real repositories, webhooks
	// and commit statuses, in place of hosted VCS providers.
	//
	// ref: decision 0016
	ImageGitea = "gitea/gitea:28.5.0@sha256:619803f3608fee9d3689e7747343f09ca341230a0c32122740802609b097fa3d"
	// ImageOAuth2Mock is navikt's mock-oauth2-server, the third-party
	// OpenID Provider @oidc signs browsers in through: its issuers are path
	// segments, and its sign-in form takes the subject and claims.
	//
	// ref: decision 0016
	ImageOAuth2Mock = "ghcr.io/navikt/mock-oauth2-server:8.1.0@sha256:67da92438a93d4a79d5b7104c3bca6c150a12c21d8f5de154269bec741a2d531"
	// ImageDex is the OpenID Connect provider the runner's services root
	// runs, so an organization onboards through a real provider: beside a
	// deployed server, and for a cloud run behind the run's tunnel at a
	// public address.
	ImageDex = "ghcr.io/dexidp/dex:v2.46.1@sha256:65b72ca0f4b0bf6d4ada84ec21da8851782563404ac7b8f926923d27ceced9ab"
	// ImageMoto is the AWS emulator whose KMS the awskms KEK provider's
	// suite runs against. LocalStack's image needs a licence token to
	// start, which no public pull request has.
	ImageMoto = "motoserver/moto:5.2.7@sha256:9d6a02f85c40484818cece7a5f54cb27ca4a5eabcfe395c8da1462dcd4997219"
	// ImageBitbucketDC is the Bitbucket Data Center the scheduled
	// vcs-provider-integration job starts with its licence, since Atlassian
	// hosts none; the job reads the pin from this line.
	//
	// ref: decision 0016
	ImageBitbucketDC = "atlassian/bitbucket:11.0.0@sha256:fa08394eba4cd8a1cafa5309e6e7a36e6e8310ea5726e35106de90139bde1139"
	// ImageGitLabCE is the GitLab the scheduled vcs-provider-integration job
	// starts, since GitLab.com offers the group and project access tokens
	// the lab mints only on paid tiers; the job reads the pin from this line.
	//
	// ref: decision 0016
	ImageGitLabCE = "gitlab/gitlab-ce:19.7.0-ce.0@sha256:ee679d1bf127f7494bf39b8028193b4fab2dc71705856c19fc6f78ef94fc3716"
	// ImageSpaceliftRunnerTerraform is Spacelift's public Terraform runner
	// image, a weekly rebuild of a release, which a stack names as its
	// runner image to show that an image meeting the runner image contract
	// runs unchanged. Its official GHCR backup avoids ECR Public's anonymous
	// data allowance on shared CI egress. Upstream publishes the same image:
	// https://github.com/spacelift-io/runner-terraform#docker-repository
	//
	// ref: decision 0008 § "Runner images"
	ImageSpaceliftRunnerTerraform = "ghcr.io/spacelift-io/runner-terraform:v2.5.1_20261214@sha256:69221b41f8702c0935b276c63d96b5da4c12af8a5de69c433e152931509d09d2"
	// ImageSCIM2CLI is scim2-cli, the SCIM compliance tester the
	// scim-protocol-compliance capability profile runs against /scim/v2 of
	// the process target. Its entrypoint is scim2, and it writes its report
	// to standard output, so a run mounts nothing.
	ImageSCIM2CLI = "ghcr.io/python-scim/scim2-cli:0.8.0@sha256:eeadcd1545f1f5f5eb07f928aa403d9eb949c34f7e7018cf44dd8ba62c42e56a"
)

// ErrPostgresEnv marks a PostgresEnv value that names no image.
var ErrPostgresEnv = errors.New("unknown " + PostgresEnv)

// PostgresEnv selects the PostgreSQL major @postgres and sqltest start:
// unset or empty for ImagePostgres, next for ImagePostgresNext.
const PostgresEnv = "INFRAWEAVE_POSTGRES"

// Postgres is the PostgreSQL image this run starts. Any other value of
// PostgresEnv is an error rather than the floor, so a misspelt next never
// passes on the floor unnoticed.
func Postgres() (string, error) {
	switch v := os.Getenv(PostgresEnv); v {
	case "":
		return ImagePostgres, nil
	case "next":
		return ImagePostgresNext, nil
	default:
		return "", fmt.Errorf("%w: %q: want next or unset", ErrPostgresEnv, v)
	}
}
