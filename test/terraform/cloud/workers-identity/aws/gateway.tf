locals {
  gateway = "${local.arn}:apigateway:${var.region}::"
  # V2 routes and integrations cannot carry tags independently.
  gateway_children = [
    "${local.gateway}/apis/*/integrations",
    "${local.gateway}/apis/*/integrations/*",
    "${local.gateway}/apis/*/routes",
    "${local.gateway}/apis/*/routes/*",
    "${local.gateway}/apis/*/stages",
    "${local.gateway}/apis/*/stages/$default",
  ]
}

# ref: https://docs.aws.amazon.com/service-authorization/latest/reference/list_apigatewayv2.html
data "aws_iam_policy_document" "gateway" {
  statement {
    sid     = "CreateOwnedIngress"
    actions = ["apigateway:POST"]
    resources = [
      "${local.gateway}/apis",
      "${local.gateway}/vpclinks",
    ]
    condition {
      test     = local.owner_created.test
      variable = local.owner_created.variable
      values   = local.owner_created.values
    }
  }

  statement {
    sid     = "ReadIngress"
    actions = ["apigateway:GET"]
    resources = concat(local.gateway_children, [
      "${local.gateway}/apis/*",
      "${local.gateway}/vpclinks/*",
      "${local.gateway}/tags/*",
    ])
  }

  statement {
    sid     = "ManageOwnedIngress"
    actions = ["apigateway:DELETE", "apigateway:PATCH"]
    resources = [
      "${local.gateway}/apis/*",
      "${local.gateway}/vpclinks/*",
    ]
    condition {
      test     = local.owner_held.test
      variable = local.owner_held.variable
      values   = local.owner_held.values
    }
  }

  statement {
    sid     = "ManageIngressTags"
    actions = ["apigateway:POST", "apigateway:DELETE"]
    resources = [
      "${local.gateway}/tags/${urlencode("${local.gateway}/apis/")}*",
      "${local.gateway}/tags/${urlencode("${local.gateway}/vpclinks/")}*",
    ]
  }

  # These paths cover only the API's integration, route and default stage.
  # The dedicated lab account is the boundary for untaggable child paths.
  statement {
    sid       = "ManageLabRoutes"
    actions   = ["apigateway:POST", "apigateway:PATCH", "apigateway:DELETE"]
    resources = local.gateway_children
  }
}

resource "aws_iam_policy" "gateway" {
  name        = "${local.self}-gateway"
  description = "Configure and remove the AWS worker lab's per-run API Gateway ingress."
  policy      = data.aws_iam_policy_document.gateway.json
}

resource "aws_iam_role_policy_attachment" "gateway" {
  role       = aws_iam_role.ci.name
  policy_arn = aws_iam_policy.gateway.arn
}
