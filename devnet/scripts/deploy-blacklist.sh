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

for var in OP_CONTRACTS_IMAGE_TAG DOCKER_NETWORK OP_STACK_LOCAL_DIRECTORY SEQ_TYPE; do
  require_var "$var"
done

L2_ADMIN_PRIVATE_KEY="${XLAYER_BLACKLIST_L2_ADMIN_PRIVATE_KEY:-${OP_PROPOSER_PRIVATE_KEY:-}}"
if [ -z "$L2_ADMIN_PRIVATE_KEY" ]; then
  echo "ERROR: set XLAYER_BLACKLIST_L2_ADMIN_PRIVATE_KEY or OP_PROPOSER_PRIVATE_KEY"
  exit 1
fi

CONTRACTS_DIR="${XLAYER_BLACKLIST_CONTRACTS_DIR:-$OP_STACK_LOCAL_DIRECTORY/packages/contracts-bedrock}"
if [ ! -d "$CONTRACTS_DIR/src/blacklist" ]; then
  echo "ERROR: blacklist contracts not found at $CONTRACTS_DIR/src/blacklist"
  exit 1
fi

L2_BLACKLIST_ADDRESS="${XLAYER_BLACKLIST_CONTRACT_ADDRESS:-}"
L2_RPC_URL_DOCKER="${XLAYER_BLACKLIST_L2_RPC_URL_IN_DOCKER:-http://op-${SEQ_TYPE}-seq:8545}"
TEST_BLACKLIST_ADDRESS="0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC"
CACHE_SETTLE_SECS="${XLAYER_BLACKLIST_CACHE_SETTLE_SECS:-3}"

run_contracts() {
  docker run --rm \
    --network "$DOCKER_NETWORK" \
    -v "$CONTRACTS_DIR:/contracts-bedrock" \
    -w /contracts-bedrock \
    "$OP_CONTRACTS_IMAGE_TAG" \
    "$@"
}

run_cast() {
  run_contracts cast "$@"
}

extract_deployed_to() {
  jq -r '.deployedTo // empty'
}

lowercase() {
  printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

l2_code() {
  local address="$1"
  run_cast code "$address" --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null || echo "0x"
}

l2_code_exists() {
  local address="$1"
  local code
  code=$(l2_code "$address")
  [ "$code" != "0x" ] && [ -n "$code" ]
}

wait_for_l2_code() {
  local address="$1"
  local max_wait="${2:-180}"
  local elapsed=0

  echo "Waiting for L2 blacklist contract code at $address ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    if l2_code_exists "$address"; then
      echo "L2 blacklist contract code found at $address"
      return 0
    fi
    sleep 3
    elapsed=$((elapsed + 3))
  done

  echo "ERROR: timed out waiting for L2 blacklist contract code at $address"
  exit 1
}

wait_for_rpc() {
  local name="$1"
  local url="$2"
  local max_wait="${3:-180}"
  local elapsed=0

  echo "Waiting for $name RPC at $url ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    if run_cast block-number --rpc-url "$url" >/dev/null 2>&1; then
      echo "$name RPC is ready"
      return 0
    fi
    sleep 3
    elapsed=$((elapsed + 3))
  done

  echo "ERROR: timed out waiting for $name RPC"
  exit 1
}

wait_for_blacklisted() {
  local account="$1"
  local expected="$2"
  local max_wait="${3:-180}"
  local elapsed=0

  echo "Waiting for L2 blacklist isBlacklisted($account) == $expected ..."
  while [ "$elapsed" -lt "$max_wait" ]; do
    local value
    value=$(run_cast call "$L2_BLACKLIST_ADDRESS" \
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

update_env_var() {
  local key="$1"
  local value="$2"
  if grep -q "^${key}=" .env; then
    sed_inplace "s|^${key}=.*|${key}=${value}|" .env
  else
    printf '\n%s=%s\n' "$key" "$value" >> .env
  fi
}

deploy_l2_blacklist() {
  echo "Deploying L2 blacklist contract"
  echo "  L2 admin address:        $L2_ADMIN_ADDRESS"
  echo "  L2 RPC:                  $L2_RPC_URL_DOCKER"

  local output deployed_to
  output=$(run_contracts forge create --json --broadcast --legacy \
    --rpc-url "$L2_RPC_URL_DOCKER" \
    --private-key "$L2_ADMIN_PRIVATE_KEY" \
    src/blacklist/BlacklistRegistry.sol:BlacklistRegistry \
    --constructor-args "$L2_ADMIN_ADDRESS")

  deployed_to=$(echo "$output" | extract_deployed_to)
  if [ -z "$deployed_to" ] || [ "$deployed_to" = "null" ]; then
    echo "ERROR: L2 blacklist contract deployment failed"
    echo "$output"
    exit 1
  fi

  L2_BLACKLIST_ADDRESS="$deployed_to"
}

wait_for_rpc "L2" "$L2_RPC_URL_DOCKER"

L2_ADMIN_ADDRESS=$(run_cast wallet address --private-key "$L2_ADMIN_PRIVATE_KEY" | tail -n 1)

if [ -z "$L2_BLACKLIST_ADDRESS" ]; then
  deploy_l2_blacklist
elif ! l2_code_exists "$L2_BLACKLIST_ADDRESS"; then
  echo "Configured XLAYER_BLACKLIST_CONTRACT_ADDRESS has no code on current L2: $L2_BLACKLIST_ADDRESS"
  echo "Deploying a fresh L2 blacklist contract and updating .env ..."
  L2_BLACKLIST_ADDRESS=""
  deploy_l2_blacklist
fi

wait_for_l2_code "$L2_BLACKLIST_ADDRESS"

CONTRACT_ADMIN=$(run_cast call "$L2_BLACKLIST_ADDRESS" \
  "ADMIN()(address)" \
  --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null | tail -n 1 || true)
if [ -n "$CONTRACT_ADMIN" ] && [ "$CONTRACT_ADMIN" != "$L2_ADMIN_ADDRESS" ]; then
  if [ "$(lowercase "$CONTRACT_ADMIN")" != "$(lowercase "$L2_ADMIN_ADDRESS")" ]; then
    echo "ERROR: L2 blacklist contract admin is $CONTRACT_ADMIN, but admin key resolves to $L2_ADMIN_ADDRESS"
    exit 1
  fi
fi

echo "Configuring L2 blacklist contract"
echo "  L2 blacklist contract:   $L2_BLACKLIST_ADDRESS"
echo "  L2 admin address:        $L2_ADMIN_ADDRESS"
echo "  L2 RPC:                  $L2_RPC_URL_DOCKER"
echo "  Seed test address:       $TEST_BLACKLIST_ADDRESS"

update_env_var "XLAYER_BLACKLIST_CONTRACT_ADDRESS" "$L2_BLACKLIST_ADDRESS"

echo "Updated .env:"
echo "  XLAYER_BLACKLIST_CONTRACT_ADDRESS=$L2_BLACKLIST_ADDRESS"

echo "Seeding test blacklist address on L2: $TEST_BLACKLIST_ADDRESS"

CURRENT_BLACKLISTED=$(run_cast call "$L2_BLACKLIST_ADDRESS" \
  "isBlacklisted(address)(bool)" "$TEST_BLACKLIST_ADDRESS" \
  --rpc-url "$L2_RPC_URL_DOCKER" 2>/dev/null | tail -n 1 || echo "false")
if [ "$CURRENT_BLACKLISTED" = "true" ]; then
  echo "Test address is already blacklisted on L2; removing first so the add emits a fresh event..."
  run_cast send "$L2_BLACKLIST_ADDRESS" \
    "remove(address[])" "[$TEST_BLACKLIST_ADDRESS]" \
    --rpc-url "$L2_RPC_URL_DOCKER" \
    --private-key "$L2_ADMIN_PRIVATE_KEY" \
    --legacy >/dev/null
  wait_for_blacklisted "$TEST_BLACKLIST_ADDRESS" "false"
fi

run_cast send "$L2_BLACKLIST_ADDRESS" \
  "add(address[])" "[$TEST_BLACKLIST_ADDRESS]" \
  --rpc-url "$L2_RPC_URL_DOCKER" \
  --private-key "$L2_ADMIN_PRIVATE_KEY" \
  --legacy >/dev/null
wait_for_blacklisted "$TEST_BLACKLIST_ADDRESS" "true"

if [ "$CACHE_SETTLE_SECS" -gt 0 ]; then
  echo "Waiting ${CACHE_SETTLE_SECS}s for committed-log cache to observe the event..."
  sleep "$CACHE_SETTLE_SECS"
fi

echo "L2 blacklist contract setup complete"
