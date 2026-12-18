# INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY, which the live test reads: the key's
# ARN, whose region the backend signs in.
output "signing_key_arn" {
  value = aws_kms_key.signing.arn
}

# INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY, which the live test signs RS256
# and PS256 with: the RSA key's ARN.
output "federation_key_arn" {
  value = aws_kms_key.federation.arn
}

# KEK_AWS_ROLE, the role the key-encryption-keys environment's jobs
# assume.
output "role_arn" {
  value = aws_iam_role.ci.arn
}

# KEK_AWS_REGION, the keys' region, which the jobs sign in to.
output "region" {
  value = var.region
}

# INFRAWEAVE_TEST_AWSKMS_KEY, which the KEK provider's live test reads: the
# key's ARN, whose region the provider wraps in.
output "key_arn" {
  value = aws_kms_key.kek.arn
}
