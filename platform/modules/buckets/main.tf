# S3 buckets with the account's defaults: public access blocked, SSE-S3
# encryption, and a lifecycle that aborts stale multipart uploads and,
# when expire_days is set, expires objects.
#
# On Cotton Cloud lifecycle rules are applied (hourly); the access block
# and encryption are records.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "buckets" {
  description = "Buckets by name, with an optional expiry in days and prefix it applies to."
  type = map(object({
    expire_days   = optional(number)
    expire_prefix = optional(string, "")
    force_destroy = optional(bool, false)
  }))
}

resource "aws_s3_bucket" "this" {
  for_each = var.buckets

  bucket        = each.key
  force_destroy = each.value.force_destroy
}

resource "aws_s3_bucket_public_access_block" "this" {
  for_each = aws_s3_bucket.this

  bucket                  = each.value.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "this" {
  for_each = aws_s3_bucket.this

  bucket = each.value.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_lifecycle_configuration" "this" {
  for_each = aws_s3_bucket.this

  bucket = each.value.id

  rule {
    id     = "abort-incomplete-uploads"
    status = "Enabled"
    filter {}
    abort_incomplete_multipart_upload {
      days_after_initiation = 7
    }
  }

  dynamic "rule" {
    for_each = var.buckets[each.key].expire_days == null ? [] : [var.buckets[each.key]]
    content {
      id     = "expire"
      status = "Enabled"
      filter {
        prefix = rule.value.expire_prefix
      }
      expiration {
        days = rule.value.expire_days
      }
    }
  }
}

output "bucket_arns" {
  value = { for name, b in aws_s3_bucket.this : name => b.arn }
}
