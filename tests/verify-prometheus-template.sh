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

echo "=== Verify Prometheus Template ==="

TPL="rpc-setup/presets/monitoring/prometheus.yml.tpl"

check "template file exists" test -f "$TPL"
check "contains EL_JOB_NAME placeholder" grep -q '{{EL_JOB_NAME}}' "$TPL"
check "contains EL_TARGET placeholder" grep -q '{{EL_TARGET}}' "$TPL"
check "contains EL_METRICS_PATH placeholder" grep -q '{{EL_METRICS_PATH}}' "$TPL"
check "contains op-node:7300 target" grep -q 'op-node:7300' "$TPL"
check "contains node-exporter:9100 target" grep -q 'node-exporter:9100' "$TPL"
check "contains prometheus self-scrape" grep -q 'localhost:9090' "$TPL"
check "has global scrape_interval" grep -q 'scrape_interval: 15s' "$TPL"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
