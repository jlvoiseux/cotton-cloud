# Third-party notices

Cotton Cloud's own code is under the BSD 3-Clause License (see [LICENSE](LICENSE)).
This repository also contains the following third-party files, under their own
licenses:

| Files | Origin | License |
|---|---|---|
| `internal/console/static/htmx.min.js` | [htmx](https://htmx.org) 2.0.11 | Zero-Clause BSD |
| `internal/console/static/sse.js` | [htmx SSE extension](https://github.com/bigskysoftware/htmx-extensions) 2.2.4 | Zero-Clause BSD |
| `internal/autoscaler/protos/externalgrpc.proto` and the Go code generated from it | [Kubernetes cluster autoscaler](https://github.com/kubernetes/autoscaler), `cluster-autoscaler-1.34.1`, modified as described in that directory's README | Apache License 2.0 (text in `internal/autoscaler/protos/LICENSE`), Copyright 2022 The Kubernetes Authors |

Go dependencies are listed in `go.mod` and keep their own licenses. All of them are
permissive (Apache 2.0, MIT, BSD, ISC). The repository ships source only; a binary
distribution of `cotton` must include those licenses and the NOTICE files of the
dependencies that have one (among them the AWS SDK for Go v2, Docker, gRPC and the
Prometheus client).

## Software Cotton Cloud runs but does not include

At run time Cotton Cloud pulls public container images and Helm charts from their
publishers (k3s, SeaweedFS, the CNCF Distribution registry, nginx, PostgreSQL, MongoDB,
Valkey, Prometheus, Loki, Alertmanager, Grafana, Grafana Alloy, Headlamp (Apache 2.0),
the database exporters, the Kubernetes cluster autoscaler and the charts the platform stack
installs). They are not part of this repository and are used under their publishers'
licenses, which you accept when you pull them. Most are permissive (Apache 2.0, BSD,
MIT, the PostgreSQL License), but not all:

- MongoDB Community Server (`mongo`, behind DocumentDB) is under the Server Side Public
  License (SSPL) v1.
- The Alpine-based images carry GPL software (BusyBox among others), as does the
  `alpine/socat` image the end-to-end tests use.
- Grafana (`grafana/grafana`) and Loki (`grafana/loki`) are under the GNU Affero General
  Public License v3.

Cotton Cloud runs them unmodified on your own machine. These licenses add obligations
if you modify that software or offer it as a service to others: read them before
doing either.

Cotton Cloud needs a Docker engine. Docker Desktop is free for personal use, education,
non-commercial open source projects and small businesses (fewer than 250 employees and
less than $10 million in yearly revenue); larger organizations need a paid Docker
subscription. OrbStack is free for personal, non-commercial use only: any commercial use
needs a paid license. Other engines that provide the Docker API have their own terms.

The OpenTofu providers the `platform/` stacks download (aws, helm, random) are under the
Mozilla Public License 2.0.

## Trademarks

Cotton Cloud is not affiliated with, endorsed by or sponsored by Amazon Web Services
or any other company named here. AWS, Amazon EKS, Amazon ECR, Amazon S3, Amazon RDS,
Amazon DocumentDB, Amazon ElastiCache, Amazon Route 53, AWS Systems Manager and the
other AWS names are trademarks of Amazon.com, Inc. or its affiliates. Kubernetes, Helm,
Prometheus, OpenTofu, Valkey and k3s are trademarks of The Linux Foundation. Docker,
MongoDB, PostgreSQL, Redis, Grafana, Loki, Alloy, Headlamp, OrbStack, Terraform, Agones, Traefik,
SeaweedFS, Horde, Perforce, Mac and macOS, and the other product names are trademarks
of their respective owners. They are used only to say which APIs and software Cotton Cloud is compatible with or runs.
