#!/bin/bash
set -euo pipefail

PWD_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$PWD_DIR"

source .env

require_var() {
  local name="$1"
  if [ -z "${!name:-}" ]; then
    echo "ERROR: missing env var: $name"
    exit 1
  fi
}

for var in OP_CONTRACTS_IMAGE_TAG DOCKER_NETWORK OP_STACK_LOCAL_DIRECTORY SEQ_TYPE \
  XLAYER_BLACKLIST_CONTRACT_ADDRESS; do
  require_var "$var"
done

L2_ADMIN_PRIVATE_KEY="${XLAYER_BLACKLIST_L2_ADMIN_PRIVATE_KEY:-${OP_PROPOSER_PRIVATE_KEY:-}}"
if [ -z "$L2_ADMIN_PRIVATE_KEY" ]; then
  echo "ERROR: set XLAYER_BLACKLIST_L2_ADMIN_PRIVATE_KEY or OP_PROPOSER_PRIVATE_KEY"
  exit 1
fi

CONTRACTS_DIR="${XLAYER_BLACKLIST_CONTRACTS_DIR:-$OP_STACK_LOCAL_DIRECTORY/packages/contracts-bedrock}"
L2_RPC_URL_DOCKER="${XLAYER_BLACKLIST_L2_RPC_URL_IN_DOCKER:-http://op-${SEQ_TYPE}-seq:8545}"
BLACKLISTED_ADDRESS="${1:-0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC}"

run_contracts() {
  docker run --rm \
    --network "$DOCKER_NETWORK" \
    -v "$CONTRACTS_DIR:/contracts-bedrock" \
    -w /contracts-bedrock \
    "$OP_CONTRACTS_IMAGE_TAG" \
    "$@"
}

wait_for_blacklisted() {
  local account="$1"
  local expected="$2"
  local max_wait="${3:-180}"
  local elapsed=0

  echo "Waiting for L2 blacklist isBlacklisted($account) == $expected ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    local value
    value=$(run_contracts cast call "$XLAYER_BLACKLIST_CONTRACT_ADDRESS" \
      "isBlacklisted(address)(bool)" "$account" \
      --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null | tail -n 1 || echo "false")
    if [ "$value" = "$expected" ]; then
      echo "L2 blacklist state updated: $account => $expected"
      return 0
    fi
    sleep 3
    elapsed=$((elapsed + 3))
  done

  echo "ERROR: timed out waiting for L2 blacklist state"
  exit 1
}

echo "L2 blacklist contract flow test"
echo "  L2 contract: $XLAYER_BLACKLIST_CONTRACT_ADDRESS"
echo "  Account:     $BLACKLISTED_ADDRESS"

CURRENT_BLACKLISTED=$(run_contracts cast call "$XLAYER_BLACKLIST_CONTRACT_ADDRESS" \
  "isBlacklisted(address)(bool)" "$BLACKLISTED_ADDRESS" \
  --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null | tail -n 1 || echo "false")
if [ "$CURRENT_BLACKLISTED" = "true" ]; then
  echo "Removing existing blacklist entry..."
  run_contracts cast send "$XLAYER_BLACKLIST_CONTRACT_ADDRESS" \
    "remove(address[])" "[$BLACKLISTED_ADDRESS]" \
    --rpc-url "$L2_RPC_URL_DOCKER" \
    --private-key "$L2_ADMIN_PRIVATE_KEY" \
    --legacy >/dev/null
  wait_for_blacklisted "$BLACKLISTED_ADDRESS" "false"
fi

echo "Adding blacklist entry..."
run_contracts cast send "$XLAYER_BLACKLIST_CONTRACT_ADDRESS" \
  "add(address[])" "[$BLACKLISTED_ADDRESS]" \
  --rpc-url "$L2_RPC_URL_DOCKER" \
  --private-key "$L2_ADMIN_PRIVATE_KEY" \
  --legacy >/dev/null
wait_for_blacklisted "$BLACKLISTED_ADDRESS" "true"

echo "Removing blacklist entry..."
run_contracts cast send "$XLAYER_BLACKLIST_CONTRACT_ADDRESS" \
  "remove(address[])" "[$BLACKLISTED_ADDRESS]" \
  --rpc-url "$L2_RPC_URL_DOCKER" \
  --private-key "$L2_ADMIN_PRIVATE_KEY" \
  --legacy >/dev/null
wait_for_blacklisted "$BLACKLISTED_ADDRESS" "false"

echo "L2 blacklist contract flow test passed"
