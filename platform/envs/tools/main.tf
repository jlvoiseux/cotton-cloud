# The tools environment: the always-on build farm. One EKS cluster in its
# own VPC with a system node group and a build node group that scales to
# zero when idle, DocumentDB and Valkey for Horde, the Linux agent's
# retained workspace volume, an ingress, External Secrets and the
# observability add-on.
#
# Test gates reach the ephemeral dev environment through a one-way peering
# that dev creates (envs/dev), so destroying dev removes it.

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
    key          = "envs/tools.tfstate"
    region       = "us-east-1"
    use_lockfile = true
  }
}

locals {
  env    = "tools"
  cidr   = "10.30.0.0/16"
  region = "us-east-1"
  # The ingress on the Mac: 127.0.0.1:8100 (HTTP; tools 81xx, dev 82xx,
  # prod 83xx).
  ingress_port = 8100
}

provider "aws" {
  region = local.region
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
  api_port           = 6441
}

module "nodegroups" {
  source       = "../../modules/nodegroups"
  cluster_name = module.eks.name
  subnet_ids   = module.network.private_subnet_ids
  node_groups = {
    system = {
      instance_types = ["t4g.large"]
      min_size       = 1
      max_size       = 1
      desired_size   = 1
      labels         = { role = "system" }
      ports          = "${local.ingress_port}:30080/tcp"
    }
    # The Linux build agent: Horde schedules builds here, the cluster
    # autoscaler adds the node when an agent pod is pending and removes it
    # when idle.
    build = {
      instance_types = ["c7g.4xlarge"]
      min_size       = 0
      max_size       = 1
      desired_size   = 0
      memory         = "12Gi"
      labels         = { role = "build" }
      taints         = [{ key = "dedicated", value = "build", effect = "NO_SCHEDULE" }]
      autoscaled     = true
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
  # Horde's state and its cache.
  docdb               = { instance_class = "db.t4g.medium" }
  cache               = {}
  skip_final_snapshot = false
}

module "ingress" {
  source        = "../../modules/ingress"
  node_selector = { role = "system" }
  depends_on    = [module.nodegroups]
}

module "external_secrets" {
  source           = "../../modules/external-secrets"
  cluster_name     = module.eks.name
  parameter_prefix = "/${local.env}/"
  region           = local.region
  depends_on       = [module.addons]
}

module "observability" {
  source       = "../../modules/observability"
  cluster_name = module.eks.name
  depends_on   = [module.nodegroups]
}

# The Linux agent's workspace: an engine checkout and its intermediates,
# kept when the build node scales to zero and when the agent is
# reinstalled.
resource "helm_release" "agent_workspace" {
  name             = "agent-workspace"
  chart            = "${path.module}/charts/agent-workspace"
  namespace        = "horde"
  create_namespace = true
  # The claim binds when the agent's pod first uses it (gp3-retain waits
  # for its first consumer), so there is nothing to wait for.
  wait       = false
  depends_on = [module.addons]
}

# Private names: *.tools.cottoncloud.internal answers 127.0.0.1, where the Mac
# reaches the ingress (on Cotton Cloud, through `cotton resolver`). The
# Host header picks the service.
resource "aws_route53_zone" "internal" {
  name = "tools.cottoncloud.internal"
  vpc {
    vpc_id = module.network.vpc_id
  }
}

resource "aws_route53_record" "wildcard" {
  zone_id = aws_route53_zone.internal.zone_id
  name    = "*.tools.cottoncloud.internal"
  type    = "A"
  ttl     = 300
  records = ["127.0.0.1"]
}

# Horde's database credentials, for External Secrets.
resource "aws_ssm_parameter" "horde_docdb" {
  name = "/${local.env}/horde/docdb"
  type = "SecureString"
  value = jsonencode({
    host     = module.data.docdb.address
    port     = module.data.docdb.port
    username = module.data.docdb.username
    password = module.data.docdb.password
  })
}

output "cluster_name" {
  value = module.eks.name
}

output "cluster_endpoint" {
  value = module.eks.endpoint
}

output "vpc_id" {
  value = module.network.vpc_id
}

output "zone_id" {
  value = aws_route53_zone.internal.zone_id
}

output "cache" {
  value = module.data.cache
}

output "docdb" {
  value     = module.data.docdb
  sensitive = true
}
