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

echo "=== Verify Dashboards ==="

DASH_DIR="rpc-setup/presets/monitoring/grafana/provisioning/dashboards"

# Sync & Head Lag
SYNC="$DASH_DIR/sync-and-head-lag.json"
check "sync-and-head-lag.json exists" test -f "$SYNC"
check "sync dashboard is valid JSON" bash -c "python3 -m json.tool '$SYNC' > /dev/null 2>&1 || jq . '$SYNC' > /dev/null 2>&1"
check "sync dashboard has title" grep -q '"title"' "$SYNC"
check "sync dashboard title contains Sync" bash -c "grep '\"title\"' '$SYNC' | grep -qi 'sync'"
check "sync dashboard has uid" grep -q '"uid"' "$SYNC"
check "sync dashboard has panels" grep -q '"panels"' "$SYNC"
check "sync dashboard queries op_node metrics" grep -q 'op_node' "$SYNC"

# P2P Peers
P2P="$DASH_DIR/p2p-peers.json"
check "p2p-peers.json exists" test -f "$P2P"
check "p2p dashboard is valid JSON" bash -c "python3 -m json.tool '$P2P' > /dev/null 2>&1 || jq . '$P2P' > /dev/null 2>&1"
check "p2p dashboard has title" grep -q '"title"' "$P2P"
check "p2p dashboard title contains P2P or Peers" bash -c "grep '\"title\"' '$P2P' | grep -qi 'p2p\|peers'"
check "p2p dashboard has uid" grep -q '"uid"' "$P2P"
check "p2p dashboard has panels" grep -q '"panels"' "$P2P"
check "p2p dashboard queries peer metrics" grep -q 'p2p_peers' "$P2P"

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ $FAIL -eq 0 ]
