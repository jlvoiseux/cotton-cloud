# Milestone 5: node groups, scaling, and a UDP game server port reached from
# the Mac.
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

variable "game_size" {
  type    = number
  default = 1
}

module "network" {
  source       = "../../../../platform/modules/network"
  name         = "e2e"
  cidr         = "10.30.0.0/16"
  cluster_name = "e2e"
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
      desired_size  = var.game_size
      labels        = { role = "game" }
      taints        = [{ key = "role", value = "game", effect = "NO_SCHEDULE" }]
      udp_ports     = "7000-7009"
      udp_host_port = 17000
    }
  }
}

provider "kubernetes" {
  host                   = module.eks.endpoint
  cluster_ca_certificate = module.eks.certificate_authority
  token                  = module.eks.token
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
