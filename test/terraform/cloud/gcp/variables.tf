variable "project_id" {
  description = "The dedicated lab project the platform lives in: landing-zone/gcp's project_id output."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be 6 to 30 lowercase letters, digits or hyphens, starting with a letter and not ending with a hyphen."
  }
}

variable "region" {
  description = "The region of the Cloud Run service, Cloud SQL instance, subnet, bucket, key ring and Artifact Registry repository."
  type        = string
  default     = "us-central1"

  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]$", var.region))
    error_message = "region must be a Google Cloud region, such as us-central1."
  }
}

variable "ownership" {
  description = "The run that owns this platform, as the cloud run supplies it to every stage: owner, hosting_environment, an RFC 3339 expires_at, and the io.infraweave.lab.* labels, which every resource that takes labels carries with dots and other characters Google labels refuse turned into underscores."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })

  # Google label values admit only lowercase letters, digits, underscores
  # and hyphens, and the owner search compares the value exactly.
  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9_-]{0,62}$", var.ownership.owner)) && var.ownership.hosting_environment != ""
    error_message = "ownership.owner must be 1 to 63 lowercase letters, digits, underscores or hyphens, and ownership.hosting_environment must be set."
  }

  validation {
    condition     = can(timeadd(var.ownership.expires_at, "0s"))
    error_message = "ownership.expires_at must be an RFC 3339 timestamp."
  }

  # Cleanup finds what is left by this label, so a label naming another
  # owner would hide this platform's resources from it.
  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", null) == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with ownership.owner's value."
  }
}

variable "image" {
  description = "The infraweave server image on GHCR, pinned by digest (ghcr.io/<path>@sha256:<digest>). Cloud Run pulls it through this root's Artifact Registry remote repository. Its entrypoint is infraweave all; the service passes it only --config."
  type        = string

  validation {
    condition     = can(regex("^ghcr\\.io/[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*@sha256:[0-9a-f]{64}$", var.image))
    error_message = "image must be a GHCR image pinned by digest: ghcr.io/<path>@sha256:<64 hex digits>, with no tag."
  }
}

variable "coverage" {
  description = "The image is an instrumented (-cover) build and the instances write their coverage to the bucket: each instance gets an in-memory coverage volume the server writes its coverage to, and a sidecar that uploads it under coverage/<instance host name>/ when the instance stops. The server's shutdown is shortened to fit Cloud Run's ten seconds. infraweave-lab sets it on a coverage run alone."
  type        = bool
  default     = false
}

variable "coverage_generation" {
  description = "The server container's COVERAGE_GENERATION with coverage: the value the first revision starts with. The run's collection sets it through the Cloud Run Admin API to start a new revision, and the service ignores that change, so this value matters only at create."
  type        = string
  default     = "0"
}

variable "fips140" {
  description = "The server's FIPS 140-3 mode: on or only sets GODEBUG=fips140=<mode> in the server container, and off sets nothing, which leaves the image's default of on. infraweave-lab sets only on a --fips run."
  type        = string
  default     = "off"
  validation {
    condition     = contains(["off", "on", "only"], var.fips140)
    error_message = "fips140 is off, on or only."
  }
}

variable "domain_name" {
  description = "The lab domain the platform answers at, server.public_url's host. Its Google-managed certificate provisions only once the domain's A record points at the load balancer's address."
  type        = string

  validation {
    condition     = can(regex("^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.)+[a-z]{2,63}$", var.domain_name))
    error_message = "domain_name must be a lower-case DNS name."
  }
}

variable "dns_managed_zone" {
  description = "The Cloud DNS managed zone, in the same project, that holds domain_name; the root creates the A record there. Null leaves the record to whoever controls the domain, who points it at the load_balancer_ip in the platform output."
  type        = string
  default     = null
}

variable "operator_keys" {
  description = "auth.operator.keys: the operator keys whose secrets the acceptance runner holds, as a ULID and the lower-case hex SHA-256 of the secret. Empty starts a platform no operator can act on."
  type = list(object({
    id            = string
    secret_sha256 = string
  }))
  default = []

  validation {
    condition = alltrue([for k in var.operator_keys :
      can(regex("^[0-9A-HJKMNP-TV-Z]{26}$", k.id)) && can(regex("^[0-9a-f]{64}$", k.secret_sha256))
    ])
    error_message = "Each operator key needs a ULID id and a secret_sha256 of 64 lower-case hex digits."
  }
}

variable "subnet_cidr" {
  description = "The subnet Cloud Run's Direct VPC egress takes its addresses from. Each instance uses addresses from it, and Google recommends at least a /26."
  type        = string
  default     = "10.20.0.0/24"

  validation {
    condition     = can(cidrnetmask(var.subnet_cidr)) && tonumber(split("/", var.subnet_cidr)[1]) <= 26
    error_message = "subnet_cidr must be an IPv4 CIDR block of /26 or larger."
  }
}

variable "database_tier" {
  description = "The Cloud SQL machine type, of the Enterprise edition."
  type        = string
  default     = "db-custom-1-3840"
}

variable "network" {
  description = "workers-identity/gcp's platform_network: a network and subnet in region, behind a private services peering, that outlive this root. Cloud Run keeps a deleted service's egress addresses reserved for one to two hours, so a lab run, whose cleanup must finish, passes it. Null makes a network here, from subnet_cidr."
  type = object({
    network    = string
    subnetwork = string
  })
  default = null
}

variable "service_accounts" {
  description = "workers-identity/gcp's platform_service_accounts, as emails, when that root's CI service account applies this one: the server runs as it, since the CI account may act as no other. It holds one run's platform at a time. Null makes it here."
  type = object({
    platform = string
  })
  default = null
}

variable "cloud_identity" {
  description = "The server's cloud.aws, cloud.azure and cloud.gcp settings: how it signs in to each cloud as its own identity, holding no key or client secret. infraweave-lab composes them from the three clouds' workers-identity inputs. Each null section, and each null field, is left out of the configuration."
  type = object({
    aws = optional(object({
      identity = string
      role_arn = optional(string)
      audience = optional(string)
    }))
    azure = optional(object({
      identity  = string
      tenant_id = string
      client_id = string
    }))
    gcp = optional(object({
      identity                   = string
      project                    = string
      workload_identity_provider = optional(string)
      service_account            = optional(string)
      audience                   = optional(string)
    }))
  })
  default = {}

  validation {
    condition = alltrue([
      var.cloud_identity.aws == null || contains(["default", "gcp", "azure"], try(var.cloud_identity.aws.identity, "")),
      var.cloud_identity.azure == null || contains(["default", "gcp", "aws"], try(var.cloud_identity.azure.identity, "")),
      var.cloud_identity.gcp == null || contains(["default", "aws", "azure"], try(var.cloud_identity.gcp.identity, "")),
    ])
    error_message = "cloud_identity's identity is default, or a hosting cloud the server signs in from: aws gcp or azure, azure gcp or aws, gcp aws or azure."
  }

  validation {
    condition     = try(var.cloud_identity.aws.role_arn, null) == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$", var.cloud_identity.aws.role_arn))
    error_message = "cloud_identity.aws.role_arn must be an IAM role ARN."
  }
}


variable "identity_provider" {
  description = "The OpenID Connect provider the run signs its test user in through, deployed beside the server: Dex's image, pinned by digest, and its configuration as JSON without the issuer, which this root sets. infraweave-lab passes it in TF_VAR_identity_provider, since the configuration holds the client secret. Null deploys none."
  type        = object({ image = string, config = string })
  sensitive   = true
  default     = null

  validation {
    condition     = var.identity_provider == null || can(regex("^[^@\\s]+@sha256:[0-9a-f]{64}$", var.identity_provider.image)) && can(keys(jsondecode(var.identity_provider.config)))
    error_message = "identity_provider needs an image pinned by digest and a configuration that is a JSON object."
  }
}
