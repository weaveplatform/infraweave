# The Google Cloud keys the gcpkms live tests use: the key the KEK provider
# wraps data keys with (decision 0013), the key the signing backend signs
# ES256 with, which their recorded fixtures were recorded against, and the
# RSA keys it signs the federation keys' RS256 and PS256 with (decision
# 0006), one per padding, since a Cloud KMS algorithm fixes it. Whoever
# runs the tests needs Cloud KMS CryptoKey Encrypter/Decrypter on the
# first and Signer/Verifier on the others; the project's owners have both
# already. No key material leaves Cloud KMS, and the root grants one
# identity, the key-encryption-keys environment's: a service account
# with those roles on these four keys alone.

resource "google_project_service" "kms" {
  service            = "cloudkms.googleapis.com"
  disable_on_destroy = false
}

# Cloud KMS never deletes a key ring, so its name is fixed: a later apply
# adopts it rather than failing on a second one.
resource "google_kms_key_ring" "kek" {
  name     = "infraweave-ci"
  location = var.location

  depends_on = [google_project_service.kms]
}

resource "google_kms_crypto_key" "kek" {
  name     = "kek"
  key_ring = google_kms_key_ring.kek.id
  purpose  = "ENCRYPT_DECRYPT"

  version_template {
    algorithm        = "GOOGLE_SYMMETRIC_ENCRYPTION"
    protection_level = "SOFTWARE"
  }

  # Destroying the key schedules its versions for destruction after a day,
  # Cloud KMS's shortest wait.
  destroy_scheduled_duration = "86400s"
}

# The signing backend signs with a version, whose key pair is fixed; the
# first version is the one the live test names.
resource "google_kms_crypto_key" "signing" {
  name     = "signing"
  key_ring = google_kms_key_ring.kek.id
  purpose  = "ASYMMETRIC_SIGN"

  version_template {
    algorithm        = "EC_SIGN_P256_SHA256"
    protection_level = "SOFTWARE"
  }

  destroy_scheduled_duration = "86400s"
}

# The federation keys' versions, one for each RSA padding.
resource "google_kms_crypto_key" "federation" {
  for_each = {
    pkcs1 = "RSA_SIGN_PKCS1_3072_SHA256"
    pss   = "RSA_SIGN_PSS_3072_SHA256"
  }

  name     = "federation-${each.key}"
  key_ring = google_kms_key_ring.kek.id
  purpose  = "ASYMMETRIC_SIGN"

  version_template {
    algorithm        = each.value
    protection_level = "SOFTWARE"
  }

  destroy_scheduled_duration = "86400s"
}

resource "google_project_service" "federation" {
  for_each = toset([
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "sts.googleapis.com",
  ])
  service            = each.value
  disable_on_destroy = false
}

# The condition names the repository and the environment and no workflow
# file, so any workflow of the environment may sign in; the environment's
# deployment branch rule decides the refs, as the subject does on AWS and
# Azure.
resource "google_iam_workload_identity_pool" "kek" {
  workload_identity_pool_id = "infraweave-kek"
  display_name              = "infraweave key-encryption keys"
  description               = "The infraweave key-encryption-keys environment's jobs"

  depends_on = [google_project_service.federation]
}

resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.kek.workload_identity_pool_id
  workload_identity_pool_provider_id = "github"
  display_name                       = "github"

  attribute_mapping = {
    "google.subject"          = "assertion.sub"
    "attribute.repository_id" = "assertion.repository_id"
    "attribute.environment"   = "assertion.environment"
  }
  attribute_condition = join(" && ", [
    "assertion.repository_id == '${var.repository_id}'",
    "assertion.environment == '${var.environment}'",
  ])

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account" "ci" {
  account_id   = "infraweave-kek-ci"
  display_name = "infraweave key-encryption-keys"

  depends_on = [google_project_service.federation]
}

resource "google_service_account_iam_member" "federation" {
  service_account_id = google_service_account.ci.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.kek.name}/attribute.environment/${var.environment}"
}

# Each grant is on one of this root's keys, never on the key ring or the
# project: wrap and unwrap on kek, sign, verify and the public key on the
# signing keys.
resource "google_kms_crypto_key_iam_member" "wrap" {
  crypto_key_id = google_kms_crypto_key.kek.id
  role          = "roles/cloudkms.cryptoKeyEncrypterDecrypter"
  member        = google_service_account.ci.member
}

locals {
  signing_keys = merge(
    { signing = google_kms_crypto_key.signing.id },
    { for padding, k in google_kms_crypto_key.federation : "federation-${padding}" => k.id },
  )
  signing_grants = {
    for pair in setproduct(keys(local.signing_keys), ["roles/cloudkms.signerVerifier", "roles/cloudkms.publicKeyViewer"]) :
    "${pair[0]} ${pair[1]}" => { key = local.signing_keys[pair[0]], role = pair[1] }
  }
}

resource "google_kms_crypto_key_iam_member" "sign" {
  for_each      = local.signing_grants
  crypto_key_id = each.value.key
  role          = each.value.role
  member        = google_service_account.ci.member
}
