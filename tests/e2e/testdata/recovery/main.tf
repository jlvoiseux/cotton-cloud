# Recovery tests: a cluster with two node groups and a database.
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
    tags = { env = "recovery" }
  }
}

module "network" {
  source = "../../../../platform/modules/network"
  name   = "e2e"
  cidr   = "10.30.0.0/16"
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
  node_groups = {
    system = {}
    game   = {}
  }
}

module "data" {
  source                   = "../../../../platform/modules/data-services"
  name                     = "e2e"
  subnet_ids               = module.network.private_subnet_ids
  client_security_group_id = module.eks.security_group_id
  postgres                 = { db_name = "game" }
}
