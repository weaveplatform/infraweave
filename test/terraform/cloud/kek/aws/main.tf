# The three AWS keys of the key-encryption-keys live tests: the symmetric
# key the awskms key-encryption-key provider wraps data keys with, and the
# two keys the awskms signing backend signs tokens with (decision 0006),
# an ECC_NIST_P256 KMS key for SIGN_VERIFY, which signs ES256, and an
# RSA_3072 one, which signs the federation keys' RS256 and PS256. The
# account's key policy default lets its administrators use them, and the
# root grants one identity: a role that only a job in the repository's
# key-encryption-keys environment can assume, through GitHub's OIDC
# token, which wraps and unwraps with the first key and signs with the
# other two, and reaches no other key. No key material leaves KMS.

resource "aws_kms_key" "kek" {
  description              = "infraweave awskms KEK provider live test"
  key_usage                = "ENCRYPT_DECRYPT"
  customer_master_key_spec = "SYMMETRIC_DEFAULT"
  enable_key_rotation      = true
  deletion_window_in_days  = 7
}

resource "aws_kms_key" "signing" {
  description              = "infraweave awskms signing backend live test"
  customer_master_key_spec = "ECC_NIST_P256"
  key_usage                = "SIGN_VERIFY"
  # KMS's shortest wait before a deleted key is gone.
  deletion_window_in_days = 7
}

resource "aws_kms_key" "federation" {
  description              = "infraweave awskms federation signing live test"
  customer_master_key_spec = "RSA_3072"
  key_usage                = "SIGN_VERIFY"
  deletion_window_in_days  = 7
}

# The account's GitHub OIDC provider, which workers-identity/aws owns; an
# account holds one provider per issuer, so this root only reads it.
data "aws_iam_openid_connect_provider" "github" {
  url = "https://token.actions.githubusercontent.com"
}

data "aws_iam_policy_document" "trust" {
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = [data.aws_iam_openid_connect_provider.github.arn]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = [var.subject]
    }
  }
}

# The key-encryption-keys environment's identity, which wraps and unwraps
# with the key-encryption key, signs and verifies with the two signing
# keys, and reaches no other key.
resource "aws_iam_role" "ci" {
  name                 = "infraweave-kek-ci"
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  max_session_duration = 3600
}

data "aws_iam_policy_document" "ci" {
  statement {
    actions   = ["kms:Sign", "kms:Verify", "kms:GetPublicKey", "kms:DescribeKey"]
    resources = [aws_kms_key.signing.arn, aws_kms_key.federation.arn]
  }

  statement {
    actions   = ["kms:Encrypt", "kms:Decrypt", "kms:DescribeKey"]
    resources = [aws_kms_key.kek.arn]
  }
}

resource "aws_iam_role_policy" "ci" {
  name   = "kek"
  role   = aws_iam_role.ci.id
  policy = data.aws_iam_policy_document.ci.json
}
