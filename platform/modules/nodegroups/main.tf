# Managed node groups for an EKS cluster, sharing one node IAM role.
#
# On Cotton Cloud each node is a k3d agent. A group that runs game servers
# sets udp_ports (Agones's port range): every node publishes it to the Mac,
# node i at udp_host_port + i * (size of the range). The host ranges of all
# groups, up to their max_size, must not overlap.
#
# `ports` publishes fixed ports from node 0 of the group on the Mac's
# 127.0.0.1 ("HOST:NODEPORT/tcp" separated by spaces): Perforce, Horde,
# the ingress. kube-proxy forwards a Service's nodePort from node 0 to its
# pods wherever they run.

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

variable "subnet_ids" {
  type = list(string)
}

variable "node_groups" {
  type = map(object({
    instance_types = optional(list(string), ["t3.medium"])
    min_size       = optional(number, 1)
    max_size       = optional(number, 2)
    desired_size   = optional(number, 1)
    labels         = optional(map(string), {})
    taints = optional(list(object({
      key    = string
      value  = optional(string)
      effect = string
    })), [])
    udp_ports     = optional(string)
    udp_host_port = optional(number)
    ports         = optional(string)
    # Cotton Cloud's AWS-memory scale is applied to the instance type;
    # memory overrides it ("6Gi"), as a tag.
    memory = optional(string)
    # AL2023_ARM_64_STANDARD (Graviton) by default; AL2023_x86_64_STANDARD
    # for amd64 nodes (Rosetta on a Mac).
    ami_type = optional(string, "AL2023_ARM_64_STANDARD")
    # The cluster autoscaler owns desired_size once it runs.
    autoscaled = optional(bool, false)
  }))
}

data "aws_iam_policy_document" "assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["ec2.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "node" {
  name               = "${var.cluster_name}-eks-node"
  assume_role_policy = data.aws_iam_policy_document.assume.json
}

resource "aws_iam_role_policy_attachment" "node" {
  for_each = toset([
    "arn:aws:iam::aws:policy/AmazonEKSWorkerNodePolicy",
    "arn:aws:iam::aws:policy/AmazonEKS_CNI_Policy",
    "arn:aws:iam::aws:policy/AmazonEC2ContainerRegistryReadOnly",
  ])
  role       = aws_iam_role.node.name
  policy_arn = each.value
}

resource "aws_eks_node_group" "this" {
  for_each = var.node_groups

  cluster_name    = var.cluster_name
  node_group_name = each.key
  node_role_arn   = aws_iam_role.node.arn
  subnet_ids      = var.subnet_ids
  instance_types  = each.value.instance_types
  ami_type        = each.value.ami_type
  labels          = each.value.labels

  scaling_config {
    min_size     = each.value.min_size
    max_size     = each.value.max_size
    desired_size = each.value.desired_size
  }

  update_config {
    max_unavailable = 1
  }

  dynamic "taint" {
    for_each = each.value.taints
    content {
      key    = taint.value.key
      value  = taint.value.value
      effect = taint.value.effect
    }
  }

  tags = merge(
    each.value.udp_ports == null ? {} : { "cotton.cloud/udp-ports" = each.value.udp_ports },
    each.value.udp_host_port == null ? {} : { "cotton.cloud/udp-host-port" = tostring(each.value.udp_host_port) },
    each.value.ports == null ? {} : { "cotton.cloud/ports" = each.value.ports },
    each.value.memory == null ? {} : { "cotton.cloud/memory" = each.value.memory },
    each.value.autoscaled ? {
      "k8s.io/cluster-autoscaler/enabled"             = "true"
      "k8s.io/cluster-autoscaler/${var.cluster_name}" = "owned"
    } : {},
  )

  # The cluster autoscaler (and the console) change desired_size; a plan
  # must not undo them.
  lifecycle {
    ignore_changes = [scaling_config[0].desired_size]
  }

  # Nodes need their role's policies to join, and to leave cleanly.
  depends_on = [aws_iam_role_policy_attachment.node]
}

output "node_role_arn" {
  value = aws_iam_role.node.arn
}

output "names" {
  value = { for k, ng in aws_eks_node_group.this : k => ng.node_group_name }
}
