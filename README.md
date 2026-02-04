# Cotton Cloud

An experiment in building a simulated cloud platform that runs workloads on a local machine using Docker, with an AWS-compatible API layer. It can be used to deploy and test Terraform/OpenTofu configurations locally.

This is, for all intents and purposes, an **experimental project**, currently overfit to run the following AWS sample:
https://github.com/aws-samples/amazon-ecs-fullstack-app-terraform

## Build

Requires Go 1.21+ and Docker.

```bash
git clone --recursive https://github.com/jlvoiseux/cotton_cloud.git
cd cotton_cloud
go build ./cmd/cotton_cloud
```

## Quick Start

Run the included sample app (requires Go 1.21+, Docker, and [OpenTofu](https://opentofu.org/)):

```bash
scripts/start_sample.sh
```

This builds cotton_cloud, deploys the sample infrastructure using OpenTofu, and prints the URLs when ready. Press Ctrl+C to tear everything down.

Once running, the client app is available at `http://localhost:10001` and the server API at `http://localhost:10000/api/docs`.

## Manual Usage

For more control, run the steps separately:

```bash
# Terminal 1 — start Cotton Cloud
./cotton_cloud --source-dir=./third_party/amazon-ecs-fullstack-app-terraform

# Terminal 2 — deploy with OpenTofu
cd third_party/amazon-ecs-fullstack-app-terraform/Infrastructure
../../../cotton_cloud gen-override --output-dir=.
tofu init && tofu apply -auto-approve
```

Key flags:

| Flag | Env var | Default | Description |
|------|---------|---------|-------------|
| `--aws-port` | `COTTON_CLOUD_AWS_PORT` | `4566` | AWS API listen port |
| `--region` | `COTTON_CLOUD_REGION` | `us-east-1` | AWS region |
| `--account-id` | `COTTON_CLOUD_ACCOUNT_ID` | `123456789012` | AWS account ID |
| `--source-dir` | `COTTON_CLOUD_SOURCE_DIR` | | Application source directory |
| `--seed-dir` | `COTTON_CLOUD_SEED_DIR` | | Seed data directory |
| `--data-dir` | `COTTON_CLOUD_DATA_DIR` | | Data directory |
| `--no-runtime` | `COTTON_CLOUD_NO_RUNTIME` | `false` | Disable Docker runtime (metadata only) |
| `--force-rebuild` | `COTTON_CLOUD_FORCE_REBUILD` | `false` | Force rebuild container images |
| `--log-level` | `COTTON_CLOUD_LOG_LEVEL` | `info` | Log level (debug, info, warn, error) |
| `--lb-port-start` | `COTTON_CLOUD_LB_PORT_START` | `10000` | LB port range start |
| `--lb-port-end` | `COTTON_CLOUD_LB_PORT_END` | `10999` | LB port range end |
| `--app-port-start` | `COTTON_CLOUD_APP_PORT_START` | `11000` | App port range start |
| `--app-port-end` | `COTTON_CLOUD_APP_PORT_END` | `11999` | App port range end |
| `--registry-port` | `COTTON_CLOUD_REGISTRY_PORT` | `5111` | Registry port |
| `--docker-host` | `COTTON_CLOUD_DOCKER_HOST` | | Docker host |

## License
BSD 3-Clause License