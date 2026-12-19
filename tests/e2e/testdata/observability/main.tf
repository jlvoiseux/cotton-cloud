# Milestone 8: a cluster with the observability add-on, and a database
# whose exporter the regional Prometheus scrapes.
terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region = "us-east-1"
  default_tags {
    tags = { env = "e2e" }
  }
}

module "network" {
  source       = "../../../../platform/modules/network"
  name         = "e2e"
  cidr         = "10.30.0.0/16"
  cluster_name = "e2e"
}

module "eks" {
  source     = "../../../../platform/modules/eks"
  name       = "e2e"
  subnet_ids = module.network.private_subnet_ids
}

module "nodegroups" {
  source       = "../../../../platform/modules/nodegroups"
  cluster_name = module.eks.name
  subnet_ids   = module.network.private_subnet_ids
  node_groups  = { system = {} }
}

module "observability" {
  source       = "../../../../platform/modules/observability"
  cluster_name = module.eks.name
  depends_on   = [module.nodegroups]
}

module "data" {
  source     = "../../../../platform/modules/data-services"
  name       = "e2e"
  subnet_ids = module.network.private_subnet_ids
  postgres   = { db_name = "game" }
}
