#!/bin/bash
set -e
set -a
source .env
set +a

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Ensure local JWT secrets exist (gitignored, generated at runtime — never committed)
"$SCRIPT_DIR/scripts/generate-jwt-secrets.sh"

# .env's COMPOSE_FILE references docker-compose.cluster.yml, which is only
# generated later by 3-op-init.sh. This is the first script in the pipeline
# to call `docker compose`, so generate it now if it doesn't exist yet —
# 3-op-init.sh will regenerate it with real values once it runs.
if [ ! -f docker-compose.cluster.yml ]; then
    ./scripts/generate-cluster.sh
fi

# Build alpine image with jq pre-installed (avoids slow apk add on every run)
docker build -t alpine-jq:local - <<'EOF'
FROM alpine:3.19.0
RUN apk add --no-cache jq
EOF

docker compose up -d l1-validator

sleep 3

# Calculate addresses for all actors
OP_BATCHER_ADDR=$(cast wallet a $OP_BATCHER_PRIVATE_KEY)
OP_PROPOSER_ADDR=$(cast wallet a $OP_PROPOSER_PRIVATE_KEY)
OP_CHALLENGER_ADDR=$(cast wallet a $OP_CHALLENGER_PRIVATE_KEY)

# Wait for L1 node to finish syncing
while [[ "$(cast rpc eth_syncing --rpc-url $L1_RPC_URL)" != "false" ]]; do
    echo "Waiting for node to finish syncing..."
    sleep 1
done

# Fund all actor addresses
for addr in $OP_BATCHER_ADDR $OP_PROPOSER_ADDR $OP_CHALLENGER_ADDR; do
    cast send --private-key $RICH_L1_PRIVATE_KEY --value 100ether $addr --legacy --rpc-url $L1_RPC_URL
done
