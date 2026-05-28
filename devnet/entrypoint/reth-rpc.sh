#!/bin/bash

set -e

source /.env

# Enable jemalloc profiling if requested
# Note: tikv-jemalloc (used by Rust) uses _RJEM_MALLOC_CONF, not MALLOC_CONF
if [ "${JEMALLOC_PROFILING:-false}" = "true" ]; then
    export _RJEM_MALLOC_CONF="prof:true,prof_prefix:/profiling/jeprof,lg_prof_interval:30"
    echo "Jemalloc profiling enabled: _RJEM_MALLOC_CONF=$_RJEM_MALLOC_CONF"
fi

# Read the first argument (1 or 0), default to 0 if not provided
FLASHBLOCKS_RPC=${FLASHBLOCKS_RPC:-"true"}

if [ "${USE_CHAINSPEC:-false}" = "true" ]; then
    CHAIN="xlayer-devnet"
else
    CHAIN="/genesis.json"
fi

# Build storage flags
RETH_INIT_STORAGE_FLAGS=""
if [ "${RETH_STORAGE_V2:-false}" = "true" ]; then
    if [ -n "${RETH_ROCKSDB_PATH:-}" ]; then
        RETH_INIT_STORAGE_FLAGS="$RETH_INIT_STORAGE_FLAGS --datadir.rocksdb=$RETH_ROCKSDB_PATH"
    fi
else 
    RETH_INIT_STORAGE_FLAGS="--storage.v2=false"
fi

# Build the command with common arguments.
# Note that we enable the mock legacy RPC forwarding by pointing it to the L1
# node. Since genesis block is 8593921, any height below this will be forwarded
# to the L1 node using the legacy RPC layer. This is purely for testing purposes
# for our e2e test coverage.
CMD="op-reth node \
      --datadir=/datadir \
      --chain=$CHAIN \
      --config=/config.toml \
      $RETH_INIT_STORAGE_FLAGS \
      --http \
      --http.corsdomain=* \
      --http.port=8545 \
      --http.addr=0.0.0.0 \
      --http.api=web3,debug,eth,txpool,net,miner,admin \
      --ws \
      --ws.addr=0.0.0.0 \
      --ws.port=7546 \
      --ws.origins=* \
      --ws.api=web3,debug,eth,txpool,net \
      --disable-discovery \
      --max-outbound-peers=10 \
      --max-inbound-peers=10 \
      --authrpc.addr=0.0.0.0 \
      --authrpc.port=8552 \
      --authrpc.jwtsecret=/jwt.txt \
      --trusted-peers=$TRUSTED_PEERS \
      --tx-propagation-policy=trusted \
      --txpool.max-account-slots=100000 \
      --txpool.pending-max-count=100000 \
      --txpool.queued-max-count=100000 \
      --txpool.basefee-max-count=100000 \
      --txpool.max-pending-txns=100000 \
      --txpool.max-new-txns=100000 \
      --rpc.eth-proof-window=10000 \
      --rpc.legacy-url=http://l1-geth:8545"

# For flashblocks architecture. Enable flashblocks RPC
if [ "$FLASHBLOCK_ENABLED" = "true" ] && [ "$FLASHBLOCKS_RPC" = "true" ]; then
    CMD="$CMD \
        --flashblocks.addr=0.0.0.0 \
        --flashblocks.port=1111 \
        --xlayer.flashblocks-url=ws://op-reth-seq:1111 \
        --xlayer.flashblocks-subscription"

    # Enable flashblocks state comparison debug mode
    if [ "$FLASHBLOCKS_DEBUG_STATE_COMPARISON" = "true" ]; then
        CMD="$CMD --xlayer.flashblocks-debug-state-comparison"
    fi
fi

# Bridge intercept configuration
if [ "${XLAYER_INTERCEPT_ENABLED:-false}" = "true" ]; then
    CMD="$CMD --xlayer.intercept.enabled"
    if [ -n "${XLAYER_INTERCEPT_BRIDGE_CONTRACT:-}" ]; then
        CMD="$CMD --xlayer.intercept.bridge-contract=$XLAYER_INTERCEPT_BRIDGE_CONTRACT"
    fi
    if [ -n "${XLAYER_INTERCEPT_TARGET_TOKEN:-}" ]; then
        CMD="$CMD --xlayer.intercept.target-token=$XLAYER_INTERCEPT_TARGET_TOKEN"
    fi
fi

# Blacklist configuration
if [ "${XLAYER_BLACKLIST_ENABLED:-false}" = "true" ]; then
    CMD="$CMD --xlayer.blacklist.enabled"
    BLACKLIST_SOURCE_SET=false
    if [ -n "${XLAYER_BLACKLIST_ADDRESSES:-}" ]; then
        CMD="$CMD --xlayer.blacklist.addresses=${XLAYER_BLACKLIST_ADDRESSES}"
        BLACKLIST_SOURCE_SET=true
    fi
    BLACKLIST_MIRROR_ADDRESS="${XLAYER_BLACKLIST_MIRROR_ADDRESS:-${XLAYER_BLACKLIST_PRECOMPILE_ADDRESS:-}}"
    if [ -n "$BLACKLIST_MIRROR_ADDRESS" ]; then
        CMD="$CMD --xlayer.blacklist.precompile-address=$BLACKLIST_MIRROR_ADDRESS"
        BLACKLIST_SOURCE_SET=true
    fi
    if [ "${XLAYER_BLACKLIST_API_ENABLED:-false}" = "true" ] && [ -n "${XLAYER_BLACKLIST_API_URL:-}" ]; then
        CMD="$CMD --xlayer.blacklist.api-url=${XLAYER_BLACKLIST_API_URL}"
        CMD="$CMD --xlayer.blacklist.poll-interval-secs=${XLAYER_BLACKLIST_POLL_INTERVAL:-60}"
        CMD="$CMD --xlayer.blacklist.request-timeout-secs=${XLAYER_BLACKLIST_REQUEST_TIMEOUT:-10}"
        BLACKLIST_SOURCE_SET=true
    fi
    if [ "$BLACKLIST_SOURCE_SET" = "false" ]; then
        CMD="$CMD --xlayer.blacklist.addresses=0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC"
    fi
    if [ "${XLAYER_BLACKLIST_POOL_FILTER:-true}" = "false" ]; then
        CMD="$CMD --xlayer.blacklist.enable-pool-filter=false"
    fi
    if [ "${XLAYER_BLACKLIST_EXECUTION_FILTER:-true}" = "false" ]; then
        CMD="$CMD --xlayer.blacklist.enable-execution-filter=false"
    fi
fi

exec $CMD
