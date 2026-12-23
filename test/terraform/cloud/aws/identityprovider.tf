# Dex, the OpenID Connect provider the run signs its test user in through:
# one task behind the platform's load balancer, on the platform's domain and
# certificate. The server and the acceptance runner both reach it at its
# issuer, as any client on the internet does.
#
# The issuer has a listener of its own, 8443, rather than a path rule on the
# platform's: the browser that signs in tells the provider from the platform
# by its host and port, and the lab's CI role may create a listener but no
# rule. Dex keeps its state in memory, so there is one task.

locals {
  # Whether a provider is deployed is no secret; its configuration is.
  identity_provider = toset(nonsensitive(var.identity_provider != null) ? ["dex"] : [])
  dex = {
    port          = 5556
    listener_port = 8443
  }
  issuer = "${local.public_url}:${local.dex.listener_port}/dex"
}

resource "aws_lb_target_group" "dex" {
  for_each = local.identity_provider

  name                 = "${local.name}-${each.key}"
  vpc_id               = aws_vpc.platform.id
  target_type          = "ip"
  protocol             = "HTTP"
  port                 = local.dex.port
  deregistration_delay = 5

  health_check {
    protocol            = "HTTP"
    path                = "/dex/healthz"
    matcher             = "200"
    interval            = 10
    timeout             = 5
    healthy_threshold   = 2
    unhealthy_threshold = 3
  }
}

resource "aws_lb_listener" "dex" {
  for_each = local.identity_provider

  load_balancer_arn = aws_lb.platform.arn
  port              = local.dex.listener_port
  protocol          = "HTTPS"
  ssl_policy        = aws_lb_listener.https.ssl_policy
  certificate_arn   = aws_acm_certificate_validation.platform.certificate_arn

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.dex[each.key].arn
  }
}

resource "aws_vpc_security_group_ingress_rule" "alb_dex" {
  for_each          = length(local.identity_provider) > 0 ? toset(var.ingress_cidrs) : []
  security_group_id = aws_security_group.alb.id
  description       = "HTTPS to Dex"
  ip_protocol       = "tcp"
  from_port         = local.dex.listener_port
  to_port           = local.dex.listener_port
  cidr_ipv4         = each.value
}

resource "aws_vpc_security_group_egress_rule" "alb_dex" {
  for_each                     = local.identity_provider
  security_group_id            = aws_security_group.alb.id
  description                  = "Dex listener"
  ip_protocol                  = "tcp"
  from_port                    = local.dex.port
  to_port                      = local.dex.port
  referenced_security_group_id = aws_security_group.tasks.id
}

resource "aws_vpc_security_group_ingress_rule" "tasks_dex" {
  for_each                     = local.identity_provider
  security_group_id            = aws_security_group.tasks.id
  description                  = "Dex listener"
  ip_protocol                  = "tcp"
  from_port                    = local.dex.port
  to_port                      = local.dex.port
  referenced_security_group_id = aws_security_group.alb.id
}

# The server fetches the issuer's discovery document and keys, and redeems
# sign-in codes, at the issuer's public address.
resource "aws_vpc_security_group_egress_rule" "tasks_issuer" {
  for_each          = local.identity_provider
  security_group_id = aws_security_group.tasks.id
  description       = "HTTPS to the issuer"
  ip_protocol       = "tcp"
  from_port         = local.dex.listener_port
  to_port           = local.dex.listener_port
  cidr_ipv4         = "0.0.0.0/0"
}

# Fargate mounts no file from outside a task, so the container writes its
# configuration from its environment before Dex starts. The definition
# outlives the run as an inactive revision, and the secret it holds opens
# only the Dex the run destroyed.
resource "aws_ecs_task_definition" "dex" {
  for_each = local.identity_provider

  family                   = "${local.name}-${each.key}"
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
    name       = each.key
    image      = var.identity_provider.image
    essential  = true
    entryPoint = ["sh", "-c"]
    command    = ["umask 077 && printf '%s\\n' \"$DEX_CONFIG\" > /tmp/dex.yaml && exec dex serve /tmp/dex.yaml"]
    environment = [
      { name = "DEX_CONFIG", value = jsonencode(merge(jsondecode(var.identity_provider.config), { issuer = local.issuer })) },
    ]
    portMappings = [{ containerPort = local.dex.port, protocol = "tcp" }]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        awslogs-group         = aws_cloudwatch_log_group.server.name
        awslogs-region        = var.region
        awslogs-stream-prefix = each.key
      }
    }
  }])
}

resource "aws_ecs_service" "dex" {
  for_each = local.identity_provider

  name                              = each.key
  cluster                           = aws_ecs_cluster.platform.id
  task_definition                   = aws_ecs_task_definition.dex[each.key].arn
  desired_count                     = 1
  launch_type                       = "FARGATE"
  platform_version                  = "LATEST"
  health_check_grace_period_seconds = 60
  enable_ecs_managed_tags           = true
  propagate_tags                    = "SERVICE"
  wait_for_steady_state             = true

  deployment_circuit_breaker {
    enable   = true
    rollback = false
  }

  network_configuration {
    subnets          = aws_subnet.private[*].id
    security_groups  = [aws_security_group.tasks.id]
    assign_public_ip = false
  }

  load_balancer {
    target_group_arn = aws_lb_target_group.dex[each.key].arn
    container_name   = each.key
    container_port   = local.dex.port
  }

  depends_on = [
    aws_iam_role_policy.execution,
    aws_lb_listener.dex,
    aws_vpc_security_group_egress_rule.alb_dex,
    aws_vpc_security_group_ingress_rule.tasks_dex,
  ]
}
