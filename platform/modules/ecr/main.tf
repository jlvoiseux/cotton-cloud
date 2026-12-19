# ECR repositories with immutable tags, scanning on push and a lifecycle
# policy that keeps the last N images.
#
# On Cotton Cloud repository URLs are 127.0.0.1:<registry port>/<name>: push
# there from the Mac, and use the same URL in pod specs (every cluster
# pulls it through a mirror). Lifecycle policies are applied and the
# registry garbage-collected; scanning is recorded.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "repositories" {
  type = set(string)
}

variable "keep_images" {
  description = "Images kept per repository by the lifecycle policy."
  type        = number
  default     = 30
}

variable "force_delete" {
  description = "Delete repositories that still hold images (for throwaway environments)."
  type        = bool
  default     = false
}

resource "aws_ecr_repository" "this" {
  for_each = var.repositories

  name                 = each.value
  image_tag_mutability = "IMMUTABLE"
  force_delete         = var.force_delete

  image_scanning_configuration {
    scan_on_push = true
  }
}

resource "aws_ecr_lifecycle_policy" "this" {
  for_each = aws_ecr_repository.this

  repository = each.value.name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      description  = "Keep the last ${var.keep_images} images"
      selection = {
        tagStatus   = "any"
        countType   = "imageCountMoreThan"
        countNumber = var.keep_images
      }
      action = { type = "expire" }
    }]
  })
}

output "repository_urls" {
  value = { for k, r in aws_ecr_repository.this : k => r.repository_url }
}
