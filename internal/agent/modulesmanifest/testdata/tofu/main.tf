module "vpc" {
  source  = "terraform-aws-modules/vpc/aws"
  version = "6.9.0"
}

module "vpc_again" {
  source  = "terraform-aws-modules/vpc/aws"
  version = "6.9.0"
}

module "endpoints" {
  source  = "terraform-aws-modules/vpc/aws//modules/vpc-endpoints"
  version = "6.9.0"
}

module "local" {
  source = "./network"
}

module "git" {
  source = "git::https://github.com/terraform-aws-modules/terraform-aws-vpc.git//modules/flow-log?ref=v6.9.0"
}
