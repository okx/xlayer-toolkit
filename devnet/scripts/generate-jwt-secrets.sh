#!/bin/bash
# Generate the local engine-API JWT secret files if they do not exist yet.
#
# These files are intentionally gitignored: JWT secrets must never be committed.
# The generation is idempotent — an existing secret is never overwritten, so a
# cluster that was already initialized keeps its secret across re-runs.
set -e

DEVNET_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# L2 execution client JWT secret (mounted into op-geth/op-reth/op-node containers).
# Historical format: 64 hex chars followed by a trailing newline.
if [ ! -s "$DEVNET_DIR/config-op/jwt.txt" ]; then
    openssl rand -hex 32 > "$DEVNET_DIR/config-op/jwt.txt"
    echo " 🔑 Generated L2 engine-API JWT secret: config-op/jwt.txt"
fi

# L1 geth authrpc JWT secret (mounted into l1-geth and prysm containers).
# Historical format: 64 hex chars with no trailing newline.
if [ ! -s "$DEVNET_DIR/l1-geth/execution/jwtsecret" ]; then
    openssl rand -hex 32 | tr -d '\n' > "$DEVNET_DIR/l1-geth/execution/jwtsecret"
    echo " 🔑 Generated L1 engine-API JWT secret: l1-geth/execution/jwtsecret"
fi
