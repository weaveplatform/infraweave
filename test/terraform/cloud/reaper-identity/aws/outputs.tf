# The values the reaper's workflow reads as the cloud-cleanup
# environment's secrets.

output "role_arn" {
  value = aws_iam_role.reaper.arn
}

output "region" {
  value = var.region
}

# The input passed through, so the environment holds the run-state role
# the reaper assumes.
output "run_state_role_arn" {
  value = var.run_state_role_arn
}

# The identifiers an aws reaper is bound to: it refuses to delete in any
# other account or region, and it deletes records in no other zone than
# lab_zone_id.
output "identifiers" {
  value = jsonencode({
    account_id  = data.aws_caller_identity.current.account_id
    region      = var.region
    lab_zone_id = var.lab_zone_id
  })
}
