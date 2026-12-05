# The HTTP API provides managed HTTPS. Its VPC link reaches the private
# load balancer. InfraWeave authenticates its own callers.
# ref: https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-develop-integrations-private.html

resource "aws_lb" "platform" {
  name                       = local.name
  load_balancer_type         = "application"
  internal                   = true
  subnets                    = aws_subnet.private[*].id
  security_groups            = [aws_security_group.alb.id]
  drop_invalid_header_fields = true
  idle_timeout               = 60
}

resource "aws_lb_target_group" "api" {
  name        = local.name
  vpc_id      = aws_vpc.platform.id
  target_type = "ip"
  protocol    = "HTTP"
  port        = local.ports.api
  # Longer than server.shutdown.ready_delay, so a stopping task is out of
  # rotation before it refuses connections.
  deregistration_delay = 30

  health_check {
    protocol            = "HTTP"
    port                = tostring(local.ports.admin)
    path                = "/readyz"
    matcher             = "200"
    interval            = 10
    timeout             = 5
    healthy_threshold   = 2
    unhealthy_threshold = 3
  }
}

resource "aws_lb_listener" "api" {
  load_balancer_arn = aws_lb.platform.arn
  port              = 80
  protocol          = "HTTP"

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.api.arn
  }
}

resource "aws_apigatewayv2_api" "platform" {
  name          = local.name
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_vpc_link" "platform" {
  name               = local.name
  security_group_ids = [aws_security_group.ingress.id]
  subnet_ids         = aws_subnet.private[*].id
}

resource "aws_apigatewayv2_integration" "platform" {
  api_id                 = aws_apigatewayv2_api.platform.id
  integration_type       = "HTTP_PROXY"
  integration_method     = "ANY"
  integration_uri        = aws_lb_listener.api.arn
  connection_type        = "VPC_LINK"
  connection_id          = aws_apigatewayv2_vpc_link.platform.id
  payload_format_version = "1.0"
  timeout_milliseconds   = 30000

  request_parameters = {
    "overwrite:path" = "$request.path"
  }
}

resource "aws_apigatewayv2_route" "platform" {
  api_id    = aws_apigatewayv2_api.platform.id
  route_key = "$default"
  target    = "integrations/${aws_apigatewayv2_integration.platform.id}"
}

resource "aws_apigatewayv2_stage" "platform" {
  api_id      = aws_apigatewayv2_api.platform.id
  name        = "$default"
  auto_deploy = true

  depends_on = [aws_apigatewayv2_route.platform]
}
