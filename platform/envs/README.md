# Environments

Each directory is a root stack with its state in the bootstrap's bucket and
S3-native locking:

- `shared`: account-wide resources that dev and prod both use (ECR).
- `dev`, `prod`: one EKS cluster each, with its VPC, node groups, databases,
  the observability add-on and Agones.

Apply the bootstrap first (once), then `shared`, then the environments.

On Cotton Cloud, export the endpoints and use path-style S3 for the backend:

```sh
eval "$(cotton env)"
tofu -chdir=platform/bootstrap init
tofu -chdir=platform/bootstrap apply -var s3_use_path_style=true
for env in shared dev prod; do
  tofu -chdir=platform/envs/$env init -backend-config=use_path_style=true
  tofu -chdir=platform/envs/$env apply
done
```

On AWS, drop `-backend-config` and `-var s3_use_path_style`. Nothing else
changes. The other way round, that means a shell without `cotton env` applies to
real AWS with your real credentials: check `echo $AWS_ENDPOINT_URL` first.

Game servers in dev answer on the Mac at `127.0.0.1:17000-17199` (node 0
then node 1 of the `gameservers` group), prod at `127.0.0.1:18000-18299`.
