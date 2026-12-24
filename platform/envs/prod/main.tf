# The prod environment: one EKS cluster with its VPC, node groups,
# databases, observability and Agones.

terraform {
  required_version = ">= 1.10"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    helm = {
      source  = "hashicorp/helm"
      version = "~> 3.0"
    }
  }
  backend "s3" {
    bucket       = "city-of-stars-tfstate"
    key          = "envs/prod.tfstate"
    region       = "us-east-1"
    use_lockfile = true
  }
}

locals {
  env  = "prod"
  cidr = "10.20.0.0/16"
  # Agones's port range, published to the Mac by every game server node.
  game_ports     = { min = 7000, max = 7099 }
  game_host_port = 18000
  # The ingress on the Mac: 127.0.0.1:8300 (HTTP).
  ingress_port = 8300
  gameservers  = { max = 3, desired = 2 }
}

provider "aws" {
  region = "us-east-1"
  default_tags {
    tags = {
      project    = "city-of-stars"
      managed-by = "opentofu"
      stack      = "platform"
      env        = local.env
    }
  }
}

provider "helm" {
  kubernetes = {
    host                   = module.eks.endpoint
    cluster_ca_certificate = module.eks.certificate_authority
    token                  = module.eks.token
  }
}

module "network" {
  source = "../../modules/network"
  name   = local.env
  cidr   = local.cidr
}

module "eks" {
  source             = "../../modules/eks"
  name               = local.env
  kubernetes_version = "1.34"
  subnet_ids         = module.network.private_subnet_ids
  api_port           = 6443
}

module "nodegroups" {
  source       = "../../modules/nodegroups"
  cluster_name = module.eks.name
  subnet_ids   = module.network.private_subnet_ids
  node_groups = {
    system = {
      min_size     = 1
      max_size     = 2
      desired_size = 1
      labels       = { role = "system" }
      ports        = "${local.ingress_port}:30080/tcp"
    }
    gameservers = {
      min_size      = 1
      max_size      = local.gameservers.max
      desired_size  = local.gameservers.desired
      labels        = { role = "gameservers" }
      taints        = [{ key = "dedicated", value = "gameservers", effect = "NO_SCHEDULE" }]
      udp_ports     = "${local.game_ports.min}-${local.game_ports.max}"
      udp_host_port = local.game_host_port
    }
  }
}

module "addons" {
  source       = "../../modules/addons"
  cluster_name = module.eks.name
  depends_on   = [module.nodegroups]
}

module "data" {
  source                   = "../../modules/data-services"
  name                     = local.env
  subnet_ids               = module.network.private_subnet_ids
  client_security_group_id = module.eks.security_group_id
  postgres                 = { db_name = "game" }
  cache                    = {}
  # Prod keeps a final snapshot; dev can be restored from it.
  skip_final_snapshot = false
}

module "ingress" {
  source        = "../../modules/ingress"
  node_selector = { role = "system" }
  depends_on    = [module.nodegroups]
}

# Private names: *.prod.cottoncloud.internal answers 127.0.0.1, where the Mac
# reaches the ingress (on Cotton Cloud, through `cotton resolver`). The
# Host header picks the service.
resource "aws_route53_zone" "internal" {
  name = "prod.cottoncloud.internal"
  vpc {
    vpc_id = module.network.vpc_id
  }
}

resource "aws_route53_record" "wildcard" {
  zone_id = aws_route53_zone.internal.zone_id
  name    = "*.prod.cottoncloud.internal"
  type    = "A"
  ttl     = 300
  records = ["127.0.0.1"]
}

module "observability" {
  source       = "../../modules/observability"
  cluster_name = module.eks.name
  depends_on   = [module.nodegroups]
}

module "agones" {
  source     = "../../modules/agones"
  port_range = local.game_ports
  depends_on = [module.nodegroups]
}

output "cluster_name" {
  value = module.eks.name
}

output "cluster_endpoint" {
  value = module.eks.endpoint
}

output "postgres" {
  value     = module.data.postgres
  sensitive = true
}

output "cache" {
  value = module.data.cache
}
