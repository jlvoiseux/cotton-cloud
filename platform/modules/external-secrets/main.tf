# External Secrets Operator, reading SSM Parameter Store with EKS Pod
# Identity: the operator's service account is associated with a role that
# may read parameters under var.parameter_prefix, and a ClusterSecretStore
# named "parameter-store" points at Parameter Store. Workloads then declare
# ExternalSecrets that copy parameters into Kubernetes Secrets.
#
# Needs the cluster's eks-pod-identity-agent add-on. On Cotton Cloud the
# pod identity webhook also points the operator at Cotton Cloud's API.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    helm = {
      source  = "hashicorp/helm"
      version = "~> 3.0"
    }
  }
}

variable "cluster_name" {
  type = string
}

variable "chart_version" {
  type    = string
  default = "2.15.0"
}

variable "parameter_prefix" {
  description = "Parameters the operator may read, e.g. /dev/ (with its trailing slash)."
  type        = string
}

variable "region" {
  type = string
}

locals {
  namespace       = "external-secrets"
  service_account = "external-secrets"
}

data "aws_caller_identity" "current" {}

data "aws_iam_policy_document" "assume" {
  statement {
    actions = ["sts:AssumeRole", "sts:TagSession"]
    principals {
      type        = "Service"
      identifiers = ["pods.eks.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "this" {
  name               = "${var.cluster_name}-external-secrets"
  assume_role_policy = data.aws_iam_policy_document.assume.json
}

data "aws_iam_policy_document" "read" {
  statement {
    actions = ["ssm:GetParameter", "ssm:GetParameters", "ssm:GetParametersByPath", "ssm:DescribeParameters"]
    resources = [
      "arn:aws:ssm:${var.region}:${data.aws_caller_identity.current.account_id}:parameter${trimsuffix(var.parameter_prefix, "/")}/*",
    ]
  }
}

resource "aws_iam_role_policy" "read" {
  name   = "read-parameters"
  role   = aws_iam_role.this.id
  policy = data.aws_iam_policy_document.read.json
}

resource "aws_eks_pod_identity_association" "this" {
  cluster_name    = var.cluster_name
  namespace       = local.namespace
  service_account = local.service_account
  role_arn        = aws_iam_role.this.arn
}

resource "helm_release" "operator" {
  name             = "external-secrets"
  repository       = "https://charts.external-secrets.io"
  chart            = "external-secrets"
  version          = var.chart_version
  namespace        = local.namespace
  create_namespace = true
  wait             = true

  values = [yamlencode({
    serviceAccount = { name = local.service_account }
    resources = {
      requests = { cpu = "10m", memory = "32Mi" }
      limits   = { memory = "128Mi" }
    }
    webhook        = { resources = { requests = { cpu = "10m", memory = "24Mi" }, limits = { memory = "96Mi" } } }
    certController = { resources = { requests = { cpu = "10m", memory = "24Mi" }, limits = { memory = "96Mi" } } }
  })]

  # Pods must start after the association exists to get credentials.
  depends_on = [aws_eks_pod_identity_association.this]
}

# The store, from a chart in this module: its CRD exists only once the
# operator is installed, which a kubernetes_manifest could not plan.
resource "helm_release" "store" {
  name      = "parameter-store"
  chart     = "${path.module}/store"
  namespace = local.namespace

  set = [{ name = "region", value = var.region }]

  depends_on = [helm_release.operator]
}

output "cluster_secret_store" {
  value = "parameter-store"
}
