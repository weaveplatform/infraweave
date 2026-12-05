locals {
  keys = {
    kek = {
      purpose   = "ENCRYPT_DECRYPT"
      algorithm = "GOOGLE_SYMMETRIC_ENCRYPTION"
      test_role = "roles/cloudkms.cryptoKeyEncrypterDecrypter"
    }
    signing = {
      purpose   = "ASYMMETRIC_SIGN"
      algorithm = "EC_SIGN_P256_SHA256"
      test_role = "roles/cloudkms.signerVerifier"
    }
    pkcs1 = {
      purpose   = "ASYMMETRIC_SIGN"
      algorithm = "RSA_SIGN_PKCS1_3072_SHA256"
      test_role = "roles/cloudkms.signerVerifier"
    }
    pss = {
      purpose   = "ASYMMETRIC_SIGN"
      algorithm = "RSA_SIGN_PSS_3072_SHA256"
      test_role = "roles/cloudkms.signerVerifier"
    }
  }
}

# Each run owns its key versions. Destroy schedules their deletion. The key
# ring is standing because the provider leaves its metadata in Google Cloud.
resource "google_kms_crypto_key" "fixture" {
  for_each = local.keys
  name     = "iw-${substr(sha256(var.ownership.owner), 0, 32)}-${each.key}"
  key_ring = var.key_ring
  purpose  = each.value.purpose
  labels   = local.labels

  version_template {
    algorithm        = each.value.algorithm
    protection_level = "SOFTWARE"
  }

  destroy_scheduled_duration = "86400s"

  lifecycle {
    precondition {
      condition = data.google_project.fixture.number == var.cloud.identifiers.project_number && startswith(
        var.key_ring, "projects/${var.cloud.identifiers.project_id}/locations/${var.cloud.identifiers.location}/keyRings/"
      )
      error_message = "The key ring must be in the configured lab project and location."
    }
    precondition {
      condition     = endswith(var.tester_service_account, "@${var.cloud.identifiers.project_id}.iam.gserviceaccount.com")
      error_message = "The tester must be a service account in the lab project."
    }
  }
}

resource "google_kms_crypto_key_iam_member" "fixture" {
  for_each      = local.keys
  crypto_key_id = google_kms_crypto_key.fixture[each.key].id
  role          = each.value.test_role
  member        = "serviceAccount:${var.tester_service_account}"
}

output "test_environment" {
  value = {
    INFRAWEAVE_TEST_GCPKMS_KEY                  = google_kms_crypto_key.fixture["kek"].id
    INFRAWEAVE_TEST_GCPKMS_SIGNING_KEY          = "${google_kms_crypto_key.fixture["signing"].id}/cryptoKeyVersions/1"
    INFRAWEAVE_TEST_GCPKMS_FEDERATION_PKCS1_KEY = "${google_kms_crypto_key.fixture["pkcs1"].id}/cryptoKeyVersions/1"
    INFRAWEAVE_TEST_GCPKMS_FEDERATION_PSS_KEY   = "${google_kms_crypto_key.fixture["pss"].id}/cryptoKeyVersions/1"
  }
}
