# Agones, installed with Helm into the cluster the helm provider points at.
#
# Game servers take host ports from port_range, which must match the
# udp_ports of the node group they run on. On Cotton Cloud each node of that
# group publishes the range to the Mac at an offset: a game server on port p
# of a node labelled cotton.cloud/host-port-offset=o answers on
# 127.0.0.1:(p + o).
#
# Sized for a laptop: one replica of each component, no ping service, and an
# allocator reached inside the cluster only.

terraform {
  required_providers {
    helm = {
      source  = "hashicorp/helm"
      version = "~> 3.0"
    }
  }
}

variable "chart_version" {
  description = "Agones release. 1.61 supports Kubernetes 1.34 to 1.36."
  type        = string
  default     = "1.61.0"
}

variable "port_range" {
  description = "Host ports for game servers: the udp_ports of their node group."
  type = object({
    min = number
    max = number
  })
}

variable "gameserver_namespaces" {
  type    = list(string)
  default = ["default"]
}

resource "helm_release" "agones" {
  name             = "agones"
  repository       = "https://agones.dev/chart/stable"
  chart            = "agones"
  version          = var.chart_version
  namespace        = "agones-system"
  create_namespace = true
  wait             = true
  timeout          = 600

  values = [yamlencode({
    agones = {
      ping       = { install = false }
      controller = { replicas = 1 }
      extensions = { replicas = 1 }
      allocator = {
        replicas = 1
        service  = { serviceType = "ClusterIP" }
      }
    }
    gameservers = {
      namespaces = var.gameserver_namespaces
      minPort    = var.port_range.min
      maxPort    = var.port_range.max
    }
  })]
}

output "version" {
  value = helm_release.agones.version
}
