# Cotton Cloud

A local emulator of the AWS APIs an EKS platform needs, on one Mac. OpenTofu, the AWS
CLI and the SDKs talk to Cotton Cloud's AWS-compatible API; Cotton Cloud turns what they ask for
into k3d clusters, Docker networks and containers, and keeps them converged.

| AWS | On Cotton Cloud |
|---|---|
| EKS clusters, managed node groups | k3d clusters (k3s), one agent per node, capped by instance type; UDP ranges and fixed ports published to the Mac; the cluster autoscaler scales tagged node groups |
| EKS add-ons, pod identity | EBS CSI (gp3, gp3-retain, st1 on a Mac folder), pod identity agent and webhook, observability |
| VPC, subnets, peering | a Docker network per VPC; an accepted peering attaches the requester's containers to the accepter's network; subnets, security groups, gateways and route tables are records |
| Route 53 | hosted zones and records, answered by a DNS server on the Mac and forwarded to from every cluster's CoreDNS |
| S3 | SeaweedFS, behind a thin proxy on the Mac that also applies lifecycle rules |
| ECR | an OCI registry, mirrored into every cluster; lifecycle policies applied |
| RDS for PostgreSQL, ElastiCache, DocumentDB | one capped container each (Postgres, Valkey, MongoDB) on the VPC network; snapshots as dumps |
| SSM Parameter Store | parameters, in the store |
| CloudWatch | Prometheus, Loki, Alertmanager and Grafana, and the `amazon-cloudwatch-observability` add-on (Grafana Alloy, with an OTLP receiver) |
| IAM, STS | records; nothing is enforced; pods get assumed-role credentials |

Anything else returns `CottonCloudNotImplemented`.

The [user guide](docs/user-guide.md) covers using it day to day: pointing tools at it,
the `cotton.cloud/` tags, environments, the resource budget, backups and troubleshooting.

## Run it

Needs Docker Desktop (or another Docker), Go 1.26 and OpenTofu 1.10 or later.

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

## Security

Cotton Cloud is a development tool for one machine, and is safe only on these terms:

- Every port it opens (the API, S3, the registry, the console, Grafana, DNS, admission
  webhooks, the autoscaler's gRPC, the Kubernetes APIs and the ports node groups
  publish) listens on 127.0.0.1, and `-listen` refuses anything else. Do not forward
  or proxy them to a network: there is no authentication, any credentials are
  accepted, and IAM is not enforced.
- 127.0.0.1 keeps other machines out, not containers. Docker Desktop forwards
  `host.docker.internal` to the Mac's loopback, and the clusters' pods need the API, so
  **every container on the Mac can use every service above**, the AWS API and the
  console included: create and delete resources, read S3 objects, change database
  passwords. Only run images and workloads you would trust with your Cotton Cloud
  data. The endpoints only the `cotton` CLI uses (backups and their dumps,
  environments, the budget) also need the operator token that `cotton serve` writes
  to `token` in the data directory.
- Web pages cannot drive it: the console and the API refuse cross-site writes and
  foreign `Host` headers.
- Database passwords, SSM parameters and Tofu state are stored in plain text in the
  data directory and in Docker volumes. The data directory, the state database,
  snapshots and backups are readable by your user only. Use test credentials, never
  real secrets.
- `cotton resolver | sudo sh` writes one `/etc/resolver` file per private hosted zone.
  It skips zones under real top-level domains (`com`, `dev`, `io`...), `.local` and
  `.localhost`, so a zone cannot take over real names on the Mac. Name zones under a
  private domain such as `.internal`. `cotton resolver remove | sudo sh` removes the
  files again.
- A shell where `cotton env` was not evaluated talks to real AWS with your real
  credentials. Check `echo $AWS_ENDPOINT_URL` before applying.

## Tests

```sh
go test -race ./...                        # unit tests, no Docker
go test -tags e2e -timeout 60m ./tests/e2e  # OpenTofu against a real instance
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
- One container per database: no replicas, failover or Aurora. Engine version
  upgrades are not implemented; master password changes are.
- The CloudWatch API itself (metrics, logs, alarms) is not served: dashboards and alerts
  are Grafana and Prometheus configuration.
- The per-cluster Headlamp add-on is not implemented.
- Start an environment before applying to it: the Kubernetes and Helm providers cannot
  reach a stopped cluster. An add-on deleted while its environment is stopped stays in
  the cluster.
- In-cluster workloads that call S3's ListBuckets on the store directly get an empty
  list: only the proxy on the Mac answers it (from the store's filer).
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
