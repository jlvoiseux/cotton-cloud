# Cotton Cloud

A local emulator of the AWS APIs an EKS platform needs, on one Mac. OpenTofu, the AWS
CLI and the SDKs talk to Cotton Cloud's AWS-compatible API; Cotton Cloud turns what they ask for
into k3d clusters, Docker networks and containers, and keeps them converged.

| AWS | On Cotton Cloud |
|---|---|
| EKS clusters, managed node groups | k3d clusters (k3s), one agent per node, capped by instance type; UDP ranges and fixed ports published to the Mac; the cluster autoscaler scales tagged node groups |
| EKS add-ons, pod identity | EBS CSI (gp3, gp3-retain, st1 on a Mac folder), pod identity agent and webhook, observability |
| VPC, subnets, peering | a Docker network per VPC, whose cluster nodes drop connections to other VPCs; an accepted peering attaches the requester's containers to the accepter's network; subnets, security groups, gateways and route tables are records |
| Route 53 | hosted zones and records, answered by a DNS server on the Mac and forwarded to from every cluster's CoreDNS |
| S3 | SeaweedFS, behind a thin proxy on the Mac that also applies lifecycle rules, and an nginx on the VPC networks |
| ECR | an OCI registry, mirrored into every cluster; lifecycle policies and immutable tags applied |
| RDS for PostgreSQL, ElastiCache, DocumentDB | one capped container each (Postgres, Valkey, MongoDB) on the VPC network; snapshots as dumps |
| SSM Parameter Store | parameters, in the store |
| CloudWatch | Prometheus, Loki, Alertmanager and Grafana, and the `amazon-cloudwatch-observability` add-on (Grafana Alloy, with an OTLP receiver) |
| IAM, STS | records; nothing is enforced; pods get assumed-role credentials |

Anything else returns `CottonCloudNotImplemented`.

The [user guide](docs/user-guide.md) covers using it day to day: pointing tools at it,
the `cotton.cloud/` tags, environments, the resource budget, backups and troubleshooting.

## Run it

Needs an Apple silicon Mac, a Docker engine (tested on OrbStack; Docker Desktop works too, see
[Docker engines](docs/user-guide.md#docker-engines)), Go 1.26 and OpenTofu 1.10 or later.

**Arm64 only.** Every node, and every image Cotton Cloud runs, is arm64 and runs natively;
nothing runs under Rosetta or other emulation. Node groups must use an `ARM_64` AMI type
(the default); x86_64 ones are refused. Build your own images for arm64 (or multi-arch).

```sh
go build -o cotton ./cmd/cotton
./cotton serve                 # AWS-compatible API on 127.0.0.1:4566, console on :4570
eval "$(./cotton env)"         # point tofu, the AWS CLI and the SDKs at it
./cotton endpoints             # where everything is, from the Mac and from VPCs
```

| Port | What |
|---|---|
| 4566 | AWS-compatible API |
| 4567 | S3 |
| 4568 | ECR registry (`docker push 127.0.0.1:4568/<repo>:<tag>`) |
| 4569 | Grafana |
| 4570 | Console |
| 4571 | Admission webhooks (TLS, for clusters) |
| 4572 | DNS for the private Route 53 zones (UDP and TCP): `cotton resolver \| sudo sh` |
| 4573 | Headlamp, the Kubernetes web UI, for every cluster (`-headlamp-port -1`: off) |

Everything listens on 127.0.0.1 only, with no authentication: see [Security](#security).

Every flag has a `COTTON_<FLAG>` environment variable (`COTTON_DATA_DIR`). State lives
in `~/.cotton/state.db`; containers, clusters and volumes survive restarts of Cotton
Cloud. `cotton reset` removes the instance's containers and clusters; `cotton reset
-purge` also removes volumes, networks and the state. Both refuse while `cotton serve`
runs on the same data directory.

`cotton stop dev` stops an environment's clusters and databases, keeping their data, to
leave memory to engine builds; `cotton start dev` brings them back and `cotton envs`
lists them. An environment is everything tagged `env = "dev"`.

`cotton usage` shows the resource budget (VM, node and database memory, volumes,
buckets, images) against its targets and the orphaned storage; `cotton budget volumes
150Gi` moves a target. `cotton backup DIR` snapshots every database and copies the
dumps and every bucket to the Mac; `cotton restore DIR` puts them back.

## The platform stack

[`platform/`](platform) is the City of Stars infrastructure, written as it would be for
AWS: modules (network, eks, nodegroups, addons, data-services, ecr, buckets, ingress,
external-secrets, observability, agones) and environments (`envs/shared`, `envs/tools`,
an ephemeral `envs/dev`, `envs/prod`) with remote state in S3. See
[platform/envs/README.md](platform/envs/README.md) to apply it.

## Console

<http://127.0.0.1:4570>: one page per service (EKS, ECR, VPC, S3, databases), a
Monitoring page with the stack's status and links to Grafana and Alertmanager, the
reconcile history of every resource, and a Usage page with the budget lines, each
environment's bring-up time and the CPU and memory each cluster and database costs.
It reads: infrastructure changes go through Tofu. Its only actions are stopping and
starting environments and deleting orphaned storage; buckets can be browsed and
objects downloaded. Resources tagged as managed by OpenTofu are badged.

What runs inside the clusters (pods, deployments, services, logs, events, a shell in a
container) is in [Headlamp](https://headlamp.dev) on <http://127.0.0.1:4573>, which
the console links to from each cluster. Cotton Cloud runs it next to Grafana, not as an
EKS add-on, and keeps its kubeconfig in step with the running clusters.

## Security

Cotton Cloud is for one developer on one Mac. It has no authentication and does not
enforce IAM: any request is accepted, with any credentials.

- **Network.** Every port (the API, S3, the registry, the console, Grafana, Headlamp,
  DNS, the webhooks, the autoscaler, the Kubernetes APIs and node group ports) listens on
  127.0.0.1, and `-listen` refuses other addresses. Never forward or proxy them.
- **Containers.** OrbStack and Docker Desktop forward `host.docker.internal` to the Mac's loopback,
  so every container on the Mac can use all of the above: create or delete resources,
  read buckets, reset database passwords. Run only images you trust with that. The
  endpoints only the CLI uses (backups, environments, the budget) also need the token
  in the data directory, and `cotton.cloud/seed` reads files from the seed directory
  only.
- **Between VPCs.** Cluster nodes drop new connections to other VPCs' networks, unless a
  peering opens them. That stops mistakes, not attackers: a privileged pod can undo it, and
  every database's port on the Mac is within reach of every container, as above.
- **Browsers. The API, S3, the console and Headlamp refuse cross-site writes,
  cross-site WebSockets and unknown `Host` headers, so a web page cannot drive them.
  Headlamp has no login and is an admin of every cluster.
- **Secrets.** Database passwords, SSM parameters and Tofu state are kept in plain text
  in `~/.cotton` (readable by you only) and in Docker volumes. Use test credentials.
- **DNS.** `cotton resolver | sudo sh` writes `/etc/resolver` files only for
  `cottoncloud.internal` (Cotton Cloud's own domain, covering every zone under it) and for
  zones under private top-level domains such as `.internal`; `cotton resolver remove | sudo sh`
  removes them.
- **Real AWS.** A shell where `cotton env` was not evaluated talks to AWS with your own
  credentials. Check `echo $AWS_ENDPOINT_URL` before applying.

## Tests

```sh
go test -race ./...                        # unit tests, no Docker
go test -tags e2e -timeout 90m ./tests/e2e  # OpenTofu against a real instance
```

The end-to-end tests run a separate instance (`cottone2e`) next to yours. `TestPlatform`
applies the whole platform stack, plays with an Agones game server over UDP, restarts
Cotton Cloud and destroys everything; `TestRecovery` kills Cotton Cloud mid-apply,
deletes a node, stops a database, stops every container, then stops and starts the
environment.

## Known gaps

- IAM is not enforced, and every EKS token maps to a cluster admin.
- No load balancers; security groups, gateways and route tables are records that
  filter and route nothing; launch templates are refused.
- Peering is one-way (requester to accepter); every client sees every Route 53 zone.
- Node group version updates are not implemented.
- Nodes are arm64 only (the Mac's architecture): x86_64 AMI types are refused, not emulated.
- One container per database: no replicas, failover or Aurora. Engine version
  upgrades are not implemented; master password changes are.
- The CloudWatch API itself (metrics, logs, alarms) is not served: dashboards and alerts
  are Grafana and Prometheus configuration.
- Start an environment before applying to it: the Kubernetes and Helm providers cannot
  reach a stopped cluster. An add-on deleted while its environment is stopped stays in
  the cluster.
- In-cluster workloads that call S3's ListBuckets get an empty list: only the proxy on the
  Mac answers it (from the store's filer). It also keeps the bucket settings (lifecycle,
  policy, encryption) that the store lacks.
- S3 does not give back an object's `Content-Encoding`: the store drops it.
- VPCs are kept apart on their cluster nodes. Containers you attach to a VPC's network
  yourself reach the other VPCs on OrbStack, which routes between Docker networks.
- After Docker restarts, S3 can answer 502 for up to 30 s, until the next resync finds
  the store's new port.

## License

BSD 3-Clause License. The repository also holds third-party files under their own
licenses: htmx and its SSE extension (`internal/console/static`, Zero-Clause BSD) and
the cluster autoscaler's gRPC protocol (`internal/autoscaler/protos`, Apache 2.0). See
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), which also covers the Go dependencies
and the software Cotton Cloud runs.

Cotton Cloud is not affiliated with, endorsed by or sponsored by Amazon Web Services.
AWS, Amazon EKS, Amazon ECR, Amazon S3, Amazon RDS, Amazon DocumentDB, Amazon
ElastiCache, Amazon CloudWatch and other AWS names are trademarks of Amazon.com, Inc. or
its affiliates, used here only to say which APIs Cotton Cloud is compatible with.
