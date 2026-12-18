# Bootstrap: the bucket that holds every other stack's state.
#
# Applied once per account with local state, as on AWS. Run against Cotton
# Cloud with its endpoints exported: eval "$(cotton env)".

terraform {
  required_version = ">= 1.10"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "region" {
  type    = string
  default = "us-east-1"
}

variable "state_bucket" {
  type    = string
  default = "city-of-stars-tfstate"
}

variable "force_destroy" {
  description = "Let destroy empty the state bucket. Only for throwaway accounts."
  type        = bool
  default     = false
}

variable "s3_use_path_style" {
  description = "Path-style S3 addressing, for S3-compatible stores such as Cotton Cloud's."
  type        = bool
  default     = false
}

provider "aws" {
  region            = var.region
  s3_use_path_style = var.s3_use_path_style
  default_tags {
    tags = {
      project    = "city-of-stars"
      managed-by = "opentofu"
      stack      = "bootstrap"
    }
  }
}

resource "aws_s3_bucket" "state" {
  bucket        = var.state_bucket
  force_destroy = var.force_destroy
}

resource "aws_s3_bucket_versioning" "state" {
  bucket = aws_s3_bucket.state.id
  versioning_configuration {
    status = "Enabled"
  }
}

output "state_bucket" {
  value = aws_s3_bucket.state.id
}
