# Milestone 4: an EKS cluster, and the Kubernetes provider authenticating to
# it with an EKS token.
terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.36"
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

provider "kubernetes" {
  host                   = module.eks.endpoint
  cluster_ca_certificate = module.eks.certificate_authority
  token                  = module.eks.token
}

resource "kubernetes_namespace" "smoke" {
  metadata {
    name = "smoke"
  }
}

output "endpoint" {
  value = module.eks.endpoint
}
