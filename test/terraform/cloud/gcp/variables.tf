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

variable "idp_image" {
  description = "The Dex image on GHCR the identity provider runs, pinned by digest: test/deps/images.go's ImageDex, which the cloud run passes. Cloud Run pulls it by digest through this root's Artifact Registry remote repository."
  type        = string

  validation {
    condition     = can(regex("^ghcr\\.io/[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$", var.idp_image))
    error_message = "idp_image must be a GHCR image pinned by digest: ghcr.io/<path>[:<tag>]@sha256:<64 hex digits>."
  }
}

variable "idp" {
  description = "The lab identity provider's one client and one user, which the cloud run generates per run: the client the organization's OIDC provider signs in with, and the user its onboarding signs in as. user_password_bcrypt is the bcrypt hash infraweave-lab hash-password --scheme dex prints."
  type = object({
    client_id            = string
    client_secret        = string
    user_email           = string
    user_password_bcrypt = string
  })
  sensitive = true

  validation {
    condition     = can(regex("^\\$2[aby]\\$[0-9]{2}\\$", var.idp.user_password_bcrypt)) && length(var.idp.client_secret) >= 32
    error_message = "idp.user_password_bcrypt must be a bcrypt hash and idp.client_secret at least 32 characters."
  }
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
  description = "workers-identity/gcp's platform_service_accounts, as emails, when that root's CI service account applies this one: the server and the identity provider run as them, since the CI account may act as no other. They hold one run's platform at a time. Null makes both here."
  type = object({
    platform = string
    idp      = string
  })
  default = null
}

variable "cloud_identity" {
  description = "The clouds the server signs in to as its service account: aws_role_arn, workers-identity/aws's google_role_arns entry for the server, becomes cloud.aws with identity gcp; azure, the tenant and client ID of the Entra application workers-identity/azure gives a federated credential, becomes cloud.azure with identity gcp. Each null leaves that cloud unconfigured."
  type = object({
    aws_role_arn = optional(string)
    azure = optional(object({
      tenant_id = string
      client_id = string
    }))
  })
  default = {}

  validation {
    condition     = var.cloud_identity.aws_role_arn == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$", var.cloud_identity.aws_role_arn))
    error_message = "cloud_identity.aws_role_arn must be an IAM role ARN."
  }
}
