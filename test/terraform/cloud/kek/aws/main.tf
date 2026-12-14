# The AWS keys the awskms signing backend's live test signs tokens with
# (decision 0006): an ECC_NIST_P256 KMS key for SIGN_VERIFY, which signs
# ES256, and an RSA_3072 one, which signs the federation keys' RS256 and
# PS256. The account's key policy default lets its administrators sign
# with them, and the root grants one identity: a role that only a job in
# the repository's key-encryption-keys environment can assume, through
# GitHub's OIDC token, which signs with these two keys alone. No key
# material leaves KMS. The awskms KEK provider has no live test: moto
# serves its contract.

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

# The key-encryption-keys environment's identity, which signs and verifies
# with this root's two keys and reaches no other key.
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
}

resource "aws_iam_role_policy" "ci" {
  name   = "kek"
  role   = aws_iam_role.ci.id
  policy = data.aws_iam_policy_document.ci.json
}
