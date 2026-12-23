variable "project_id" {
  description = "The federation project the relying parties live in: landing-zone/gcp's federation_project_id output, a project apart from the lab project's identities. It has no default, so the root never applies into a project nobody named."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be 6 to 30 lowercase letters, digits or hyphens, starting with a letter and not ending with a hyphen."
  }
}

variable "project_number" {
  description = "The federation project's number: landing-zone/gcp's federation_project_number output. The principal identifiers of the pool name the project by its number."
  type        = string

  validation {
    condition     = can(regex("^[0-9]{1,20}$", var.project_number))
    error_message = "project_number must be the project's numeric ID."
  }
}

variable "region" {
  description = "The region of the buckets."
  type        = string
  default     = "us-central1"

  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]$", var.region))
    error_message = "region must be a Google Cloud region, such as us-central1."
  }
}

variable "ownership" {
  description = "The run that owns these relying parties, as the cloud run supplies it to every stage: owner, hosting_environment, an RFC 3339 expires_at, and the io.infraweave.lab.* labels, which every bucket carries with dots and other characters Google labels refuse turned into underscores."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })

  # The owner is a run's, as the reaper requires before it deletes, and
  # every bucket is named for it: the longest, <owner>-fed-token-
  # impersonated, must fit Cloud Storage's 63 characters. Its tail is
  # hexadecimal digits and hyphens, the form of a run's owner, so no
  # bucket name holds the word Google, which Cloud Storage refuses.
  validation {
    condition = (
      can(regex("^iw-lab-[0-9a-f-]{1,33}$", var.ownership.owner)) &&
      var.ownership.hosting_environment != ""
    )
    error_message = "ownership.owner must be iw-lab- and 1 to 33 hexadecimal digits or hyphens, and ownership.hosting_environment must be set."
  }

  validation {
    condition     = can(timeadd(var.ownership.expires_at, "0s"))
    error_message = "ownership.expires_at must be an RFC 3339 timestamp."
  }

  # The reaper finds what is left by this label, so a label naming another
  # owner would hide these resources from it.
  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", null) == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with ownership.owner's value."
  }
}

variable "issuer" {
  description = "The deployment's OIDC federation issuer, its public URL (auth.federation.issuer): the issuer_uri of the token path's providers, which Google compares with a token's iss."
  type        = string

  # A trailing slash would never match the token's iss.
  validation {
    condition     = can(regex("^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(/[A-Za-z0-9._~-]+)*$", var.issuer))
    error_message = "issuer must be an https URL of a lower-case host, with an optional path, and no trailing slash, query or fragment."
  }
}

variable "audience" {
  description = "The aud of the account's tokens: the issuer's host, \"/\" and the account's slug, the one allowed audience of the token path's providers."
  type        = string

  validation {
    condition = (
      trimprefix(var.audience, "${split("/", trimprefix(var.issuer, "https://"))[0]}/") != var.audience &&
      can(regex("^[a-z0-9][a-z0-9-]*$", trimprefix(var.audience, "${split("/", trimprefix(var.issuer, "https://"))[0]}/")))
    )
    error_message = "audience must be the issuer's host, \"/\" and an account slug of lowercase letters, digits and hyphens."
  }
}

variable "space_id" {
  description = "The space the runs are in: the spaceId the token path's deployment provider admits."
  type        = string

  # The ID stands in a quoted string of the attribute condition, and a
  # colon would end the subject's space part.
  validation {
    condition     = can(regex("^[A-Za-z0-9][A-Za-z0-9_-]*$", var.space_id))
    error_message = "space_id must be letters, digits, underscores and hyphens, starting with a letter or digit."
  }

  # Google refuses a google.subject over 127 bytes, and the longest
  # subject of fed-gcp-token's runs, space:<space_id>:stack:fed-gcp-token:
  # run_type:PROPOSED:scope:write, is 56 bytes beside the space.
  validation {
    condition     = length(var.space_id) <= 71
    error_message = "space_id must be at most 71 characters, so every subject of the token stack fits Google's 127 bytes."
  }
}

variable "worker_identities" {
  description = "What the launcher of each worker pool cloud presents to Google, by worker pool cloud: exactly the keys aws, azure and gcp, each null for a pool that is not attached, whose provider is not created, or {issuer, subject, audience, token_audience}: its token's iss and sub, the audience it requests the token for, and the token's aud. A launcher on EKS presents the JWT AWS's outbound identity federation issues for its role, on AKS its managed identity's Entra token, requested by an application's identifier URI and carrying the application's ID as aud, and on GKE its service account's ID token."
  type = map(object({
    issuer         = string
    subject        = string
    audience       = string
    token_audience = string
  }))

  validation {
    condition     = join(",", sort(keys(var.worker_identities))) == "aws,azure,gcp"
    error_message = "worker_identities must have exactly the keys aws, azure and gcp."
  }

  validation {
    condition = length([
      for w in values(var.worker_identities) : w
      if w != null && !can(regex("^https://[A-Za-z0-9.-]+(/[A-Za-z0-9._~-]+)*/?$", w.issuer))
    ]) == 0
    error_message = "Each worker_identities issuer must be an https URL without a query or fragment."
  }

  # The subject stands in a quoted string of the attribute condition and
  # in a principal identifier, and google.subject takes at most 127 bytes.
  validation {
    condition = length([
      for w in values(var.worker_identities) : w
      if w != null && !can(regex("^[A-Za-z0-9][A-Za-z0-9:/._@+=,-]{0,126}$", w.subject))
    ]) == 0
    error_message = "Each worker_identities subject must be 1 to 127 letters, digits and the characters :/._@+=,- starting with a letter or digit."
  }

  validation {
    condition = length([
      for w in values(var.worker_identities) : w
      if w != null && !(can(regex("^[A-Za-z0-9][A-Za-z0-9:/._~-]{0,511}$", w.audience)) && can(regex("^[A-Za-z0-9][A-Za-z0-9:/._~-]{0,511}$", w.token_audience)))
    ]) == 0
    error_message = "Each worker_identities audience and token_audience must be 1 to 512 letters, digits and the characters :/._~- starting with a letter or digit."
  }
}
