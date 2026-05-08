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

echo "=== Verify Setup Script ==="

SCRIPT="rpc-setup/one-click-setup.sh"

# Flag parsing
check "MONITORING_ENABLED variable exists" grep -q "MONITORING_ENABLED=false" "$SCRIPT"
check "--with-monitoring in case statement" grep -q "\-\-with-monitoring" "$SCRIPT"
check "--with-monitoring in show_usage" bash -c "grep -A2 'with-monitoring' '$SCRIPT' | grep -q 'Prometheus'"

# generate_monitoring_config function
check "generate_monitoring_config function exists" grep -q "^generate_monitoring_config()" "$SCRIPT"
check "function generates prometheus.yml via sed" bash -c "grep -A50 '^generate_monitoring_config()' '$SCRIPT' | grep -q 'sed'"
check "function handles reth target" bash -c "grep -A50 '^generate_monitoring_config()' '$SCRIPT' | grep -q 'op-reth:9001'"
check "function handles geth target" bash -c "grep -A50 '^generate_monitoring_config()' '$SCRIPT' | grep -q 'op-geth:6060'"
check "function handles geth metrics_path" bash -c "grep -A50 '^generate_monitoring_config()' '$SCRIPT' | grep -q '/debug/metrics/prometheus'"

# .env generation
check "env file has conditional monitoring block" bash -c "grep -A5 'MONITORING_ENABLED.*true' '$SCRIPT' | grep -q 'METRICS_ENABLED=true'"
check "env file has PROMETHEUS_PORT" grep -q "PROMETHEUS_PORT=" "$SCRIPT"
check "env file has GRAFANA_PORT" grep -q "GRAFANA_PORT=" "$SCRIPT"

# Banner
check "banner shows Grafana URL" grep -q "Grafana:.*localhost" "$SCRIPT"
check "banner shows Prometheus URL" grep -q "Prometheus:.*localhost" "$SCRIPT"
check "banner shows password warning" grep -q "Change Grafana admin password" "$SCRIPT"

# Integration
check "generate_monitoring_config called in main" bash -c "grep -c 'generate_monitoring_config' '$SCRIPT' | grep -qv '^0$'"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
