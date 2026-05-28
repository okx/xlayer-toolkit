#!/bin/bash
set -euo pipefail

PWD_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$PWD_DIR"

source .env

sed_inplace() {
  if [[ "$OSTYPE" == "darwin"* ]]; then
    sed -i '' "$@"
  else
    sed -i "$@"
  fi
}

require_var() {
  local name="$1"
  if [ -z "${!name:-}" ]; then
    echo "ERROR: missing env var: $name"
    exit 1
  fi
}

for var in OP_CONTRACTS_IMAGE_TAG DOCKER_NETWORK OP_STACK_LOCAL_DIRECTORY DEPLOYER_PRIVATE_KEY \
  DEPLOYER_ADDRESS ADMIN_OWNER_ADDRESS OPTIMISM_PORTAL_PROXY_ADDRESS L1_RPC_URL_IN_DOCKER SEQ_TYPE; do
  require_var "$var"
done

CONTRACTS_DIR="${XLAYER_BLACKLIST_CONTRACTS_DIR:-$OP_STACK_LOCAL_DIRECTORY/packages/contracts-bedrock}"
if [ ! -d "$CONTRACTS_DIR/src/blacklist" ]; then
  echo "ERROR: blacklist contracts not found at $CONTRACTS_DIR/src/blacklist"
  exit 1
fi

L2_RPC_URL_DOCKER="${XLAYER_BLACKLIST_L2_RPC_URL_IN_DOCKER:-http://op-${SEQ_TYPE}-seq:8545}"
DEPOSIT_GAS_LIMIT="${XLAYER_BLACKLIST_DEPOSIT_GAS_LIMIT:-500000}"
TEST_BLACKLIST_ADDRESS="0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC"

run_contracts() {
  docker run --rm \
    --network "$DOCKER_NETWORK" \
    -v "$CONTRACTS_DIR:/contracts-bedrock" \
    -w /contracts-bedrock \
    "$OP_CONTRACTS_IMAGE_TAG" \
    "$@"
}

wait_for_rpc() {
  local name="$1"
  local url="$2"
  local max_wait="${3:-180}"
  local elapsed=0

  echo "Waiting for $name RPC at $url ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    if run_contracts cast block-number --rpc-url "$url" >/dev/null 2>&1; then
      echo "$name RPC is ready"
      return 0
    fi
    sleep 3
    elapsed=$((elapsed + 3))
  done

  echo "ERROR: timed out waiting for $name RPC"
  exit 1
}

extract_deployed_to() {
  jq -r '.deployedTo // empty'
}

lowercase() {
  printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

apply_l1_to_l2_alias() {
  python3 - "$1" <<'PY'
import sys

address = int(sys.argv[1], 16)
offset = int("1111000000000000000000000000000000001111", 16)
print(f"0x{(address + offset) % (1 << 160):040x}")
PY
}

wait_for_l2_code() {
  local address="$1"
  local max_wait="${2:-180}"
  local elapsed=0

  echo "Waiting for L2 contract code at $address ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    local code
    code=$(run_contracts cast code "$address" --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null || echo "0x")
    if [ "$code" != "0x" ] && [ -n "$code" ]; then
      echo "L2 contract code found at $address"
      return 0
    fi
    sleep 3
    elapsed=$((elapsed + 3))
  done

  echo "ERROR: timed out waiting for L2 contract code at $address"
  exit 1
}

wait_for_blacklisted() {
  local account="$1"
  local expected="$2"
  local max_wait="${3:-180}"
  local elapsed=0

  echo "Waiting for L2 mirror isBlacklisted($account) == $expected ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    local value
    value=$(run_contracts cast call "$L2_MIRROR" \
      "isBlacklisted(address)(bool)" "$account" \
      --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null | tail -n 1 || echo "false")
    if [ "$value" = "$expected" ]; then
      echo "Mirror state updated: $account => $expected"
      return 0
    fi
    sleep 3
    elapsed=$((elapsed + 3))
  done

  echo "ERROR: timed out waiting for mirror blacklist state"
  exit 1
}

wait_for_rpc "L1" "$L1_RPC_URL_IN_DOCKER"
wait_for_rpc "L2" "$L2_RPC_URL_DOCKER"

L1_DEPLOYER_NONCE=$(run_contracts cast nonce "$DEPLOYER_ADDRESS" --rpc-url "$L1_RPC_URL_IN_DOCKER" | tail -n 1)
PREDICTED_L1_REGISTRY=$(run_contracts cast compute-address --nonce "$L1_DEPLOYER_NONCE" "$DEPLOYER_ADDRESS" | awk '{print $3}')
PREDICTED_L1_REGISTRY_ALIAS=$(apply_l1_to_l2_alias "$PREDICTED_L1_REGISTRY")
PREDICTED_L2_MIRROR=$(run_contracts cast compute-address --nonce 0 "$PREDICTED_L1_REGISTRY_ALIAS" | awk '{print $3}')

echo "Deploying blacklist contracts"
echo "  L1 registry admin:        $ADMIN_OWNER_ADDRESS"
echo "  L1 OptimismPortal:       $OPTIMISM_PORTAL_PROXY_ADDRESS"
echo "  L1 deployer nonce:       $L1_DEPLOYER_NONCE"
echo "  Predicted L1 registry:   $PREDICTED_L1_REGISTRY"
echo "  Predicted L1 alias:      $PREDICTED_L1_REGISTRY_ALIAS"
echo "  Predicted L2 mirror:     $PREDICTED_L2_MIRROR"
echo "  Deposit gas limit:       $DEPOSIT_GAS_LIMIT"

L1_OUTPUT=$(run_contracts forge create --json --broadcast --legacy \
  --rpc-url "$L1_RPC_URL_IN_DOCKER" \
  --private-key "$DEPLOYER_PRIVATE_KEY" \
  src/blacklist/L1BlacklistRegistry.sol:L1BlacklistRegistry \
  --constructor-args "$OPTIMISM_PORTAL_PROXY_ADDRESS" "$PREDICTED_L2_MIRROR" "$ADMIN_OWNER_ADDRESS" "$DEPOSIT_GAS_LIMIT")

L1_REGISTRY=$(echo "$L1_OUTPUT" | extract_deployed_to)
if [ -z "$L1_REGISTRY" ] || [ "$L1_REGISTRY" = "null" ]; then
  echo "ERROR: L1BlacklistRegistry deployment failed"
  echo "$L1_OUTPUT"
  exit 1
fi
echo "L1BlacklistRegistry deployed at $L1_REGISTRY"

if [ "$(lowercase "$L1_REGISTRY")" != "$(lowercase "$PREDICTED_L1_REGISTRY")" ]; then
  echo "ERROR: predicted L1 registry $PREDICTED_L1_REGISTRY but deployed $L1_REGISTRY"
  exit 1
fi

MIRROR_BYTECODE=$(run_contracts forge inspect src/blacklist/L2BlacklistMirror.sol:L2BlacklistMirror bytecode | tail -n 1)
MIRROR_CONSTRUCTOR_ARGS=$(run_contracts cast abi-encode "constructor(address)" "$L1_REGISTRY" | tail -n 1)
MIRROR_INIT_CODE="${MIRROR_BYTECODE}${MIRROR_CONSTRUCTOR_ARGS#0x}"

echo "Depositing L2BlacklistMirror creation transaction through L1 registry..."
run_contracts cast send "$L1_REGISTRY" \
  "deployMirror(bytes)" "$MIRROR_INIT_CODE" \
  --rpc-url "$L1_RPC_URL_IN_DOCKER" \
  --private-key "$DEPLOYER_PRIVATE_KEY" \
  --legacy >/dev/null

L2_MIRROR="$PREDICTED_L2_MIRROR"
wait_for_l2_code "$L2_MIRROR"

L2_ALIAS=$(run_contracts cast call "$L2_MIRROR" "L1_REGISTRY_ALIAS()(address)" --rpc-url "$L2_RPC_URL_DOCKER" | tail -n 1)
echo "L1 registry alias on L2: $L2_ALIAS"

update_env_var() {
  local key="$1"
  local value="$2"
  if grep -q "^${key}=" .env; then
    sed_inplace "s|^${key}=.*|${key}=${value}|" .env
  else
    printf '\n%s=%s\n' "$key" "$value" >> .env
  fi
}

update_env_var "XLAYER_BLACKLIST_L1_REGISTRY_ADDRESS" "$L1_REGISTRY"
update_env_var "XLAYER_BLACKLIST_MIRROR_ADDRESS" "$L2_MIRROR"

echo "Updated .env:"
echo "  XLAYER_BLACKLIST_L1_REGISTRY_ADDRESS=$L1_REGISTRY"
echo "  XLAYER_BLACKLIST_MIRROR_ADDRESS=$L2_MIRROR"

if [ "${XLAYER_BLACKLIST_RESTART_RETH:-true}" = "true" ]; then
  echo "Restarting reth execution nodes so they pick up the mirror address..."
  docker compose up -d --force-recreate "op-${SEQ_TYPE}-seq"
  if [ "${LAUNCH_RPC_NODE:-false}" = "true" ] && [ "${RPC_TYPE:-}" = "reth" ]; then
    docker compose up -d --force-recreate op-reth-rpc
  fi
  wait_for_rpc "L2" "$L2_RPC_URL_DOCKER"
fi

if [ -n "$TEST_BLACKLIST_ADDRESS" ]; then
  echo "Seeding test blacklist address through L1 registry: $TEST_BLACKLIST_ADDRESS"

  CURRENT_BLACKLISTED=$(run_contracts cast call "$L2_MIRROR" \
    "isBlacklisted(address)(bool)" "$TEST_BLACKLIST_ADDRESS" \
    --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null | tail -n 1 || echo "false")
  if [ "$CURRENT_BLACKLISTED" = "true" ]; then
    echo "Test address is already blacklisted on L2; removing first so the add emits a fresh event..."
    run_contracts cast send "$L1_REGISTRY" \
      "removeBatch(address[])" "[$TEST_BLACKLIST_ADDRESS]" \
      --rpc-url "$L1_RPC_URL_IN_DOCKER" \
      --private-key "$DEPLOYER_PRIVATE_KEY" \
      --legacy >/dev/null
    wait_for_blacklisted "$TEST_BLACKLIST_ADDRESS" "false"
  fi

  run_contracts cast send "$L1_REGISTRY" \
    "addBatch(address[])" "[$TEST_BLACKLIST_ADDRESS]" \
    --rpc-url "$L1_RPC_URL_IN_DOCKER" \
    --private-key "$DEPLOYER_PRIVATE_KEY" \
    --legacy >/dev/null
  wait_for_blacklisted "$TEST_BLACKLIST_ADDRESS" "true"
fi

echo "Blacklist deployment complete"
