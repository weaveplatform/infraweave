variable "launcher_role" {
  description = "The launchers' IAM role: its name and path, and the permissions boundary your account sets on roles, if any."
  type = object({
    name                 = optional(string, "infraweave-worker-launcher")
    path                 = optional(string, "/")
    permissions_boundary = optional(string)
  })
  default = {}
}

variable "worker_integration_role_arns" {
  description = "The roles of the AWS integrations whose runs this pool serves, the only roles the launchers may assume. Wildcards are allowed, such as arn:aws:iam::<account ID>:role/infraweave-*."
  type        = list(string)

  validation {
    condition     = length(var.worker_integration_role_arns) > 0 && alltrue([for arn in var.worker_integration_role_arns : can(regex("^arn:aws[a-z-]*:iam::([0-9]{12}|\\*):role/.+$", arn))])
    error_message = "worker_integration_role_arns must list at least one IAM role ARN."
  }
}

variable "google_provider_audiences" {
  description = "The full names of the workload identity pool providers of the Google Cloud integrations this pool's launchers reach, https://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>: the only Google audiences the launchers may ask AWS for a web identity token of. Empty for a pool that reaches no Google Cloud integration."
  type        = list(string)
  default     = []

  validation {
    condition     = alltrue([for a in var.google_provider_audiences : can(regex("^https://iam\\.googleapis\\.com/projects/[^/]+/locations/global/workloadIdentityPools/[^/]+/providers/[^/]+$", a))])
    error_message = "Each Google provider audience must be a workload identity pool provider's https://iam.googleapis.com/projects/... name."
  }
}
