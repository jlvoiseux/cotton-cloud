# Decisions

Why Cotton Cloud works the way it does, and what it leaves out.

## S3: a pass-through proxy in front of the store, for the Mac only

S3 was first served from the store directly. Once STS works, the AWS provider knows the
account ID and handles bucket tags through S3 Control: it passes the initial tags to
`CreateBucket` and reads them back with `ListTagsForResource`. SeaweedFS keeps neither, so
every bucket showed drift on re-plan.

Cotton Cloud now serves S3 Control's tagging operations as records, and clients on the
Mac reach S3 through a thin proxy (`internal/s3proxy`) that streams every request to the
store untouched. The proxy only watches `CreateBucket` (to record its tags) and
`DeleteBucket` (to drop them). Pods and containers on VPC networks still talk to the store
directly at `s3.cotton.internal:8333`. The data plane is still delegated.

## Endpoints come from the environment

`eval "$(cotton env)"` exports `AWS_ENDPOINT_URL` (Cotton Cloud) and
`AWS_ENDPOINT_URL_S3` (the proxy). The AWS provider, the S3 backend, the AWS CLI and the
SDKs all honor them, so the OpenTofu code has no Cotton-specific endpoint blocks. The only
setting it needs is path-style S3 addressing (`s3_use_path_style`, and
`-backend-config=use_path_style=true` at init). The API endpoint uses `localhost`, not
`127.0.0.1`: S3 Control prefixes the host with the account ID, and
`123456789012.localhost` resolves where an IP address cannot.

## Instances

Every Docker object carries `cotton.cloud/instance=<name>` and is named after the
instance (`cotton-s3`). A test instance (`cottone2e`) runs next to a developer's without
touching it, and `cotton reset` only removes its own instance's objects. Volumes that
Docker creates when a container mounts them carry no labels, so `reset -purge` finds
them by name: no instance may be named after another one plus a dash (`cotton` and
`cotton-ci`).

## EKS: tokens, versions, the control plane

- **Tokens.** Every k3s API server is started with a webhook token authenticator (a
  kubeconfig written into the server node) that calls `/_cotton/eks/authenticate` on
  the host through `host.k3d.internal`. Cotton Cloud checks that the token is a well-formed
  `aws_eks_cluster_auth` token (a presigned `GetCallerIdentity` URL that signs the
  `x-k8s-aws-id` header) and maps it to `kubernetes-admin` in `system:masters`. Access
  entries and IAM are not modelled: every caller is a cluster admin.
- **Versions.** EKS versions 1.31 to 1.34 map to pinned k3s images
  (`model.K3sImages`). Any other version is refused. Node groups run the cluster's
  version: a different one, and version upgrades, are not implemented.
- **Control plane.** The k3s server is tainted `node-role.kubernetes.io/control-plane:NoSchedule`
  and Traefik is disabled, so, as on EKS, pods run only on node groups and there is no
  ingress controller until one is installed.

## Node groups: k3d agents, UDP ranges from tags

- Node *i* of a group is the k3d agent `<instance>-<cluster>-<group>-<i>` (also the
  Kubernetes node name). Scaling keeps nodes 0 to desired-1: scaling down removes the
  highest indices and deletes their Node objects, which k3s would otherwise keep.
- Agents carry `eks.amazonaws.com/nodegroup` and `eks.amazonaws.com/capacityType`, plus the
  group's labels and taints. Labels and taints are fixed when a node registers, so
  changing them on a group is not implemented: replace the group.
- Ports are fixed when a node is created, so a group's UDP range is part of its
  configuration. It comes from tags read at creation: `cotton.cloud/udp-ports`
  (`7000-7099`, Agones's port range) and optionally `cotton.cloud/udp-host-port` (the first
  host port, default the start of the range). Node *i* publishes the range at
  `udp-host-port + i*size` on the Mac's 127.0.0.1, and carries the label
  `cotton.cloud/host-port-offset`. Tags rather than node labels, so Kubernetes never sees
  the setting. Groups whose host ranges, at their max size, could overlap are refused
  when created or rescaled.
- Instance types, AMI types and disk sizes are recorded, not enforced.

## ECR: one registry, named by its address on the Mac

- Repositories are records; images live in one regional `registry:2` container
  (`registry.cotton.internal:5000` on every VPC network, port 4568 on the Mac). Cotton
  Cloud reads and deletes images through the registry's API for `DescribeImages`,
  `ListImages`, `BatchDeleteImage` and forced deletes; blobs stay until the registry's
  garbage collection runs.
- `repositoryUri` is `127.0.0.1:4568/<name>`, not the AWS hostname, so the same
  reference works for `docker push` on the Mac and in pod specs. Not `localhost`:
  Docker resolves it to `::1`, where the port is not published. Docker treats
  127.0.0.0/8 as an insecure registry, so no TLS is needed.
- Every cluster is created with a registries.yaml that mirrors both
  `127.0.0.1:4568` and `<account>.dkr.ecr.<region>.amazonaws.com` to the registry on its
  VPC network; clusters wait for the registry before they are created. The port must
  stay fixed: a cluster keeps the mirror it was created with. On Docker Desktop a
  randomly published port has another number inside the VM, where `docker push` runs,
  so the e2e tests pick a free port instead of 0.
- The registry has no authentication: `GetAuthorizationToken` returns a token any
  `docker login` accepts. Lifecycle and repository policies are kept, not applied.

## Managed databases: one container each, on the VPC network

- RDS for PostgreSQL instances, DocumentDB clusters and ElastiCache replication groups
  each run one container (`postgres:<major>-alpine`, `mongo:7`, `valkey/valkey`) on their
  subnet group's VPC network, with a named volume that is deleted with the database.
  Postgres 14 to 17 are supported; every DocumentDB version runs on MongoDB 7; Redis OSS
  6 and 7 run on Valkey 7.2, Valkey 7 and 8 on themselves. A database is available once
  its engine answers a check run inside the container (`pg_isready`, `mongosh`,
  `valkey-cli ping`); a TCP probe from the Mac would not do, as Docker Desktop accepts
  connections on published ports before the container listens.
- Endpoints are `<id>.rds|docdb|cache.cotton.internal` on the engine's port, aliases on
  the VPC network, so pods use what AWS reports. The Mac reaches each database at a port
  published on 127.0.0.1, listed by `cotton endpoints`.
- DocumentDB instances and ElastiCache replicas are records served by their cluster's or
  group's single container: reader endpoints equal writer endpoints, and failover,
  Multi-AZ and storage settings are recorded only. Aurora, MySQL, cluster-mode Redis,
  in-transit encryption, Secrets Manager passwords and final snapshots are not
  implemented: delete with `skip_final_snapshot`.

## Observability: one regional stack, a collector per cluster

- Each instance runs Prometheus, Loki, Alertmanager and Grafana as regional services
  (`-observability=false` turns them off and removes them). Their configuration is
  generated under the data dir at start; its hash is passed to the containers, so a new
  configuration recreates them. Data lives in named volumes and survives restarts.
- Grafana is published on the Mac (port 4569) with anonymous admin and no login: this
  is a local console. Prometheus, Loki and Alertmanager get free ports, listed by
  `cotton endpoints`; on VPC networks they are `<name>.cotton.internal`.
- Prometheus scrapes Cotton Cloud's own `/_cotton/metrics`, SeaweedFS, the registry,
  the stack, and one exporter container beside every database. Exporter targets come
  from a file Cotton rewrites from the store every few seconds.
- The `amazon-cloudwatch-observability` add-on installs Grafana Alloy and
  kube-state-metrics in the cluster. Alloy scrapes kubelet and cAdvisor through the API
  server proxy and pods annotated `prometheus.io/scrape`, tails every pod's logs, and
  pushes both with `cluster` and `env` labels. `env` comes from the cluster's `env` or
  `Environment` tag, so `default_tags` set it. The add-on is active once both
  deployments have a ready pod, so it needs a node group. Other add-ons that k3s already
  provides (CoreDNS, kube-proxy, VPC CNI, pod identity, metrics-server) are records.
- Alert rules cover the platform (a scrape target down, a database down, reconcile
  errors). Alertmanager has no receivers: alerts are visible in Grafana and the console,
  not sent. CloudWatch APIs (metrics, logs, alarms) are not served; dashboards and
  alerts are Grafana and Prometheus configuration.

## Environments: bootstrap, shared, dev and prod

- `platform/bootstrap` (local state) creates the state bucket. `platform/envs/shared`
  holds what every environment uses (ECR repositories). `platform/envs/dev` and
  `platform/envs/prod` each compose the modules directly: VPC, cluster, a `system` and
  a `gameservers` node group, Postgres and Valkey, the observability add-on and Agones.
  They differ only in their `locals`: CIDR, sizes and the UDP host range.
- State lives in the bucket with S3-native locking (`use_lockfile`). On Cotton Cloud,
  `init` takes `-backend-config=use_path_style=true`; nothing else is Cotton-specific.
- `default_tags` set `env`, which becomes the `env` label of every metric and log and
  groups the console's overview, and `managed-by = "opentofu"`, which the console
  reads as "changes here are drift".
- Agones 1.61 is the newest release that supports Kubernetes 1.34, the newest k3s image
  Cotton Cloud serves, so the environments run 1.34. It is sized for a laptop: one
  replica per component, no ping service, the allocator reached inside the cluster
  only. Its port range (7000-7099) is the `gameservers` group's `udp_ports`. A game
  server on port `p` of a node labelled `cotton.cloud/host-port-offset=o` answers on
  `127.0.0.1:(p+o)`: dev publishes 17000-17199, prod 18000-18299.
- Both environments, the stack and the databases fit in a 7.7 GiB Docker VM when idle.

## Restarts and break-it findings

- **Ports must not move.** Clusters call the token webhook on the API port they were
  created with, so a restart must keep it. The defaults are fixed (4566-4570); tests
  that restart pin the ports they were given.
- **Killed during a cluster create.** k3d's helper container survives without a server
  node. k3d still reports a cluster, which cannot start. Such a cluster is now
  `Incomplete`: the reconciler deletes and recreates it, and `reset` finds it by name,
  since k3d's helpers do not carry our labels.
- **Restarting Docker** is not automated: it would stop everything on the Mac. The test
  stops every container of the instance instead, which is what the reconcilers see
  after a Docker restart; the resync starts them again.
- A database container stopped or a node container deleted by hand comes back within
  one resync (30 s).
- **A deleted node must be forgotten.** k3s refuses an agent that registers under a
  name it already knows unless it brings the same password. Before re-adding a node,
  and when removing one, the reconciler deletes its Node object and its
  `<node>.node-password.k3s` secret.
- **Database ports are pinned.** Docker gives a port published as `0` a new number on
  every restart of the container, which would move the address Tofu read. The
  reconciler picks a free port once, keeps it in the status and publishes it
  explicitly.
- **Starting after a full stop.** k3d's DNS fix needs the host gateway address, which
  `k3d cluster start` gathers through a helper container. The library call does not, so
  Cotton gathers it before starting a cluster or a node.

## Stopping and starting environments

- `cotton stop ENV` (or the overview page) records the environment as stopped in the
  store, like stopping EC2 instances. Clusters (`k3d cluster stop`) and databases stop
  with their volumes; node groups and add-ons follow their cluster. `cotton start ENV`
  clears the flag and the next pass starts them.
- The AWS API keeps reporting them as they were (`ACTIVE`, `available`), so a plan
  against a stopped environment is clean. RDS could say `stopped`, but Tofu's waiters
  would then fail any change.
- Changes to a stopped environment are reported done at once and applied on start
  (a node group scaled while stopped scales when it starts). A cluster or database
  created in a stopped environment is created, so the API has an endpoint to report,
  then stopped. Providers that talk to a stopped cluster (Kubernetes, Helm) cannot
  work: start the environment before applying.
- Events record who stopped what (`Stopped`, `Started`).

## Console

- One web app on its own port (4570), served by the binary: Go templates and htmx
  (vendored: htmx 2.0.11 and htmx-ext-sse 2.2.4, minified), no build step, no
  authentication. The servers refuse cross-site writes and foreign Host names instead.
- **Same path as Tofu.** Pages read the store; actions call the AWS API through the
  SDK, as the provider does (`UpdateNodegroupConfig` to scale, `PutObject` to upload),
  so the API's validation and the reconcilers apply unchanged. API errors come back as
  a message on the page.
- **Live.** `GET /live` sends a server-sent event on any store change, status included;
  pages re-fetch their live region on it, at most once a second. Forms keep what
  is being typed.
- **Events.** The store keeps a history per object: changes of desired state (Created,
  Updated, DeleteRequested, Deleted), written by the store, and what the reconcilers
  made of them (Converged, ReconcileError, FinalizeError), written by the manager. A
  repeated error bumps a count instead of adding a row. The last 5000 are kept.
- **Drift.** A resource whose `managed-by` tag (any spelling) names OpenTofu or
  Terraform shows a badge, and actions on it ask for confirmation.
- **Charts** on the database and CloudWatch pages are drawn by the console as SVG from
  Prometheus range queries. Grafana links remain for deep dives.
- **Usage** samples `docker stats` for the instance's containers and groups them by
  cluster, database and regional services.
- **Kubeconfig** downloads are what `aws eks update-kubeconfig` writes: `aws eks
  get-token` against Cotton Cloud's API. Open them in kubectl, k9s or the Headlamp
  desktop app. A per-cluster Headlamp add-on is not implemented.

## Not modelled

Egress routing (route tables, gateways, NAT), security groups and launch templates.
Describe calls return synthesized defaults where the provider reads them. Writes return
`CottonCloudNotImplemented`.
