# Milestone 6: an ECR repository, and a cluster that pulls from it.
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

module "ecr" {
  source       = "../../../../platform/modules/ecr"
  repositories = ["e2e/echo"]
  force_delete = true
}

output "repository_url" {
  value = module.ecr.repository_urls["e2e/echo"]
}
