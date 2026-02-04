#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
go test -v -timeout 10m ./tests/integration/...
