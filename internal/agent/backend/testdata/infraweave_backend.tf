# infraweave writes this file for the run. The run's credentials are in
# its environment, never here.
terraform {
  backend "http" {
    address        = "https://relay.internal:8443/state/v1/stacks/01JD6Z3Q4W8N5V2K7M9P0R1S3T"
    lock_address   = "https://relay.internal:8443/state/v1/stacks/01JD6Z3Q4W8N5V2K7M9P0R1S3T/lock"
    unlock_address = "https://relay.internal:8443/state/v1/stacks/01JD6Z3Q4W8N5V2K7M9P0R1S3T/unlock"
    lock_method    = "POST"
    unlock_method  = "POST"
  }
}
