# One Traefik ingress controller per cluster, installed with Helm into the
# cluster the helm provider points at.
#
# On Cotton Cloud there are no load balancers: Traefik's Service is a
# NodePort, and the node group that carries the edge publishes the node
# ports on the Mac with the cotton.cloud/ports tag (the nodegroups module's
# `ports`), e.g. "8080:30080/tcp 8443:30443/tcp". Ingresses then answer on
# 127.0.0.1:8080. On AWS, set service_type to LoadBalancer.
#
# The cluster's own k3s Traefik is turned off (cotton.cloud/k3s-disable
# defaults), so this release is the only ingress controller.

terraform {
  required_providers {
    helm = {
      source  = "hashicorp/helm"
      version = "~> 3.0"
    }
  }
}

variable "chart_version" {
  type    = string
  default = "39.0.9"
}

variable "service_type" {
  description = "NodePort on Cotton Cloud, LoadBalancer on AWS."
  type        = string
  default     = "NodePort"
}

variable "node_ports" {
  description = "Node ports of the web and websecure entry points (NodePort only)."
  type = object({
    web       = number
    websecure = number
  })
  default = { web = 30080, websecure = 30443 }
}

variable "node_selector" {
  description = "Where Traefik runs, e.g. the system node group."
  type        = map(string)
  default     = {}
}

resource "helm_release" "traefik" {
  name             = "traefik"
  repository       = "https://traefik.github.io/charts"
  chart            = "traefik"
  version          = var.chart_version
  namespace        = "traefik"
  create_namespace = true
  wait             = true

  values = [yamlencode({
    deployment   = { replicas = 1 }
    nodeSelector = var.node_selector
    ingressClass = { enabled = true, isDefaultClass = true }
    service      = { type = var.service_type }
    ports = {
      web       = var.service_type == "NodePort" ? { nodePort = var.node_ports.web } : {}
      websecure = var.service_type == "NodePort" ? { nodePort = var.node_ports.websecure } : {}
    }
    resources = {
      requests = { cpu = "50m", memory = "64Mi" }
      limits   = { memory = "192Mi" }
    }
  })]
}

output "ingress_class" {
  value = "traefik"
}
