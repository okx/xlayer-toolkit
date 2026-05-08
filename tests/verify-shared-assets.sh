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

echo "=== Verify Shared Assets ==="

check "datasource.yml exists" test -f monitoring/shared/grafana/provisioning/datasources/datasource.yml
check "datasource.yml contains prometheus URL" grep -q "http://prometheus:9090" monitoring/shared/grafana/provisioning/datasources/datasource.yml
check "datasource.yml has apiVersion" grep -q "apiVersion: 1" monitoring/shared/grafana/provisioning/datasources/datasource.yml

check "dashboard.yml exists" test -f monitoring/shared/grafana/provisioning/dashboards/dashboard.yml
check "dashboard.yml contains provisioning path" grep -q "/etc/grafana/provisioning/dashboards" monitoring/shared/grafana/provisioning/dashboards/dashboard.yml
check "dashboard.yml has apiVersion" grep -q "apiVersion: 1" monitoring/shared/grafana/provisioning/dashboards/dashboard.yml

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
