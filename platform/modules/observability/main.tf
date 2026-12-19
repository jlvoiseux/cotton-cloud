# Cluster observability: the amazon-cloudwatch-observability add-on.
#
# On Cotton Cloud the add-on installs Grafana Alloy and kube-state-metrics
# in the amazon-cloudwatch namespace. They ship node, container and
# kube-state metrics, metrics from pods annotated prometheus.io/scrape, and
# every pod's logs to the instance's Prometheus and Loki, labelled with the
# cluster name and the cluster's env tag. Its pods need a node group.
#
# On AWS the same add-on ships to CloudWatch Container Insights instead.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "cluster_name" {
  type = string
}

variable "addon_version" {
  description = "Add-on version; null takes the default for the cluster version."
  type        = string
  default     = null
}

resource "aws_eks_addon" "observability" {
  cluster_name                = var.cluster_name
  addon_name                  = "amazon-cloudwatch-observability"
  addon_version               = var.addon_version
  resolve_conflicts_on_create = "OVERWRITE"
  resolve_conflicts_on_update = "OVERWRITE"
}

output "addon_arn" {
  value = aws_eks_addon.observability.arn
}
