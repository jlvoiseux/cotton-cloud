# Spikes

Checks run before building, to choose the pieces. Run on the target machine (Apple silicon, Docker Desktop 29.1, Docker VM with 8 GB and
12 CPUs, OpenTofu 1.11, AWS provider 6.x), December 2026.

## S3 backend: SeaweedFS

`chrislusf/seaweedfs` (`server -s3`) has an arm64 image and passed every check, so it is
the S3 store. Garage was not needed.

| Check | Result |
|---|---|
| `aws_s3_bucket` + `aws_s3_bucket_versioning` against the store directly | create, idempotent re-plan, destroy all clean |
| Tofu remote state (`backend "s3"`, path style) | works |
| S3-native locking (`use_lockfile = true`) | second apply fails with `412` and "Error acquiring the state lock" while the first holds it |
| Multipart upload (40 MiB through the AWS CLI) | works |
| Range read (`bytes=100-199`) | `ContentRange: bytes 100-199/41943040` |
| Idle memory | ~150 MiB |

Consequence: S3 is served by SeaweedFS, and Cotton Cloud only runs the container. (Later
superseded: Cotton Cloud now proxies S3 for bucket tags, see
[decisions.md](decisions.md).)

## k3d as a Go library

`github.com/k3d-io/k3d/v5` v5.9.0, used through `config.TransformSimpleToClusterConfig`
and `client.ClusterRun`, as the CLI does. It requires Go 1.26.

| Check | Result |
|---|---|
| Create a cluster on an existing Docker network (the VPC), no k3d load balancer | 25 s to Ready |
| Taint the server (`node-role.kubernetes.io/control-plane:NoSchedule`) so only node groups run pods, as on EKS | works |
| `client.NodeAddToCluster` with an agent node | 5 s to Ready |
| Agent node created with a UDP range (`17000-17010:7000-7010/udp`) | ports published by Docker |
| `client.NodeDelete` | removes the container, **but the Kubernetes Node object stays** (NotReady). The node group reconciler must delete it through the API |

`NodeAddToCluster` copies the spec of an existing node of the same role, or of the
server when there is none. Server-only flags (the webhook arguments) are copied too.
They must not reach agents, so agents always get their own `Args`, which replaces the
copied ones. The copied node's `Cmd` (read back from its container) also holds its
args, so agents get their own `Cmd` (`agent`) as well: found when adding node groups, when a
second agent inherited the first one's taint and kubelet refused the duplicate.

## Webhook token authentication on k3s

The server is started with
`--kube-apiserver-arg=authentication-token-webhook-config-file=...` and
`authentication-token-webhook-version=v1`. The file is a kubeconfig whose server is
`http://host.k3d.internal:<port>/...`. Plain HTTP works. A request with
`Authorization: Bearer k8s-aws-v1.<anything>` reached the webhook, and the
`kubernetes-admin` / `system:masters` identity it returned could list pods.

## UDP from the Mac to a pod

A pod with `hostPort: 7005/UDP` on the agent above, running a UDP echo server, answered
`nc -u 127.0.0.1 17005` from the Mac. Docker Desktop forwards published UDP ports. Agones
host ports take the same path.

Several nodes in one group cannot publish the same host ports. Node *i* of a group
publishes `hostStart + i*span`, mapped to the same container range. Node 0 maps 1:1.

## Networking

- A pod resolves the network alias of a container on the cluster's Docker network
  (`mydb.rds.cotton.internal` → the Postgres container) through CoreDNS. k3d's DNS fix
  is on by default.
- A container on another Docker network cannot resolve or reach it: VPCs are isolated.

## Images (arm64)

All pulled for `linux/arm64`: `rancher/k3s:v1.33.6-k3s1`, `postgres:17-alpine`,
`valkey/valkey:8-alpine`, `mongo:7`, `registry:2`, `prom/prometheus`, `grafana/loki`,
`prom/alertmanager`, `grafana/grafana`, `grafana/alloy`, `chrislusf/seaweedfs`.

## Memory footprint (idle, `docker stats`)

| Container | Memory |
|---|---|
| k3s server | ~690 MiB |
| k3s agent | ~90 MiB (before workloads) |
| Postgres | ~20 MiB |
| SeaweedFS | ~150 MiB |

Estimate for dev + prod (two servers, two or three agents each, one database of each
kind per VPC, the regional services): 3 to 4 GiB before workloads. That fits the 8 GB
Docker VM, but Agones and the build farm will need more. Raise the VM to 16 GB or more
before adding the build farm. The Mac has 48 GB.
