#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/_common.sh"

start_sample

# Derive the server base URL (SERVER_URL points to /api/docs)
SERVER_BASE="${SERVER_URL%/api/docs}"

echo "==> Verifying endpoints..."
check_endpoint "Client app ($CLIENT_URL)" "$CLIENT_URL" || { echo "FAIL: client not reachable"; echo "      Response: $(curl -s --max-time 5 "$CLIENT_URL" 2>&1 | head -c 500)"; exit 1; }
check_endpoint "Server API ($SERVER_URL)" "$SERVER_URL" || { echo "FAIL: server API docs not reachable"; echo "      Response: $(curl -s --max-time 5 "$SERVER_URL" 2>&1 | head -c 500)"; exit 1; }
check_endpoint "Server getAllProducts ($SERVER_BASE/api/getAllProducts)" "$SERVER_BASE/api/getAllProducts" || { echo "FAIL: getAllProducts not reachable"; echo "      Response: $(curl -sv --max-time 5 "$SERVER_BASE/api/getAllProducts" 2>&1 | head -c 500)"; exit 1; }

echo "==> Checking getAllProducts response body..."
echo "    $(curl -s --max-time 5 "$SERVER_BASE/api/getAllProducts" 2>/dev/null)"

echo "==> Verifying API returns JSON (not HTML from SPA fallback)..."
API_CONTENT_TYPE=$(curl -s -o /dev/null -w "%{content_type}" --max-time 5 "$SERVER_BASE/api/getAllProducts" 2>/dev/null || true)
if [[ "$API_CONTENT_TYPE" != *"json"* && "$API_CONTENT_TYPE" != *"application/json"* ]]; then
    echo "FAIL: getAllProducts returned content-type '$API_CONTENT_TYPE' instead of JSON"
    echo "      Response body: $(curl -s --max-time 5 "$SERVER_BASE/api/getAllProducts" 2>/dev/null | head -c 200)"
    exit 1
fi
echo "    getAllProducts content-type: $API_CONTENT_TYPE"

echo "==> Verifying SPA routing (client /main should not 404)..."
HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" --max-time 5 "$CLIENT_URL/main" 2>/dev/null || true)
if [[ "$HTTP_CODE" == "404" ]]; then
    echo "FAIL: client SPA route /main returned 404 (nginx try_files not configured)"
    exit 1
fi
echo "    Client /main returned $HTTP_CODE"

echo ""
echo "==> Smoke test passed"
