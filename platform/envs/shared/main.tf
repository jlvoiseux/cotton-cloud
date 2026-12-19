# Account-wide resources shared by every environment.

terraform {
  required_version = ">= 1.10"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
  backend "s3" {
    bucket       = "city-of-stars-tfstate"
    key          = "envs/shared.tfstate"
    region       = "us-east-1"
    use_lockfile = true
  }
}

provider "aws" {
  region = "us-east-1"
  default_tags {
    tags = {
      project    = "city-of-stars"
      managed-by = "opentofu"
      stack      = "shared"
    }
  }
}

module "ecr" {
  source = "../../modules/ecr"
  repositories = [
    "game-server",
    "game-backend",
    "horde-server",
    "horde-agent",
    "zen-server",
    "build-tools",
  ]
}

module "buckets" {
  source = "../../modules/buckets"
  buckets = {
    # Nightly backups: Perforce checkpoints and journals, database dumps.
    "cos-backups" = { expire_days = 30 }
    # Horde's artifacts and logs.
    "cos-horde-storage" = {}
    # Build outputs handed between steps and to test gates.
    "cos-build-artifacts" = { expire_days = 14 }
  }
}

output "repository_urls" {
  value = module.ecr.repository_urls
}

output "bucket_arns" {
  value = module.buckets.bucket_arns
}
