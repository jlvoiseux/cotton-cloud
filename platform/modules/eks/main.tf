# An EKS cluster with its IAM role. Node groups are a separate module, so a
# cluster can carry several (system, build agents, game servers).

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "name" {
  type = string
}

variable "kubernetes_version" {
  type    = string
  default = "1.33"
}

variable "subnet_ids" {
  description = "Subnets for the control plane's network interfaces, in at least two zones."
  type        = list(string)
}

variable "api_port" {
  description = "Cotton Cloud: the Kubernetes API's fixed port on the Mac (cotton.cloud/api-port). Ignored by AWS."
  type        = number
  default     = null
}

variable "single_node" {
  description = "Cotton Cloud: let the control plane run workloads, so the cluster needs no system node group (cotton.cloud/single-node). Ignored by AWS."
  type        = bool
  default     = false
}

variable "k3s_disable" {
  description = "Cotton Cloud: more k3s components to turn off (metrics-server, network-policy). Ignored by AWS."
  type        = list(string)
  default     = []
}

variable "control_plane_log_types" {
  type    = list(string)
  default = ["api", "audit", "authenticator"]
}

data "aws_iam_policy_document" "assume" {
  statement {
    actions = ["sts:AssumeRole", "sts:TagSession"]
    principals {
      type        = "Service"
      identifiers = ["eks.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "cluster" {
  name               = "${var.name}-eks-cluster"
  assume_role_policy = data.aws_iam_policy_document.assume.json
}

resource "aws_iam_role_policy_attachment" "cluster" {
  role       = aws_iam_role.cluster.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonEKSClusterPolicy"
}

resource "aws_eks_cluster" "this" {
  name     = var.name
  version  = var.kubernetes_version
  role_arn = aws_iam_role.cluster.arn

  vpc_config {
    subnet_ids              = var.subnet_ids
    endpoint_private_access = true
    endpoint_public_access  = true
  }

  access_config {
    authentication_mode                         = "API"
    bootstrap_cluster_creator_admin_permissions = true
  }

  enabled_cluster_log_types = var.control_plane_log_types

  # Read by Cotton Cloud when the cluster is created.
  tags = merge(
    var.api_port == null ? {} : { "cotton.cloud/api-port" = tostring(var.api_port) },
    var.single_node ? { "cotton.cloud/single-node" = "true" } : {},
    length(var.k3s_disable) == 0 ? {} : { "cotton.cloud/k3s-disable" = join(",", var.k3s_disable) },
  )

  # The role must be able to manage the cluster before it exists, and until
  # it is gone.
  depends_on = [aws_iam_role_policy_attachment.cluster]
}

data "aws_eks_cluster_auth" "this" {
  name = aws_eks_cluster.this.name
}

output "name" {
  value = aws_eks_cluster.this.name
}

output "endpoint" {
  value = aws_eks_cluster.this.endpoint
}

output "security_group_id" {
  description = "The group EKS made for the control plane and every managed node."
  value       = aws_eks_cluster.this.vpc_config[0].cluster_security_group_id
}

output "certificate_authority" {
  description = "PEM of the cluster CA."
  value       = base64decode(aws_eks_cluster.this.certificate_authority[0].data)
}

output "token" {
  description = "Short-lived token for the Kubernetes and Helm providers."
  value       = data.aws_eks_cluster_auth.this.token
  sensitive   = true
}
