# EKS add-ons every cluster gets once it has somewhere to run them:
# aws-ebs-csi-driver (volumes: gp3, gp3-retain and, on Cotton Cloud, st1
# on a Mac folder) and eks-pod-identity-agent (pod credentials).
#
# Apply after the node groups (depends_on), or after the cluster for a
# single-node Cotton Cloud cluster. On AWS the EBS CSI driver also needs
# a role with AmazonEBSCSIDriverPolicy, through a pod identity association
# for its ebs-csi-controller-sa service account.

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

variable "addons" {
  type    = set(string)
  default = ["aws-ebs-csi-driver", "eks-pod-identity-agent"]
}

resource "aws_eks_addon" "this" {
  for_each = var.addons

  cluster_name                = var.cluster_name
  addon_name                  = each.key
  resolve_conflicts_on_create = "OVERWRITE"
  resolve_conflicts_on_update = "OVERWRITE"
}

output "addons" {
  value = { for name, a in aws_eks_addon.this : name => a.arn }
}
