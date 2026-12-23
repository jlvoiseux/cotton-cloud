# Two VPCs from the platform network module, and the IAM roles
# an EKS cluster needs.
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
    tags = { project = "city-of-stars", managed-by = "opentofu" }
  }
}

module "dev" {
  source = "../../../../platform/modules/network"
  name   = "e2e-dev"
  cidr   = "10.10.0.0/16"
}

module "prod" {
  source = "../../../../platform/modules/network"
  name   = "e2e-prod"
  cidr   = "10.20.0.0/16"
}

# Closes the group every VPC comes with, which the provider takes over.
resource "aws_default_security_group" "dev" {
  vpc_id = module.dev.vpc_id
  tags   = { Name = "e2e-dev-closed" }
}

data "aws_iam_policy_document" "eks_assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["eks.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "cluster" {
  name               = "e2e-cluster"
  assume_role_policy = data.aws_iam_policy_document.eks_assume.json
}

resource "aws_iam_role_policy_attachment" "cluster" {
  role       = aws_iam_role.cluster.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonEKSClusterPolicy"
}

output "dev_vpc_id" {
  value = module.dev.vpc_id
}

output "prod_vpc_id" {
  value = module.prod.vpc_id
}
