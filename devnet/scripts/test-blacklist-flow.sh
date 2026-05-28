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

for var in OP_CONTRACTS_IMAGE_TAG DOCKER_NETWORK OP_STACK_LOCAL_DIRECTORY DEPLOYER_PRIVATE_KEY \
  OP_PROPOSER_PRIVATE_KEY XLAYER_BLACKLIST_L1_REGISTRY_ADDRESS XLAYER_BLACKLIST_MIRROR_ADDRESS \
  L1_RPC_URL_IN_DOCKER SEQ_TYPE; do
  require_var "$var"
done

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

  echo "Waiting for L2 mirror isBlacklisted($account) == $expected ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    local value
    value=$(run_contracts cast call "$XLAYER_BLACKLIST_MIRROR_ADDRESS" \
      "isBlacklisted(address)(bool)" "$account" \
      --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null | tail -n 1 || echo "false")
    if [ "$value" = "$expected" ]; then
      echo "Mirror state updated: $account => $expected"
      return 0
    fi
    sleep 3
    elapsed=$((elapsed + 3))
  done

  echo "ERROR: timed out waiting for mirror state"
  exit 1
}

echo "Blacklist contract flow test"
echo "  L1 registry: $XLAYER_BLACKLIST_L1_REGISTRY_ADDRESS"
echo "  L2 mirror:   $XLAYER_BLACKLIST_MIRROR_ADDRESS"
echo "  Account:     $BLACKLISTED_ADDRESS"

echo "Checking direct L2 mirror calls are rejected..."
set +e
DIRECT_OUTPUT=$(run_contracts cast send "$XLAYER_BLACKLIST_MIRROR_ADDRESS" \
  "addBatch(address[])" "[$BLACKLISTED_ADDRESS]" \
  --rpc-url "$L2_RPC_URL_DOCKER" \
  --private-key "$OP_PROPOSER_PRIVATE_KEY" \
  --legacy 2>&1)
DIRECT_STATUS=$?
set -e
if [ "$DIRECT_STATUS" -eq 0 ]; then
  echo "ERROR: direct L2 mirror call unexpectedly succeeded"
  echo "$DIRECT_OUTPUT"
  exit 1
fi
echo "Direct L2 mirror call rejected as expected"

echo "Sending L1 registry addBatch deposit..."
run_contracts cast send "$XLAYER_BLACKLIST_L1_REGISTRY_ADDRESS" \
  "addBatch(address[])" "[$BLACKLISTED_ADDRESS]" \
  --rpc-url "$L1_RPC_URL_IN_DOCKER" \
  --private-key "$DEPLOYER_PRIVATE_KEY" \
  --legacy >/dev/null

wait_for_blacklisted "$BLACKLISTED_ADDRESS" "true"

echo "Sending L1 registry removeBatch deposit..."
run_contracts cast send "$XLAYER_BLACKLIST_L1_REGISTRY_ADDRESS" \
  "removeBatch(address[])" "[$BLACKLISTED_ADDRESS]" \
  --rpc-url "$L1_RPC_URL_IN_DOCKER" \
  --private-key "$DEPLOYER_PRIVATE_KEY" \
  --legacy >/dev/null

wait_for_blacklisted "$BLACKLISTED_ADDRESS" "false"

echo "Blacklist contract flow test passed"
