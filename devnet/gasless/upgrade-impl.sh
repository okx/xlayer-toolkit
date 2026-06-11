#!/bin/bash
set -e
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/constants.sh"
source "$SCRIPT_DIR/../.env"

L2_RPC_URL="${L2_RPC_URL:-http://localhost:8123}"
GASLESS_OWNER_PRIVATE_KEY="${GASLESS_OWNER_PRIVATE_KEY:-0xa267530f49f8280200edf313ee7af6b827f2a8bce2897751d06a843f644967b1}"

echo "🔧 Upgrading GaslessWhitelist implementation..."

TIMEOUT=60
ELAPSED=0
while [ $ELAPSED -lt $TIMEOUT ]; do
  if cast chain-id --rpc-url "$L2_RPC_URL" > /dev/null 2>&1; then break; fi
  sleep 2
  ELAPSED=$((ELAPSED + 2))
done
if [ $ELAPSED -ge $TIMEOUT ]; then echo "❌ L2 RPC timeout"; exit 1; fi

PROXY_CODE=$(cast code "$GASLESS_PROXY_ADDR" --rpc-url "$L2_RPC_URL")
if [ "$PROXY_CODE" = "0x" ] || [ -z "$PROXY_CODE" ]; then
  echo "❌ Proxy not found at $GASLESS_PROXY_ADDR"; exit 1
fi

ADMIN_SLOT="0xb53127684a568b3173ae13b9f8a6016e243e63b6e8ee1178d6a717850b5d6103"
PROXY_ADMIN=$(cast storage "$GASLESS_PROXY_ADDR" "$ADMIN_SLOT" --rpc-url "$L2_RPC_URL")

if [ -z "$GASLESS_CONTRACTS_DIR" ]; then echo "❌ GASLESS_CONTRACTS_DIR not set"; exit 1; fi

cd "$GASLESS_CONTRACTS_DIR"
NEW_IMPL=$(forge create --rpc-url "$L2_RPC_URL" --private-key "$GASLESS_OWNER_PRIVATE_KEY" \
  src/GaslessWhitelist.sol:GaslessWhitelist --json | jq -r '.deployedTo')

REINIT_DATA=""
if [ -n "${REINIT_SIGNATURE}" ]; then
  REINIT_DATA=$(cast calldata "$REINIT_SIGNATURE")
fi

cast send --rpc-url "$L2_RPC_URL" --private-key "$GASLESS_OWNER_PRIVATE_KEY" \
  "$PROXY_ADMIN" "upgradeAndCall(address,address,bytes)" \
  "$GASLESS_PROXY_ADDR" "$NEW_IMPL" "$REINIT_DATA"

IMPL_SLOT="0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc"
ACTUAL_IMPL=$(cast storage "$GASLESS_PROXY_ADDR" "$IMPL_SLOT" --rpc-url "$L2_RPC_URL")
echo "✅ Implementation upgraded: new impl=$NEW_IMPL (slot=$ACTUAL_IMPL)"
