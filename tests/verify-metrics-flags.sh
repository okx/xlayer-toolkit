#!/bin/bash
cd "$(dirname "$0")/.."

PASS=0
FAIL=0

check() {
    local desc=$1; shift
    if "$@" > /dev/null 2>&1; then
        echo "  PASS: $desc"
        PASS=$((PASS + 1))
    else
        echo "  FAIL: $desc"
        FAIL=$((FAIL + 1))
    fi
}

echo "=== Verify Metrics Flags ==="

COMPOSE="rpc-setup/docker-compose.yml"

# op-node
check "op-node has METRICS_ENABLED env" bash -c "grep -A60 '^  op-node:' '$COMPOSE' | grep -q 'METRICS_ENABLED'"
check "op-node has metrics conditional" bash -c "grep -A60 '^  op-node:' '$COMPOSE' | grep -q 'metrics.enabled.*metrics.addr.*metrics.port=7300'"

# op-reth
check "op-reth has METRICS_ENABLED env" bash -c "grep -A80 '^  op-reth:' '$COMPOSE' | grep -q 'METRICS_ENABLED'"
check "op-reth has metrics conditional" bash -c "grep -A80 '^  op-reth:' '$COMPOSE' | grep -q '\-\-metrics 0.0.0.0:9001'"

# op-geth
check "op-geth entrypoint is sh" bash -c "grep -A5 '^  op-geth:' '$COMPOSE' | grep -q 'entrypoint: sh'"
check "op-geth uses -c command" bash -c "grep -A25 '^  op-geth:' '$COMPOSE' | grep -q '\- -c'"
check "op-geth has METRICS_ENABLED env" bash -c "grep -A80 '^  op-geth:' '$COMPOSE' | grep -q 'METRICS_ENABLED'"
check "op-geth has metrics conditional" bash -c "grep -A80 '^  op-geth:' '$COMPOSE' | grep -q '\-\-metrics.*metrics.addr.*metrics.port=6060'"
check "op-geth healthcheck preserved" bash -c "grep -A100 '^  op-geth:' '$COMPOSE' | grep -q 'healthcheck:'"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
