# The lab identity provider: one Dex task at idp.<domain_name>, behind the
# platform's load balancer and certificate, that the organization's OIDC
# provider signs in through. Dex keeps authorization codes in memory, so
# exactly one task runs: a second would answer half the token requests
# without the code the first issued.

locals {
  idp_domain = "idp.${var.domain_name}"
  idp_port   = 5556

  idp_config = yamlencode({
    issuer  = "https://${local.idp_domain}"
    storage = { type = "memory" }
    web     = { http = "0.0.0.0:${local.idp_port}" }
    oauth2 = {
      skipApprovalScreen = true
      passwordConnector  = "local"
    }
    enablePasswordDB = true
    staticPasswords = [{
      email    = var.idp.user_email
      hash     = var.idp.user_password_bcrypt
      username = split("@", var.idp.user_email)[0]
      userID   = "infraweave-lab-user"
    }]
    staticClients = [{
      id           = var.idp.client_id
      secret       = var.idp.client_secret
      name         = "infraweave"
      redirectURIs = ["${local.public_url}/auth/oidc/callback"]
    }]
  })
}

# The configuration holds the client secret and the user's hash, so it
# reaches the task as a secret, never in the task definition.
resource "aws_secretsmanager_secret" "idp" {
  name                    = "${local.name}-idp"
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret_version" "idp" {
  secret_id     = aws_secretsmanager_secret.idp.id
  secret_string = local.idp_config
}

resource "aws_security_group" "idp" {
  name        = "${local.name}-idp"
  description = "infraweave lab identity provider: the load balancer in, HTTPS out"
  vpc_id      = aws_vpc.platform.id
}

resource "aws_vpc_security_group_egress_rule" "alb_idp" {
  security_group_id            = aws_security_group.alb.id
  description                  = "identity provider"
  ip_protocol                  = "tcp"
  from_port                    = local.idp_port
  to_port                      = local.idp_port
  referenced_security_group_id = aws_security_group.idp.id
}

resource "aws_vpc_security_group_ingress_rule" "idp_alb" {
  security_group_id            = aws_security_group.idp.id
  description                  = "identity provider"
  ip_protocol                  = "tcp"
  from_port                    = local.idp_port
  to_port                      = local.idp_port
  referenced_security_group_id = aws_security_group.alb.id
}

# The image pull.
resource "aws_vpc_security_group_egress_rule" "idp_https" {
  security_group_id = aws_security_group.idp.id
  description       = "HTTPS"
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_lb_target_group" "idp" {
  name                 = "${local.name}-idp"
  vpc_id               = aws_vpc.platform.id
  target_type          = "ip"
  protocol             = "HTTP"
  port                 = local.idp_port
  deregistration_delay = 10

  health_check {
    protocol            = "HTTP"
    path                = "/healthz"
    matcher             = "200"
    interval            = 10
    timeout             = 5
    healthy_threshold   = 2
    unhealthy_threshold = 3
  }
}

resource "aws_lb_listener_rule" "idp" {
  listener_arn = aws_lb_listener.https.arn
  priority     = 10

  condition {
    host_header {
      values = [local.idp_domain]
    }
  }

  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.idp.arn
  }
}

resource "aws_ecs_task_definition" "idp" {
  family                   = "${local.name}-idp"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512
  execution_role_arn       = aws_iam_role.execution.arn

  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = var.cpu_architecture
  }

  container_definitions = jsonencode([{
    name      = "dex"
    image     = var.idp_image
    essential = true
    # Dex reads its configuration from a file, and the secret arrives as
    # an environment variable, so the image's shell writes one before
    # Dex starts.
    entryPoint = ["/bin/sh", "-c"]
    command    = ["printf '%s' \"$DEX_CONFIG\" > /tmp/config.yaml && exec dex serve /tmp/config.yaml"]
    secrets = [
      { name = "DEX_CONFIG", valueFrom = aws_secretsmanager_secret.idp.arn },
    ]
    portMappings = [{ containerPort = local.idp_port, protocol = "tcp" }]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        awslogs-group         = aws_cloudwatch_log_group.server.name
        awslogs-region        = var.region
        awslogs-stream-prefix = "dex"
      }
    }
  }])

  depends_on = [aws_secretsmanager_secret_version.idp]
}

resource "aws_ecs_service" "idp" {
  name             = "dex"
  cluster          = aws_ecs_cluster.platform.id
  task_definition  = aws_ecs_task_definition.idp.arn
  desired_count    = 1
  launch_type      = "FARGATE"
  platform_version = "LATEST"

  # A replacement starts only once the old task stops, so two never run.
  deployment_minimum_healthy_percent = 0
  deployment_maximum_percent         = 100

  enable_ecs_managed_tags = true
  propagate_tags          = "SERVICE"
  wait_for_steady_state   = true

  network_configuration {
    subnets          = aws_subnet.private[*].id
    security_groups  = [aws_security_group.idp.id]
    assign_public_ip = false
  }

  load_balancer {
    target_group_arn = aws_lb_target_group.idp.arn
    container_name   = "dex"
    container_port   = local.idp_port
  }

  depends_on = [
    aws_lb_listener_rule.idp,
    aws_route_table_association.private,
    aws_iam_role_policy.execution,
  ]
}

resource "aws_route53_record" "idp" {
  zone_id = var.route53_zone_id
  name    = local.idp_domain
  type    = "A"

  alias {
    name                   = aws_lb.platform.dns_name
    zone_id                = aws_lb.platform.zone_id
    evaluate_target_health = false
  }
}
