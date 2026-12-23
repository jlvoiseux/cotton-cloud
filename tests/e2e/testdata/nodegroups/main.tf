# Node groups, scaling (by hand and by the cluster autoscaler), a UDP game
# server port reached from the Mac, the storage and pod identity add-ons.
terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.36"
    }
  }
}

provider "aws" {
  region = "us-east-1"
}

module "network" {
  source = "../../../../platform/modules/network"
  name   = "e2e"
  cidr   = "10.30.0.0/16"
}

# A VPC the cluster's pods must not reach.
module "other" {
  source = "../../../../platform/modules/network"
  name   = "e2e-other"
  cidr   = "10.31.0.0/16"
}

output "other_vpc_id" {
  value = module.other.vpc_id
}

module "eks" {
  source     = "../../../../platform/modules/eks"
  name       = "e2e"
  subnet_ids = module.network.private_subnet_ids
}

module "nodegroups" {
  source       = "../../../../platform/modules/nodegroups"
  cluster_name = module.eks.name
  subnet_ids   = module.network.private_subnet_ids
  node_groups = {
    system = {}
    game = {
      min_size      = 0
      max_size      = 2
      desired_size  = 1
      labels        = { role = "game" }
      taints        = [{ key = "role", value = "game", effect = "NO_SCHEDULE" }]
      udp_ports     = "7000-7009"
      udp_host_port = 17000
    }
    # Scaled from zero by the cluster autoscaler when a pod needs it.
    build = {
      min_size     = 0
      max_size     = 1
      desired_size = 0
      autoscaled   = true
      labels       = { role = "build" }
      taints       = [{ key = "dedicated", value = "build", effect = "NO_SCHEDULE" }]
    }
  }
}

module "addons" {
  source       = "../../../../platform/modules/addons"
  cluster_name = module.eks.name
  depends_on   = [module.nodegroups]
}

# Pod identity: pods of the pod-identity service account get the role's
# credentials.
resource "aws_iam_role" "pod" {
  name = "e2e-pod"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "pods.eks.amazonaws.com" }
      Action    = ["sts:AssumeRole", "sts:TagSession"]
    }]
  })
}

resource "aws_eks_pod_identity_association" "pod" {
  cluster_name    = module.eks.name
  namespace       = "default"
  service_account = "pod-identity"
  role_arn        = aws_iam_role.pod.arn
  depends_on      = [module.addons]
}

provider "kubernetes" {
  host                   = module.eks.endpoint
  cluster_ca_certificate = module.eks.certificate_authority
  token                  = module.eks.token
}

resource "kubernetes_service_account" "pod" {
  metadata {
    name = "pod-identity"
  }
  depends_on = [module.nodegroups]
}

# A UDP echo server on a host port of the game node, as an Agones game
# server would be.
resource "kubernetes_pod" "echo" {
  metadata {
    name = "udp-echo"
  }
  spec {
    node_selector = { role = "game" }
    toleration {
      key      = "role"
      operator = "Equal"
      value    = "game"
      effect   = "NoSchedule"
    }
    container {
      name  = "echo"
      image = "alpine/socat:1.8.0.3"
      args  = ["UDP-RECVFROM:7005,fork", "EXEC:cat"]
      port {
        container_port = 7005
        host_port      = 7005
        protocol       = "UDP"
      }
    }
  }
  depends_on = [module.nodegroups]
}
