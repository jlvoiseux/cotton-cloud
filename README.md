# Cotton Cloud

A local emulator of the AWS APIs an EKS platform needs, on one Mac. OpenTofu, the AWS
CLI and the SDKs talk to Cotton Cloud's AWS API; Cotton Cloud turns what they ask for
into k3d clusters, Docker networks and containers, and keeps them converged.

| AWS | On Cotton Cloud |
|---|---|
| EKS clusters, managed node groups | k3d clusters (k3s), one agent per node; UDP port ranges published to the Mac for game servers |
| VPC, subnets | a Docker network per VPC; subnets are records |
| S3 | SeaweedFS, behind a thin proxy on the Mac |
| ECR | an OCI registry, mirrored into every cluster |
| RDS for PostgreSQL, ElastiCache, DocumentDB | one container each (Postgres, Valkey, MongoDB) on the VPC network |
| CloudWatch | Prometheus, Loki, Alertmanager and Grafana, and the `amazon-cloudwatch-observability` add-on (Grafana Alloy) |
| IAM, STS | records; nothing is enforced |

Anything else returns `CottonCloudNotImplemented`. See [docs/decisions.md](docs/decisions.md)
for what is modelled and how, and [docs/spikes.md](docs/spikes.md) for what was checked
before building it.

## Run it

Needs Docker Desktop (or another Docker), Go 1.26 and OpenTofu 1.10 or later.

```sh
go build -o cotton ./cmd/cotton
./cotton serve                 # AWS API on 127.0.0.1:4566, console on :4570
eval "$(./cotton env)"         # point tofu, the AWS CLI and the SDKs at it
./cotton endpoints             # where everything is, from the Mac and from VPCs
```

| Port | What |
|---|---|
| 4566 | AWS API |
| 4567 | S3 |
| 4568 | ECR registry (`docker push 127.0.0.1:4568/<repo>:<tag>`) |
| 4569 | Grafana |
| 4570 | Console |

Everything listens on 127.0.0.1 only, with no authentication. Web pages cannot drive
it: cross-site writes and foreign `Host` names are refused.

Every flag has a `COTTON_<FLAG>` environment variable (`COTTON_DATA_DIR`). State lives
in `~/.cotton/state.db`; containers, clusters and volumes survive restarts of Cotton
Cloud. `cotton reset` removes the instance's containers and clusters; `cotton reset
-purge` also removes volumes, networks and the state.

`cotton stop dev` stops an environment's clusters and databases, keeping their data, to
leave memory to engine builds; `cotton start dev` brings them back and `cotton envs`
lists them. An environment is everything tagged `env = "dev"`.

## The platform stack

[`platform/`](platform) is the City of Stars infrastructure, written as it would be for
AWS: modules (network, eks, nodegroups, data-services, ecr, observability, agones) and
environments (`envs/shared`, `envs/dev`, `envs/prod`) with remote state in S3. See
[platform/envs/README.md](platform/envs/README.md) to apply it.

## Console

<http://127.0.0.1:4570>: one page per service (EKS, ECR, VPC, S3, databases,
CloudWatch), the reconcile history of every resource, and the CPU and memory each
cluster and database costs. Actions go through the AWS API, like Tofu's; resources
tagged as managed by OpenTofu are badged, and changing them asks first.

## Tests

```sh
go test -race ./...                        # unit tests, no Docker
go test -tags e2e -timeout 60m ./tests/e2e  # OpenTofu against a real instance
```

The end-to-end tests run a separate instance (`cottone2e`) next to yours. `TestPlatform`
applies the whole platform stack, plays with an Agones game server over UDP, restarts
Cotton Cloud and destroys everything; `TestBreakIt` kills Cotton Cloud mid-apply,
deletes a node, stops a database, stops every container, then stops and starts the
environment.

## Known gaps

- IAM is not enforced, and every EKS token maps to a cluster admin.
- No load balancers, security groups, route tables or NAT; launch templates are refused.
- Node group label, taint and version updates are not implemented; scaling is.
- One container per database: no replicas, failover, snapshots or Aurora.
- The CloudWatch API itself (metrics, logs, alarms) is not served: dashboards and alerts
  are Grafana and Prometheus configuration.
- The per-cluster Headlamp add-on is not implemented.
- Start an environment before applying to it: the Kubernetes and Helm providers cannot
  reach a stopped cluster. An add-on deleted while its environment is stopped stays in
  the cluster.
- After Docker restarts, S3 can answer 502 for up to 30 s, until the next resync finds
  the store's new port.

## License

BSD 3-Clause License. The console vendors [htmx](https://htmx.org) and its SSE
extension (`internal/console/static`), under their own license.

Cotton Cloud is not affiliated with, endorsed by or sponsored by Amazon Web Services.
AWS, Amazon EKS, Amazon ECR, Amazon S3, Amazon RDS, Amazon DocumentDB, Amazon
ElastiCache, Amazon CloudWatch and other AWS names are trademarks of Amazon.com, Inc. or
its affiliates, used here only to say which APIs Cotton Cloud is compatible with.
