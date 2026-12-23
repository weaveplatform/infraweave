variable "subscription_id" {
  description = "The dedicated lab subscription the platform lives in: landing-zone/azure's subscription_id output."
  type        = string

  validation {
    condition     = can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.subscription_id))
    error_message = "subscription_id must be a subscription ID, a lower-case GUID."
  }
}

variable "location" {
  description = "The region every resource of the platform lives in."
  type        = string
  default     = "uksouth"
}

variable "ownership" {
  description = "The run that owns this platform, as the cloud run supplies it to every stage: owner, hosting_environment, an RFC 3339 expires_at, and the io.infraweave.lab.* labels every resource is tagged with."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })

  # The owner names the resource group, and resource group names admit
  # these characters; the owner search compares the tag value exactly.
  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]{0,62}$", var.ownership.owner)) && var.ownership.hosting_environment != ""
    error_message = "ownership.owner must be 1 to 63 lower-case letters, digits or hyphens, starting with a letter or digit, and ownership.hosting_environment must be set."
  }

  validation {
    condition     = can(timeadd(var.ownership.expires_at, "0s"))
    error_message = "ownership.expires_at must be an RFC 3339 timestamp."
  }

  # Cleanup finds what is left by this tag, so a label naming another
  # owner would hide this platform's resources from it.
  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", null) == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with ownership.owner's value."
  }
}

variable "image" {
  description = "The infraweave server image, pinned by digest (<repository>@sha256:<digest>), which Container Apps pulls anonymously. Its entrypoint is infraweave all; the app passes it only --config."
  type        = string

  validation {
    condition     = can(regex("^[^@\\s]+@sha256:[0-9a-f]{64}$", var.image))
    error_message = "image must be pinned by digest: <repository>@sha256:<64 hex digits>."
  }
}

variable "coverage" {
  description = "The image is an instrumented (-cover) build and the replicas write their coverage to the blob container: each replica gets a coverage volume the server writes its coverage to, and a sidecar that uploads it under coverage/<replica host name>/ when the replica stops. infraweave-lab sets it on a coverage run alone."
  type        = bool
  default     = false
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
  description = "The lab domain the platform answers at, server.public_url's host. It lies below dns_zone, where its verification and CNAME records are created, and Container Apps issues its managed certificate."
  type        = string

  validation {
    condition     = can(regex("^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.)+[a-z]{2,63}$", var.domain_name))
    error_message = "domain_name must be a lower-case DNS name."
  }

  # A CNAME cannot sit at a zone's apex.
  validation {
    condition     = endswith(var.domain_name, ".${var.dns_zone.name}")
    error_message = "domain_name must be a name below dns_zone.name, not its apex."
  }
}

variable "dns_zone" {
  description = "The public Azure DNS zone, in the same subscription, that holds domain_name. The platform borrows it: its records are created there, and the zone itself is never changed."
  type = object({
    name                = string
    resource_group_name = string
  })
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

variable "vnet_cidr" {
  description = "The virtual network's IPv4 range: a /23 for the Container Apps environment and a /24 for PostgreSQL are taken from its start."
  type        = string
  default     = "10.72.0.0/16"

  validation {
    condition     = can(cidrnetmask(var.vnet_cidr)) && tonumber(split("/", var.vnet_cidr)[1]) <= 22
    error_message = "vnet_cidr must be an IPv4 CIDR block of /22 or larger."
  }
}

variable "cpu" {
  description = "Each replica's vCPUs, of a Consumption profile size that memory fits."
  type        = number
  default     = 1
}

variable "memory" {
  description = "Each replica's memory, twice its vCPUs in Gi on the Consumption profile."
  type        = string
  default     = "2Gi"
}

variable "postgres_sku" {
  description = "The PostgreSQL Flexible Server SKU. Burstable B1ms allows 50 connections, of which Azure reserves 15, fewer than two replicas' pools of 20 and their listening connections need; B2s allows several hundred."
  type        = string
  default     = "B_Standard_B2s"
}

variable "log_level" {
  description = "log.level: debug, info, warn or error."
  type        = string
  default     = "info"

  validation {
    condition     = contains(["debug", "info", "warn", "error"], var.log_level)
    error_message = "log_level must be debug, info, warn or error."
  }
}
variable "resource_group_name" {
  description = "An existing resource group the platform lives in: workers-identity/azure's platform_resource_group_name, when that root's CI identity applies this one, since it may create nothing outside it. Null creates the group <owner>-platform. An existing group holds one run's platform at a time, since the platform's resource names are fixed within it."
  type        = string
  default     = null
}

variable "register_resource_providers" {
  description = "Whether the provider registers the resource providers the platform uses. False when workers-identity/azure's CI identity applies the root, since it may register none and that root registers them."
  type        = bool
  default     = true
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
      var.cloud_identity.azure == null || contains(["default", "gcp", "aws", "azure"], try(var.cloud_identity.azure.identity, "")),
      var.cloud_identity.gcp == null || contains(["default", "aws", "azure"], try(var.cloud_identity.gcp.identity, "")),
    ])
    error_message = "cloud_identity's identity is default, or a hosting cloud the server signs in from: aws gcp or azure, azure gcp, aws or azure, gcp aws or azure. On azure, cloud.azure.identity azure signs in as the operator application with the app's managed identity."
  }

  validation {
    condition     = try(var.cloud_identity.aws.role_arn, null) == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$", var.cloud_identity.aws.role_arn))
    error_message = "cloud_identity.aws.role_arn must be an IAM role ARN."
  }
}

variable "identity_id" {
  description = "workers-identity/azure's server_identity.id: the stable user-assigned identity the server runs as, which the other clouds' trust names. This run's role assignments to it are scoped to the run's resources. Null creates an identity for the run."
  type        = string
  default     = null

  validation {
    condition     = var.identity_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft.ManagedIdentity/userAssignedIdentities/[^/]+$", var.identity_id))
    error_message = "identity_id must be a user-assigned identity's resource ID."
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
