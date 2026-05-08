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

echo "=== Verify Makefile ==="

MK="rpc-setup/Makefile"

# run target
check "run reads MONITORING_ENABLED from .env" grep -q "MONITORING_ENABLED" "$MK"
check "run has --profile monitoring" grep -q "\-\-profile monitoring" "$MK"

# stop target
check "stop has --profile monitoring" bash -c "grep -A30 '^stop:' '$MK' | grep -q '\-\-profile monitoring'"

# status target
check "status has --profile monitoring" bash -c "grep -A30 '^status:' '$MK' | grep -q '\-\-profile monitoring'"
check "status shows Grafana URL" grep -q "Grafana" "$MK"
check "status shows Prometheus URL" grep -q "Prometheus" "$MK"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
