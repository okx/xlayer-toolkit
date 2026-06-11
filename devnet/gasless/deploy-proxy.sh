#!/bin/bash
set -e
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/constants.sh"
source "$SCRIPT_DIR/../.env"

L2_RPC_URL="${L2_RPC_URL:-http://localhost:8123}"
GASLESS_OWNER_PRIVATE_KEY="${GASLESS_OWNER_PRIVATE_KEY:-0xa267530f49f8280200edf313ee7af6b827f2a8bce2897751d06a843f644967b1}"

echo "🔧 Deploying GaslessWhitelist proxy..."

# Wait for L2 RPC readiness (60s timeout)
TIMEOUT=60
ELAPSED=0
while [ $ELAPSED -lt $TIMEOUT ]; do
  if cast chain-id --rpc-url "$L2_RPC_URL" > /dev/null 2>&1; then
    break
  fi
  sleep 2
  ELAPSED=$((ELAPSED + 2))
done
if [ $ELAPSED -ge $TIMEOUT ]; then
  echo "❌ L2 RPC timeout after ${TIMEOUT}s"
  exit 1
fi

# Verify CREATE2 factory exists
FACTORY_CODE=$(cast code "$CREATE2_FACTORY_ADDR" --rpc-url "$L2_RPC_URL")
if [ "$FACTORY_CODE" = "0x" ] || [ -z "$FACTORY_CODE" ]; then
  echo "❌ CREATE2 factory not found at $CREATE2_FACTORY_ADDR"
  exit 1
fi

# Idempotency check
PROXY_CODE=$(cast code "$GASLESS_PROXY_ADDR" --rpc-url "$L2_RPC_URL")
if [ "$PROXY_CODE" != "0x" ] && [ -n "$PROXY_CODE" ]; then
  echo "✅ Proxy already deployed at $GASLESS_PROXY_ADDR — skipping"
  exit 0
fi

if [ -z "$GASLESS_CONTRACTS_DIR" ]; then
  echo "❌ GASLESS_CONTRACTS_DIR not set"
  exit 1
fi
if ! command -v forge &> /dev/null; then
  echo "❌ forge not found in PATH"
  exit 1
fi

cd "$GASLESS_CONTRACTS_DIR"
forge script script/Deploy.s.sol:DeployScript \
  --rpc-url "$L2_RPC_URL" --private-key "$GASLESS_OWNER_PRIVATE_KEY" --broadcast

echo "✅ GaslessWhitelist proxy deployed at $GASLESS_PROXY_ADDR"
