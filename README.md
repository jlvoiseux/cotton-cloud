# Cotton Cloud

An experiment in building a simulated cloud platform that runs workloads on a local machine using Docker, with an AWS-compatible API layer. Terraform/OpenTofu configurations can be deployed locally — containers run, traffic routes through load balancers, and data services serve real requests.

This is, for all intents and purposes, an **experimental project**, overfit to run the following AWS sample:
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
| `--source-dir` | `COTTON_CLOUD_SOURCE_DIR` | | Application source directory |
| `--seed-dir` | `COTTON_CLOUD_SEED_DIR` | | Seed data directory |
| `--no-runtime` | `COTTON_CLOUD_NO_RUNTIME` | `false` | Disable Docker runtime (metadata only) |
| `--force-rebuild` | `COTTON_CLOUD_FORCE_REBUILD` | `false` | Force rebuild container images |
| `--log-level` | `COTTON_CLOUD_LOG_LEVEL` | `info` | Log level (debug, info, warn, error) |
| `--otel-endpoint` | `COTTON_CLOUD_OTEL_ENDPOINT` | | OpenTelemetry gRPC endpoint |

## License
BSD 3-Clause License