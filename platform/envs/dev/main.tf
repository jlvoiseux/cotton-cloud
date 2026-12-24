# The dev environment, ephemeral: brought up for a work session or a test
# gate and destroyed after, so it is lean. A single-node cluster (the
# control plane runs the system pods) with one game server node group the
# cluster autoscaler grows under load, a PostgreSQL seeded from a fixture
# or restored from a prod snapshot, a cache, observability and Agones.
#
# It also creates the one-way peering from tools, so the farm's test gates
# reach it, and removes it on destroy. Apply envs/tools first.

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
    key          = "envs/dev.tfstate"
    region       = "us-east-1"
    use_lockfile = true
  }
}

locals {
  env  = "dev"
  cidr = "10.10.0.0/16"
  # Agones's port range, published to the Mac by every game server node.
  game_ports     = { min = 7000, max = 7099 }
  game_host_port = 17000
  # The ingress on the Mac: 127.0.0.1:8200 (HTTP).
  ingress_port = 8200
  gameservers  = { max = 2, desired = 1 }
}

variable "postgres_snapshot" {
  description = "Restore PostgreSQL from this snapshot (e.g. a prod snapshot) instead of starting empty."
  type        = string
  default     = null
}

variable "postgres_seed" {
  description = "Cotton Cloud: seed PostgreSQL once it is up from this SQL file, in the seed directory (~/.cotton/seeds)."
  type        = string
  default     = null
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
  api_port           = 6442
  single_node        = true
  k3s_disable        = ["metrics-server"]
}

module "nodegroups" {
  source       = "../../modules/nodegroups"
  cluster_name = module.eks.name
  subnet_ids   = module.network.private_subnet_ids
  node_groups = {
    gameservers = {
      autoscaled    = true
      min_size      = 1
      max_size      = local.gameservers.max
      desired_size  = local.gameservers.desired
      labels        = { role = "gameservers" }
      taints        = [{ key = "dedicated", value = "gameservers", effect = "NO_SCHEDULE" }]
      udp_ports     = "${local.game_ports.min}-${local.game_ports.max}"
      udp_host_port = local.game_host_port
      # Node 0 always exists (min_size 1): kube-proxy forwards the node port
      # to Traefik on the control plane.
      ports = "${local.ingress_port}:30080/tcp"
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
  postgres = {
    db_name                 = "game"
    backup_retention_period = 0
    snapshot_identifier     = var.postgres_snapshot
    seed                    = var.postgres_seed
  }
  cache = {}
}

module "ingress" {
  source     = "../../modules/ingress"
  depends_on = [module.nodegroups]
}

# Private names: *.dev.cottoncloud.internal answers 127.0.0.1, where the Mac
# reaches the ingress (on Cotton Cloud, through `cotton resolver`). The
# Host header picks the service.
resource "aws_route53_zone" "internal" {
  name = "dev.cottoncloud.internal"
  vpc {
    vpc_id = module.network.vpc_id
  }
}

resource "aws_route53_record" "wildcard" {
  zone_id = aws_route53_zone.internal.zone_id
  name    = "*.dev.cottoncloud.internal"
  type    = "A"
  ttl     = 300
  records = ["127.0.0.1"]
}

# --- One-way peering from tools ---

data "aws_vpc" "tools" {
  tags = { Name = "tools" }
}

data "aws_route_tables" "tools_private" {
  vpc_id = data.aws_vpc.tools.id
  filter {
    name   = "tag:Name"
    values = ["tools-private-*"]
  }
}

resource "aws_vpc_peering_connection" "tools" {
  vpc_id      = data.aws_vpc.tools.id
  peer_vpc_id = module.network.vpc_id
  auto_accept = true
  tags        = { Name = "tools-to-${local.env}" }
}

# Routes both ways (replies need them on AWS); only tools opens connections,
# by security groups on AWS, by construction on Cotton Cloud.
resource "aws_route" "tools_to_dev" {
  for_each = toset(data.aws_route_tables.tools_private.ids)

  route_table_id            = each.value
  destination_cidr_block    = module.network.cidr
  vpc_peering_connection_id = aws_vpc_peering_connection.tools.id
}

resource "aws_route" "dev_to_tools" {
  count = length(module.network.private_route_table_ids)

  route_table_id            = module.network.private_route_table_ids[count.index]
  destination_cidr_block    = data.aws_vpc.tools.cidr_block
  vpc_peering_connection_id = aws_vpc_peering_connection.tools.id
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
