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

echo "=== Verify Docker Compose Services ==="

COMPOSE="rpc-setup/docker-compose.yml"

check "prometheus service exists" grep -q "^  prometheus:" "$COMPOSE"
check "prometheus has monitoring profile" grep -A5 "^  prometheus:" "$COMPOSE" | grep -q "profiles:.*monitoring"
check "prometheus image pinned v2.47.0" grep -q "prom/prometheus:v2.47.0" "$COMPOSE"
check "prometheus has healthcheck" grep -A30 "^  prometheus:" "$COMPOSE" | grep -q "healthcheck:"

check "grafana service exists" grep -q "^  grafana:" "$COMPOSE"
check "grafana has monitoring profile" grep -A5 "^  grafana:" "$COMPOSE" | grep -q "profiles:.*monitoring"
check "grafana image pinned 10.1.0" grep -q "grafana/grafana:10.1.0" "$COMPOSE"
check "grafana has healthcheck" grep -A30 "^  grafana:" "$COMPOSE" | grep -q "healthcheck:"

check "node-exporter service exists" grep -q "^  node-exporter:" "$COMPOSE"
check "node-exporter has monitoring profile" grep -A5 "^  node-exporter:" "$COMPOSE" | grep -q "profiles:.*monitoring"
check "node-exporter image pinned v1.7.0" grep -q "prom/node-exporter:v1.7.0" "$COMPOSE"

check "prometheus data volume under TARGET_DIR" grep -q 'TARGET_DIR.*data/prometheus' "$COMPOSE"
check "grafana data volume under TARGET_DIR" grep -q 'TARGET_DIR.*data/grafana' "$COMPOSE"

check "no host ports for 7300" bash -c "! grep -q '7300:7300\|:7300\"' '$COMPOSE'"
check "no host ports for 9001" bash -c "! grep -E '\"[0-9]*:9001\"|9001:9001' '$COMPOSE'"
check "no host ports for 6060" bash -c "! grep -q '6060:6060\|:6060\"' '$COMPOSE'"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
