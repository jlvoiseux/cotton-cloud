# Environments

Each directory is a root stack with its state in the bootstrap's bucket and
S3-native locking:

- `shared`: account-wide resources every environment uses: ECR
  repositories and the buckets (backups, Horde storage, build artifacts).
- `tools`: the always-on build farm: a cluster with a system node group
  and a build node group the cluster autoscaler scales from zero,
  DocumentDB and Valkey for Horde, the Linux agent's retained workspace
  volume, an ingress on `127.0.0.1:13080`, External Secrets and a private
  Route 53 zone.
- `dev`: ephemeral, brought up and destroyed as needed. A single-node
  cluster with an autoscaled game server node group, PostgreSQL (empty,
  seeded with `-var postgres_seed=fixture.sql` from `~/.cotton/seeds`, or restored with
  `-var postgres_snapshot=<prod snapshot>`), a cache, observability and
  Agones, and the one-way peering that lets tools reach it.
- `prod`: one EKS cluster with its VPC, node groups, databases, the
  observability add-on and Agones.

Apply the bootstrap first (once), then `shared`, then `tools`, then the
other environments (`dev` looks up the tools VPC).

On Cotton Cloud, export the endpoints and use path-style S3 for the backend:

```sh
eval "$(cotton env)"
tofu -chdir=platform/bootstrap init
tofu -chdir=platform/bootstrap apply -var s3_use_path_style=true
for env in shared tools dev prod; do
  tofu -chdir=platform/envs/$env init -backend-config=use_path_style=true
  tofu -chdir=platform/envs/$env apply
done
```

On AWS, drop `-backend-config` and `-var s3_use_path_style`. Nothing else
changes. The other way round, that means a shell without `cotton env` applies to
real AWS with your real credentials: check `echo $AWS_ENDPOINT_URL` first.

Game servers in dev answer on the Mac at `127.0.0.1:17000-17199` (node 0
then node 1 of the `gameservers` group), prod at `127.0.0.1:18000-18299`.
The Kubernetes APIs keep fixed ports: tools 6441, dev 6442, prod 6443.

To use the private zones' names from the Mac, once `tools` is applied:

```sh
cotton resolver | sudo sh
```
