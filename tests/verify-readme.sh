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

echo "=== Verify README ==="

README="rpc-setup/README.md"

check "README mentions --with-monitoring" grep -q "\-\-with-monitoring" "$README"
check "README mentions Grafana" grep -q "Grafana" "$README"
check "README mentions Prometheus" grep -q "Prometheus" "$README"
check "README mentions port 3000" grep -q "3000" "$README"
check "README mentions port 9090" grep -q "9090" "$README"
check "README mentions dashboards" grep -q "dashboard" "$README"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
