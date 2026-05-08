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

echo "=== Verify Devnet Symlinks ==="

DS="devnet/monitoring/grafana/provisioning/datasources/datasource.yml"
DB="devnet/monitoring/grafana/provisioning/dashboards/dashboard.yml"

check "datasource.yml is a symlink" test -L "$DS"
check "datasource.yml symlink target correct" test "$(readlink "$DS")" = "../../../../../monitoring/shared/grafana/provisioning/datasources/datasource.yml"
check "datasource.yml resolves to real file" test -f "$DS"
check "datasource.yml content has prometheus URL" grep -q "http://prometheus:9090" "$DS"

check "dashboard.yml is a symlink" test -L "$DB"
check "dashboard.yml symlink target correct" test "$(readlink "$DB")" = "../../../../../monitoring/shared/grafana/provisioning/dashboards/dashboard.yml"
check "dashboard.yml resolves to real file" test -f "$DB"

check "op-reth-state-root.json still exists" test -f "devnet/monitoring/grafana/provisioning/dashboards/op-reth-state-root.json"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
