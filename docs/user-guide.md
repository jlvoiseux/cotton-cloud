# Cotton Cloud user guide

This guide covers day-to-day use of Cotton Cloud: starting it, pointing tools at it,
writing infrastructure for it, and looking after the machine it runs on. The
[README](../README.md) lists what is emulated and what is not.

- [Before you start](#before-you-start)
- [Start Cotton Cloud](#start-cotton-cloud)
- [Point your tools at it](#point-your-tools-at-it)
- [Write infrastructure for it](#write-infrastructure-for-it)
- [Reach what you deployed](#reach-what-you-deployed)
- [Environments: stop, start, bring-up time](#environments)
- [Resource budget](#resource-budget)
- [Backups and snapshots](#backups-and-snapshots)
- [The console](#the-console)
- [Monitoring](#monitoring)
- [Configuration reference](#configuration-reference)
- [Resetting and uninstalling](#resetting-and-uninstalling)
- [Troubleshooting](#troubleshooting)

## Before you start

- **An Apple silicon Mac. Arm64 only:** every node and every image Cotton Cloud runs is arm64
  and runs natively, never under Rosetta. Node groups must use an `ARM_64` AMI type (the
  default); x86_64 types are refused (see [Node groups](#node-groups)). Build your own images
  for arm64, or multi-arch.
- **A Mac with plenty of memory.** The Docker engine (OrbStack or Docker Desktop) should give its
  VM at least 32 GiB of memory and 300 GiB of disk. Cotton Cloud starts with less, but shows a
  warning (`-min-vm-memory`, `-min-vm-disk`). See [Docker engines](#docker-engines).
- **Go 1.26** to build the `cotton` binary.
- **OpenTofu 1.10 or later**, or any other client of the AWS APIs: the AWS CLI, the SDKs.

Cotton Cloud is a development tool for one person on one machine. Everything listens on
127.0.0.1 with no authentication, so every container on the Mac can use it too; IAM policies
are stored but not enforced, and passwords sit in plain text in its data directory and Docker
volumes. See [Security](../README.md#security).

### Docker engines

Cotton Cloud talks to whatever engine the current Docker context points at. It is tested on
OrbStack and works on Docker Desktop.

**OrbStack.**

- At first launch, pick **Docker**. Cotton Cloud runs its own Kubernetes clusters (k3d), so
  OrbStack's Kubernetes is not needed; leave it off.
- Give the VM the memory: `orb config set memory_mib 32768` (32 GiB) or more, leaving macOS
  at least 8 GiB. Keep two cores for macOS: `orb config set cpu <cores - 2>`. Then
  `orb stop && orb start`. The disk grows on demand, so the disk warning does not apply.
- Turn off **Expose ports to LAN** (`orb config set docker.expose_ports_to_lan false`). Cotton
  Cloud binds every port to 127.0.0.1 anyway; this keeps node group ports from leaking too.
- Use its context: `docker context use orbstack`, and put `~/.orbstack/bin` on your `PATH`
  (OrbStack's shell setup does this).
- **Use Rosetta** is not needed: every node and every image Cotton Cloud starts is arm64 and
  runs natively. It only matters for amd64-only images you run yourself, which then run
  emulated, slowly; prefer multi-arch or arm64 images.
- Clusters reach Cotton Cloud's API through `host.k3d.internal`. On OrbStack, Cotton Cloud
  points that name at the address behind `host.docker.internal` (k3d's default, the network
  gateway, does not reach the Mac there). Nothing to configure.

**Docker Desktop.** Set the memory and disk under Settings, Resources. "Use Rosetta for
x86_64/amd64 emulation" is not needed, as above.

## Start Cotton Cloud

```sh
go build -o cotton ./cmd/cotton
./cotton serve
```

`cotton serve` (also what plain `cotton` does) runs the AWS-compatible API, the console and every
reconciler in the foreground; stop it with Ctrl-C. On the first start it pulls the images it
needs and starts the shared services (the S3 store, the registry, observability). Later starts
are quick.

What it creates survives a restart of `cotton serve`, of Docker, or of the Mac: on start it
reads its state from `~/.cotton/state.db` and brings every resource back to what was asked
for. Only one `cotton serve` can use a data directory at a time.

`cotton endpoints` prints where everything is, as seen from the Mac and from inside a VPC.

## Point your tools at it

```sh
eval "$(cotton env)"
```

This exports `AWS_ENDPOINT_URL` (and `AWS_ENDPOINT_URL_S3`), the region, static test
credentials and `AWS_EC2_METADATA_DISABLED`. Every AWS SDK, the AWS CLI and OpenTofu's AWS
provider read these, so provider blocks need no Cotton Cloud-specific settings:

```hcl
provider "aws" {
  region = "us-east-1"
}
```

> A shell where `cotton env` was not run talks to real AWS with whatever credentials it has.
> Check `echo $AWS_ENDPOINT_URL` before applying.

**State in S3.** OpenTofu's S3 backend works against Cotton Cloud's S3 with path-style
addressing:

```sh
tofu init -backend-config=use_path_style=true
```

The bucket must exist first: create it from a small bootstrap stack with local state, as you
would on AWS.

**Container images.** ECR repositories live in a registry at `127.0.0.1:4568`. `docker push
127.0.0.1:4568/<repo>:<tag>` needs no login. Repository URIs returned by the API use that
address, and every cluster pulls from it.

Anything Cotton Cloud does not emulate is answered with a `CottonCloudNotImplemented` error
naming the operation or parameter, so a stack that needs it fails at plan or apply time rather
than half-working.

## Write infrastructure for it

Write your infrastructure as you would for AWS. The differences are a handful of tags under
`cotton.cloud/`, which AWS stores and ignores, so the same code applies to both. Each tag is
read at creation. On clusters and node groups, changing one later is refused: recreate the
resource instead.

### EKS clusters

A cluster is a k3d cluster (k3s) whose control plane runs in one container.

| Tag on the cluster | Effect |
|---|---|
| `cotton.cloud/api-port` = `6443` | fixed port for the Kubernetes API on the Mac (otherwise one is picked) |
| `cotton.cloud/single-node` = `true` | the control plane also runs workloads, so the cluster needs no system node group |
| `cotton.cloud/k3s-disable` = `metrics-server` | k3s components to leave out: `metrics-server`, `network-policy` (Traefik, the service load balancer and local storage are always off, as on EKS) |

Kubernetes versions, the cluster's role, subnets and access entries are recorded; every valid
token is a cluster admin. `aws eks update-kubeconfig` and OpenTofu's Kubernetes and Helm
providers work as on AWS. The console's cluster page also offers a kubeconfig download.
Containers in the cluster's VPC, and in VPCs peered with it, reach its API at
`https://<cluster>.eks.cotton.internal:6443`.

When a new version of Cotton Cloud changes how nodes are set up, it replaces the nodes of
existing clusters when it first runs, or when a stopped cluster next starts. A cluster keeps its
state and its volumes; its pods restart.

Each node keeps its own copy of the images it runs. From Kubernetes 1.32 on, a node drops an
image it has not used for a day; it pulls it again from the registry or the mirror if needed.

**Add-ons** supported: `aws-ebs-csi-driver`, `eks-pod-identity-agent` (pods get credentials
for the role they are associated with), `amazon-cloudwatch-observability` (a collector
shipping metrics, logs and OTLP data to the local monitoring stack; of the kubelet's
endpoint it keeps `kubelet_*` only), and `coredns`,
`kube-proxy` and `vpc-cni`, which are accepted and provided by k3s itself.

### Node groups

Each node of a managed node group is a k3s agent container, sized by its instance type: the
container gets `memory-scale` (half, by default) of the instance type's memory. Nodes are arm64
only, the Mac's architecture: `ami_type` must be an `ARM_64` type (the default,
`AL2023_ARM_64_STANDARD`); x86_64 types are refused with `CottonCloudNotImplemented` rather
than run under emulation.

| Tag on the node group | Effect |
|---|---|
| `cotton.cloud/memory` = `6Gi` | memory of each node, instead of the instance type's |
| `cotton.cloud/udp-ports` = `7000-7099` | UDP port range each node publishes on the Mac (for game servers and other UDP services) |
| `cotton.cloud/udp-host-port` = `17000` | first Mac port of that range, for node 0; each following node uses the next range up |
| `cotton.cloud/ports` = `80:30080/tcp 443:30443/tcp` | fixed Mac ports forwarded to node 0's node ports or host ports |

Node groups that carry the usual `k8s.io/cluster-autoscaler/enabled` and
`k8s.io/cluster-autoscaler/<cluster>` tags are scaled by a cluster autoscaler that Cotton Cloud
deploys into the cluster, including from zero. Do not install your own.

### Storage classes

The EBS CSI add-on installs three storage classes:

- `gp3`: a Docker volume, deleted with its claim.
- `gp3-retain`: a Docker volume kept when the claim is deleted, and when its cluster is deleted
  if anything was ever stored in it. Kept volumes appear as orphaned storage on the Usage page
  until you delete them.
- `st1`: a folder under `~/.cotton/volumes` on the Mac, for large data you want to see from the
  Mac.

### Networking

A VPC is a Docker network. Subnets, security groups, internet and NAT gateways, Elastic IPs and
route tables are records that EC2 clients can create, describe and tag. They do not filter or
route anything: every container on a VPC network can reach every other one.

Security groups are checked and reported all the same: a cluster has the group EKS makes for its
control plane and nodes, a database the groups it names (which must exist in its VPC) or its VPC's
default one, and a group in use can't be deleted. So the rules can be tested, by reading them.

VPCs are kept apart: names of one do not resolve in another, and cluster nodes drop new
connections, theirs and their pods', to other VPCs' addresses. A new node, or one that
restarted, gets these rules within 30 seconds. It is a guard against mistakes, not a security
boundary: see [Security](../README.md#security).

A VPC peering connection, once accepted, attaches the requester's cluster nodes to the
accepter's network, so pods in the requester reach the accepter's databases and nodes. It is
one-way: the requester's databases are not attached, and its nodes drop connections opened
from the accepter's network, so nothing in the accepter can reach into the requester.

Route 53 private hosted zones are served by a DNS server that every cluster's CoreDNS forwards
to. To resolve them from the Mac as well, run once:

```sh
cotton resolver | sudo sh
```

macOS sends a domain's lookups to another DNS server only when a file in `/etc/resolver`
says so, and that folder belongs to root: hence `sudo`. The script writes:

- `/etc/resolver/cottoncloud.internal`, always. `cottoncloud.internal` is Cotton Cloud's own
  domain: name your zones under it (`dev.cottoncloud.internal`, `tools.cottoncloud.internal`)
  and they resolve on the Mac as soon as they exist, with no new file and no new password.
- One file per other zone under a private top-level domain (`.internal`, `.test`, `.lan`,
  `home.arpa`...), so for those, run it again after creating or deleting zones; it also
  removes the files of zones that are gone. Zones under a real top-level domain are skipped,
  so a zone named after a real domain never takes over that domain's names on the Mac.

Only names under these domains go to Cotton Cloud; every other lookup on the Mac is
untouched. While Cotton Cloud is stopped, those names fail to resolve after a short wait.
`cotton resolver remove | sudo sh` removes every file it wrote. Several instances share the
`cottoncloud.internal` file: the last one to run `cotton resolver` gets it.

### Databases and caches

| Service | Runs as |
|---|---|
| RDS for PostgreSQL | one `postgres` container per instance |
| DocumentDB | one MongoDB container per cluster, whatever its instance count |
| ElastiCache (Valkey, Redis OSS) | one `valkey` container per replication group or cluster |

Containers sit on their VPC's network, are capped at `memory-scale` of their instance class's
memory, and keep their data in Docker volumes. Endpoints returned by the API resolve inside
the VPC; `cotton endpoints` also lists the port each one has on the Mac.

| Tag | Effect |
|---|---|
| `cotton.cloud/seed` = `fixture.sql` | data loaded when an RDS instance or DocumentDB cluster is first created, from a file in the seed directory (`~/.cotton/seeds`, `-seed-dir`): for PostgreSQL, SQL run in the instance's database (`db_name`) or a `pg_dumpall` dump; for DocumentDB, a `mongodump --gzip --archive` |
| `cotton.cloud/seed` = `snapshot:<snapshot id>` | the same, from a snapshot |
| `cotton.cloud/maxmemory-policy` = `allkeys-lru` | eviction policy of a cache |

Master password changes, final snapshots, manual snapshots and restoring from a snapshot work.
Replicas, failover and engine upgrades do not.

### S3, ECR, SSM, IAM

- **S3** buckets live in a SeaweedFS store behind a proxy on `127.0.0.1:4567`, and at
  `http://s3.cotton.internal:8333` from pods, where pod identity points the SDKs. Any
  credentials and signature are accepted. Buckets can be addressed by path or by host name:
  `<bucket>.localhost` on the Mac, `<bucket>.s3.cotton.internal` in pods. Bucket
  settings such as policies and encryption are stored, not enforced. Lifecycle rules with a prefix
  filter, expiration in days and aborting incomplete multipart uploads are applied once a day.
- **ECR** lifecycle policies (image count and age rules) are applied, and deleted images are
  garbage-collected from the registry. In a repository with `IMMUTABLE` tags, a push over an
  existing tag is refused. Pushing a tag needs Cotton Cloud running; pulling does not.
- **SSM Parameter Store**: put, get, get by path, describe and delete. `SecureString` values are
  stored as given.
- **IAM** roles, policies and OIDC providers are records that tools can create and read. No
  permission is ever checked.

## Reach what you deployed

`cotton endpoints` lists, for each service, the address to use from the Mac and from inside a
VPC. In general:

- Kubernetes APIs are on `127.0.0.1:<api-port>`.
- Services exposed with `cotton.cloud/ports` or `cotton.cloud/udp-ports` are on the Mac's
  loopback at the ports the tags name.
- Databases have a Mac port next to their in-VPC endpoint.
- Names in private Route 53 zones resolve in every cluster, and on the Mac after `cotton
  resolver`.

Cotton Cloud has no load balancers: a Kubernetes `Service` of type `LoadBalancer` stays
pending. Expose services with node ports and `cotton.cloud/ports`, or with an ingress
controller behind them.

## Environments

An environment is every resource tagged `env = "<name>"`.

```sh
cotton envs          # environments, whether they are stopped, and their bring-up time
cotton stop dev      # stop dev's clusters and databases, keeping their data
cotton start dev     # bring them back
```

Stopping an environment frees its memory for other work. While it is stopped, the
Kubernetes and Helm providers cannot reach its clusters, so start an environment before
applying to it.

The bring-up time is measured from the later of the last `cotton start` and the creation of
the environment's oldest resource, to the moment every resource has converged and every
Deployment, StatefulSet and DaemonSet in its clusters is ready. An apply works in stages, so
whatever starts within 2 minutes of that moment still counts, and the time shown can grow
until then. `-` means that something is not up yet. An apply can take longer: the AWS provider
checks on a database only every now and then, and that waiting is not counted. The console's
Usage page shows the time too.

## Resource budget

Cotton Cloud keeps track of what everything costs the machine, by budget line:

| Line | What it counts | Default target |
|---|---|---|
| `vm-memory` | memory used by every container in the Docker VM | 36Gi |
| `vm-disk` | used space on the Docker VM's disk | 300Gi |
| `node-memory` | memory caps of all cluster nodes, control planes included | 24Gi |
| `db-memory` | memory caps of all databases | 4Gi |
| `volumes` | Docker volumes | 200Gi |
| `buckets` | objects in S3 buckets | 70Gi |
| `images` | Docker images, the registry and its caches | 40Gi |
| `st1` | the Mac folders behind the `st1` storage class | 60Gi |

```sh
cotton usage                  # each line against its target, and orphaned storage
cotton budget volumes 150Gi   # change a target
```

A line over its target shows as an alert in `cotton usage`, on the console's Usage page and
in Alertmanager. Usage is measured every 2 minutes, buckets every 30. Orphaned storage (retained volumes and Mac folders nothing uses any more) can be
deleted from the Usage page.

## Backups and snapshots

Every running RDS instance and DocumentDB cluster whose backup retention period is above zero
gets an automated snapshot each day, kept for that many days. Snapshots are dumps kept in the
store and listed by the usual `Describe*Snapshots` calls.

```sh
cotton backup ~/Backups/cotton-latest    # snapshot every database, copy dumps and buckets
cotton restore ~/Backups/cotton-latest   # put the objects back and import the snapshots
```

A backup is a plain folder. Backing up to the same folder again brings it up to date: objects
deleted from a bucket since leave the backup too. `restore` recreates missing buckets and puts their objects back,
but does not recreate databases: it imports their snapshots, which you then restore from (or
seed with `snapshot:<id>`).

## The console

<http://127.0.0.1:4570> shows what Cotton Cloud is running:

- **Overview**: every environment, with stop and start buttons.
- **EKS, ECR, VPC, S3, Databases**: one page per service. Clusters offer their kubeconfig,
  buckets can be browsed and objects downloaded.
- **Monitoring**: the monitoring stack's status, the observability add-on of each cluster and
  links to Grafana dashboards, Alertmanager and Headlamp.
- **Usage**: budget lines against targets, bring-up times, what each cluster and database
  costs, and orphaned storage.
- **Events**: the reconcile history of every resource, including errors.

The console is read-mostly: infrastructure changes go through OpenTofu or the API.
Resources tagged as managed by OpenTofu are badged.

## Headlamp

[Headlamp](https://headlamp.dev), the Kubernetes web UI, is at <http://127.0.0.1:4573>. It lists
every running cluster by its EKS name, and shows its workloads, services, config maps and
secrets, events and pod logs, and opens a shell in a container. Each cluster's console page links
to it.

Cotton Cloud runs one Headlamp container for the instance, on every VPC network. It writes a
kubeconfig with one context per active cluster (stopped and deleted clusters drop out within
seconds) that reaches the API servers on their VPC networks with an EKS token, so Headlamp acts as
a cluster admin. It is not an EKS add-on: nothing in your OpenTofu code refers to it, and on AWS you
would open the same clusters in a desktop Headlamp with your kubeconfig.

Change its port with `-headlamp-port`, or turn it off with `-headlamp-port -1`.

## Monitoring

With `-observability` (the default), Cotton Cloud runs Prometheus, Loki, Alertmanager and
Grafana. Grafana is at <http://127.0.0.1:4569>, with dashboards for clusters, databases, S3 and
ECR, and Cotton Cloud itself; a budget line over its target fires an alert. Clusters with the
`amazon-cloudwatch-observability` add-on ship their metrics and pod logs to it. Applications can
send OTLP to the collector in their cluster.

The CloudWatch API itself (metrics, logs, alarms) is not emulated. Define dashboards and alerts
as Grafana and Prometheus configuration.

## Configuration reference

Every flag of `cotton serve` can also be set with an environment variable: `-data-dir` is
`COTTON_DATA_DIR`, `-s3-port` is `COTTON_S3_PORT`, and so on.

| Flag | Default | Meaning |
|---|---|---|
| `-instance` | `cotton` | name prefix of every Docker object; run a second instance under another name (a-z and 0-9 only) |
| `-listen` | `127.0.0.1:4566` | API address (loopback only) |
| `-data-dir` | `~/.cotton` | state directory |
| `-region` | `us-east-1` | region the API answers as |
| `-account-id` | `123456789012` | account ID the API answers as |
| `-log-level` | `info` | `debug`, `info`, `warn` or `error` |
| `-s3-port` | `4567` | S3 |
| `-registry-port` | `4568` | ECR registry |
| `-grafana-port` | `4569` | Grafana |
| `-console-port` | `4570` | console (`-1`: off) |
| `-webhook-port` | `4571` | admission webhooks used by clusters |
| `-dns-port` | `4572` | DNS for the Route 53 zones |
| `-headlamp-port` | `4573` | Headlamp, the Kubernetes web UI (`-1`: off) |
| `-observability` | `true` | run the monitoring stack and database exporters |
| `-memory-scale` | `0.5` | share of an instance type's memory its container gets |
| `-server-memory` | `2g` | memory cap of each cluster's control plane |
| `-volumes-dir` | `~/.cotton/volumes` | Mac folder behind the `st1` storage class |
| `-seed-dir` | `~/.cotton/seeds` | the only folder `cotton.cloud/seed` files are read from |
| `-mirror` | `true` | cache public images pulled by cluster nodes |
| `-min-vm-memory` | `32Gi` | Docker VM memory below which a warning is shown |
| `-min-vm-disk` | `300Gi` | Docker VM disk below which a warning is shown |

`cotton <command> -h` lists the flags of each command.

## Resetting and uninstalling

```sh
cotton reset          # remove the instance's containers and clusters, keep volumes and state
cotton reset -purge   # also remove volumes, networks and the state database
```

Both refuse while `cotton serve` is running on the same data directory. After `-purge`, remove
`~/.cotton` and run `cotton resolver remove | sudo sh` if you no longer want them.

## Troubleshooting

- **A resource stays in `CREATING`.** The Events page, or the resource's page in the console,
  shows the last error of its reconciler. Most are retried on their own, for example while an
  image is pulled.
- **`CottonCloudNotImplemented`.** The operation or parameter is outside what Cotton Cloud
  emulates. The message names it. Remove the setting or leave it at its default.
- **Kubernetes or Helm providers cannot connect.** The environment is stopped (`cotton envs`), or
  the kubeconfig points at an old port: run `aws eks update-kubeconfig` again.
- **S3 answers 502 for a few seconds after Docker restarts.** The proxy finds the store's new
  address within 30 seconds.
- **Names in private zones do not resolve on the Mac.** Check that
  `/etc/resolver/cottoncloud.internal` exists (else run `cotton resolver | sudo sh` once). For
  zones outside `cottoncloud.internal`, run it again after creating them. Zones under a real
  top-level domain (`.com`, `.dev`...) are skipped, as the script's comments say: name them
  under `cottoncloud.internal` instead. `dscacheutil -q host -a name <name>` shows what macOS
  resolves.
- **`cotton` says it needs the operator token.** Run it with the same `-data-dir` (or
  `COTTON_DATA_DIR`) as `cotton serve`, which writes the token there.
- **Clusters fail with `Unauthorized`, or pods cannot reach the AWS endpoint.** The nodes cannot
  reach the Mac through `host.k3d.internal`. Check that `docker run --rm alpine getent hosts
  host.docker.internal` answers, and that the Docker context is the engine you configured
  (`docker context ls`).
- **The Mac is short of memory.** Check `cotton usage`, stop environments you are not using, and
  lower `-memory-scale` if your workloads tolerate it.
