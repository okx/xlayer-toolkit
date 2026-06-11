#!/bin/bash
set -e
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/constants.sh"
source "$SCRIPT_DIR/../.env"

L2_RPC_URL="${L2_RPC_URL:-http://localhost:8123}"
GASLESS_OWNER_PRIVATE_KEY="${GASLESS_OWNER_PRIVATE_KEY:-0xa267530f49f8280200edf313ee7af6b827f2a8bce2897751d06a843f644967b1}"

if [ "${CONTRACT_ALLOW_GASLESS:-false}" != "true" ]; then
  echo "CONTRACT_ALLOW_GASLESS not true, skipping gasless enablement"
  exit 0
fi

echo "🔧 Enabling gasless on contract..."
"$SCRIPT_DIR/deploy-proxy.sh"

ACTUAL_CODE=$(cast code "$GASLESS_PROXY_ADDR" --rpc-url "$L2_RPC_URL")
if [ "$ACTUAL_CODE" = "0x" ] || [ -z "$ACTUAL_CODE" ]; then
  echo "❌ Address mismatch: proxy not found at expected=$GASLESS_PROXY_ADDR"
  exit 1
fi

cast send --rpc-url "$L2_RPC_URL" --private-key "$GASLESS_OWNER_PRIVATE_KEY" \
  "$GASLESS_PROXY_ADDR" "setGaslessEnabled(bool)" true

echo "✅ Gasless enabled on $GASLESS_PROXY_ADDR"
