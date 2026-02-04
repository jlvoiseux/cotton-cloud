#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/_common.sh"

start_sample

echo "==> Waiting for containers to start..."
check_endpoint "Client app ($CLIENT_URL)" "$CLIENT_URL" || true
check_endpoint "Server API ($SERVER_URL)" "$SERVER_URL" || true

echo ""
echo "============================================"
echo "  Sample app is running!"
echo ""
echo "  Client:   $CLIENT_URL"
echo "  Server:   $SERVER_URL"
echo "============================================"
echo ""
echo "Press Ctrl+C to stop and clean up."
wait "$CC_PID"
