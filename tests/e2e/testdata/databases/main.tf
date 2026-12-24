# RDS for PostgreSQL (seeded from a fixture), ElastiCache and DocumentDB in a
# VPC, and a cluster in the same VPC. With restore_from, a second PostgreSQL
# starts from that snapshot, as dev does from a prod snapshot.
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
  node_groups  = { system = {} }
}

module "data" {
  source                   = "../../../../platform/modules/data-services"
  name                     = "e2e"
  subnet_ids               = module.network.private_subnet_ids
  client_security_group_id = module.eks.security_group_id
  postgres                 = { db_name = "game", seed = "fixture.sql" }
  cache                    = {}
  docdb                    = {}
}

variable "restore_from" {
  type    = string
  default = null
}

module "restored" {
  count                    = var.restore_from == null ? 0 : 1
  source                   = "../../../../platform/modules/data-services"
  name                     = "e2e-restored"
  subnet_ids               = module.network.private_subnet_ids
  client_security_group_id = module.eks.security_group_id
  postgres                 = { db_name = "game", snapshot_identifier = var.restore_from }
}

output "postgres" {
  value     = module.data.postgres
  sensitive = true
}

output "cache" {
  value = module.data.cache
}

output "docdb" {
  value     = module.data.docdb
  sensitive = true
}
