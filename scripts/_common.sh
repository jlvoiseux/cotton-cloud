#!/usr/bin/env bash
# Shared setup for start_sample.sh and smoke.sh — not meant to be run directly.

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
INFRA_DIR="$REPO_ROOT/third_party/amazon-ecs-fullstack-app-terraform/Infrastructure"
BIN="$REPO_ROOT/cotton_cloud"
CC_PID=""
WORK_DIR=""

cleanup() {
    echo ""
    echo "==> Cleaning up..."

    if [[ -n "$WORK_DIR" ]] && [[ -d "$WORK_DIR/.terraform" ]]; then
        echo "    Running tofu destroy..."
        (cd "$WORK_DIR" && tofu destroy -auto-approve -no-color 2>/dev/null) || true
    fi

    if [[ -n "$CC_PID" ]] && kill -0 "$CC_PID" 2>/dev/null; then
        echo "    Stopping cotton_cloud..."
        kill "$CC_PID"
        wait "$CC_PID" 2>/dev/null || true
    fi

    docker ps -a -q --filter name=cotton- 2>/dev/null | xargs -r docker rm -f 2>/dev/null || true
    docker network ls --filter name=cotton- --format '{{.Name}}' 2>/dev/null | xargs -r docker network rm 2>/dev/null || true

    if [[ -n "$WORK_DIR" ]] && [[ -d "$WORK_DIR" ]]; then
        rm -rf "$WORK_DIR"
    fi

    echo "    Done."
}

check_endpoint() {
    local label="$1" url="$2"
    for i in $(seq 1 30); do
        if curl -sf --max-time 5 "$url" >/dev/null 2>&1; then
            echo "    $label: ready (after ${i} attempts)"
            return 0
        fi
        sleep 2
    done
    echo "    $label: not reachable after 30 attempts"
    return 1
}

# Build, start cotton_cloud, run tofu apply, and export CLIENT_URL / SERVER_URL.
start_sample() {
    trap cleanup EXIT

    echo "==> Building cotton_cloud..."
    cd "$REPO_ROOT"
    go build ./cmd/cotton_cloud

    echo "==> Preparing working directory..."
    WORK_DIR="$(mktemp -d)"
    for entry in "$INFRA_DIR"/*; do
        name="$(basename "$entry")"
        if [[ -d "$entry" ]]; then
            ln -s "$entry" "$WORK_DIR/$name"
        else
            cp "$entry" "$WORK_DIR/$name"
        fi
    done
    rm -f "$WORK_DIR/provider_override.tf" "$WORK_DIR/terraform.tfvars"
    rm -f "$WORK_DIR/terraform.tfstate" "$WORK_DIR/terraform.tfstate.backup"
    rm -rf "$WORK_DIR/.terraform" "$WORK_DIR/.terraform.lock.hcl"
    [[ -f "$INFRA_DIR/.terraform.lock.hcl" ]] && cp "$INFRA_DIR/.terraform.lock.hcl" "$WORK_DIR/"

    echo "    Working directory: $WORK_DIR"

    echo "==> Starting cotton_cloud..."
    "$BIN" --source-dir="$REPO_ROOT/third_party/amazon-ecs-fullstack-app-terraform" &
    CC_PID=$!

    echo "==> Waiting for cotton_cloud to be ready on port 4566..."
    for i in $(seq 1 30); do
        if curl -so /dev/null --max-time 1 http://localhost:4566/ 2>/dev/null; then
            echo "    Ready after ${i}s"
            break
        fi
        if ! kill -0 "$CC_PID" 2>/dev/null; then
            echo "ERROR: cotton_cloud exited prematurely"
            exit 1
        fi
        sleep 1
    done

    if ! kill -0 "$CC_PID" 2>/dev/null; then
        echo "FAIL: cotton_cloud is not running"
        exit 1
    fi

    echo "==> Generating provider overrides..."
    "$BIN" gen-override --output-dir="$WORK_DIR"

    if [[ ! -f "$WORK_DIR/provider_override.tf" ]]; then
        echo "FAIL: provider_override.tf not created"
        exit 1
    fi
    if [[ ! -f "$WORK_DIR/terraform.tfvars" ]]; then
        echo "FAIL: terraform.tfvars not created"
        exit 1
    fi
    echo "    provider_override.tf and terraform.tfvars written"

    cd "$WORK_DIR"

    echo "==> Running tofu init..."
    tofu init -no-color

    echo "==> Running tofu apply..."
    tofu apply -auto-approve -no-color -parallelism=2

    echo ""
    echo "==> Reading endpoints from tofu outputs..."
    # The tofu outputs use the Docker gateway IP for container-to-host communication.
    # For host access, we extract the port and use localhost instead.
    APP_OUTPUT="$(tofu output -raw application_url)"
    SWAGGER_OUTPUT="$(tofu output -raw swagger_endpoint)"
    CLIENT_URL="http://localhost:${APP_OUTPUT##*:}"
    SERVER_URL="http://localhost:${SWAGGER_OUTPUT##*:}"
}
