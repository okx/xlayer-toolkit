# SPEC: Built-in Prometheus + Grafana Observability for rpc-setup

**Jira:** XLOP-1031  
**PRD:** https://okg-block.sg.larksuite.com/docx/IavBddcrjo7MJVxE6eXlVNCOgUg  
**Status:** APPROVED  
**Date:** 2026-05-08

---

## 1. Description

Add an opt-in `--with-monitoring` flag to `rpc-setup/one-click-setup.sh` that deploys a local Prometheus + Grafana + node-exporter observability stack alongside the existing RPC node services. When enabled, pre-provisioned dashboards provide operators with immediate visibility into sync lag, peer health, and host metrics — without requiring external tooling.

The monitoring services are managed via Docker Compose profiles (`profiles: [monitoring]`) within the existing `docker-compose.yml`, ensuring zero footprint when the flag is not used.

---

## 2. Motivation

Today the rpc-setup deployment exposes zero metrics endpoints and `make status` only shows `docker compose ps`. Operators have no way to determine whether their node is:
- Keeping up with the chain head (sync lag)
- Maintaining healthy peer connections
- Experiencing resource pressure

This forces operators to bolt on third-party monitoring stacks manually, or remain blind to issues until they manifest as user-facing RPC failures. A built-in, opt-in stack eliminates this gap.

---

## 3. Scope

### In Scope
- `--with-monitoring` CLI flag for `one-click-setup.sh`
- Three Docker Compose services: prometheus, grafana, node-exporter (all behind `profiles: [monitoring]`)
- Conditional metrics flag injection for op-node, op-reth, op-geth
- Generated Prometheus scrape config (RPC_TYPE-aware)
- Two v1 Grafana dashboards: "Sync & Head Lag", "P2P Peers"
- Shared Grafana provisioning assets extracted to `monitoring/shared/` at repo root
- Devnet updated to consume shared assets via symlinks
- Makefile and `make status` updated to surface monitoring info when profile is active
- README.md updated with monitoring section
- Configurable PROMETHEUS_PORT and GRAFANA_PORT

### Out of Scope
- RPC latency dashboards (p50/p99 per-method)
- DB & host I/O dashboards (deferred — node-exporter still ships so data is queryable)
- Alerting rules / Alertmanager / paging
- Remote-write / external Prometheus
- TLS / auth beyond Grafana default admin
- Auto-discovery of remote nodes
- Migration path for users with existing manual monitoring

---

## 4. Constraints

| ID | Constraint | Rationale |
|----|-----------|-----------|
| C-01 | Default (no `--with-monitoring`) must produce byte-for-byte equivalent output to today | Zero-footprint guarantee for non-opt-in operators |
| C-02 | Metrics ports (7300, 9001, 6060) must NOT be published to host | Security: internal-only, reachable via Docker DNS |
| C-03 | Container images must be pinned to specific versions (no `:latest`) | Reproducibility, consistent with devnet pattern |
| C-04 | Persistent volumes must live under `${TARGET_DIR}/data/` | Uniform `make stop` / data preservation semantics |
| C-05 | Devnet's existing `make run` flow must remain functional after shared asset refactoring | No regression in devnet observability |
| C-06 | Metrics flags must NOT change runtime behavior beyond exposing an endpoint | No side effects on EL/CL operation |
| C-07 | Prometheus scrape config must only target the active EL (reth or geth, not both) | Clean targets, no spurious "down" alerts |

---

## 5. Changes

### 5.1 New Files

| # | File Path | Purpose |
|---|-----------|---------|
| N-01 | `monitoring/shared/grafana/provisioning/datasources/datasource.yml` | Shared Prometheus datasource config (`http://prometheus:9090`) |
| N-02 | `monitoring/shared/grafana/provisioning/dashboards/dashboard.yml` | Shared Grafana dashboard file-provider config |
| N-03 | `rpc-setup/presets/monitoring/prometheus.yml.tpl` | Prometheus scrape config template with `{{EL_JOB_NAME}}` and `{{EL_TARGET}}` placeholders |
| N-04 | `rpc-setup/presets/monitoring/grafana/provisioning/dashboards/sync-and-head-lag.json` | v1 dashboard: Sync & Head Lag |
| N-05 | `rpc-setup/presets/monitoring/grafana/provisioning/dashboards/p2p-peers.json` | v1 dashboard: P2P Peers |

### 5.2 Modified Files

| # | File Path | Change Description |
|---|-----------|-------------------|
| M-01 | `rpc-setup/one-click-setup.sh` | Add `--with-monitoring` flag parsing; add `MONITORING_ENABLED` variable; generate `prometheus.yml` from template; copy monitoring assets to `${TARGET_DIR}/monitoring/`; pass `--profile monitoring` to compose; print Grafana URL in banner; add `PROMETHEUS_PORT`/`GRAFANA_PORT` to .env generation |
| M-02 | `rpc-setup/docker-compose.yml` | Add 3 services (prometheus, grafana, node-exporter) with `profiles: [monitoring]`; add conditional metrics flags to op-node, op-reth, op-geth commands via `METRICS_ENABLED` env var |
| M-03 | `rpc-setup/Makefile` | Update `run` to pass `--profile monitoring` when MONITORING_ENABLED=true; update `stop` similarly; update `status` to show monitoring containers and Grafana URL when active |
| M-04 | `rpc-setup/README.md` | Add "Monitoring" section documenting `--with-monitoring` flag, dashboards, and configuration |
| M-05 | `devnet/monitoring/grafana/provisioning/datasources/datasource.yml` | Replace with symlink to `../../../../../monitoring/shared/grafana/provisioning/datasources/datasource.yml` |
| M-06 | `devnet/monitoring/grafana/provisioning/dashboards/dashboard.yml` | Replace with symlink to `../../../../../monitoring/shared/grafana/provisioning/dashboards/dashboard.yml` |

### 5.3 Detailed Behavior Changes

#### M-01: one-click-setup.sh

**Flag parsing** (`parse_arguments` function):
```bash
--with-monitoring)
    MONITORING_ENABLED=true
    ;;
```

**Variable initialization** (near line 79):
```bash
MONITORING_ENABLED=false
```

**show_usage update:**
```
  --with-monitoring          Enable Prometheus + Grafana monitoring stack
```

**Prometheus config generation** (new function `generate_monitoring_config`):
- Read `presets/monitoring/prometheus.yml.tpl`
- Replace `{{EL_JOB_NAME}}` with `op-reth` or `op-geth` based on `$RPC_TYPE`
- Replace `{{EL_TARGET}}` with `op-reth:9001` or `op-geth:6060` based on `$RPC_TYPE`
- Write result to `${TARGET_DIR}/monitoring/prometheus.yml`
- Copy shared datasource/dashboard-provider from `monitoring/shared/` (or download from GitHub in standalone mode)
- Copy rpc-setup-specific dashboard JSONs from `presets/monitoring/grafana/`
- Create `${TARGET_DIR}/data/prometheus/` and `${TARGET_DIR}/data/grafana/` directories

**.env generation** (`generate_env_file`):
- ONLY when `MONITORING_ENABLED=true`:
  - Add `MONITORING_ENABLED=true`
  - Add `METRICS_ENABLED=true` (drives compose conditional flags)
  - Add `PROMETHEUS_PORT=${PROMETHEUS_PORT:-9090}`
  - Add `GRAFANA_PORT=${GRAFANA_PORT:-3000}`
- When `MONITORING_ENABLED=false` (default): do NOT write any monitoring-related env vars. The .env output must be identical to today's output (constraint C-01).

**Service startup** (`start_services`):
- When MONITORING_ENABLED=true, pass `--profile monitoring` to docker compose commands

**Connection banner**: When MONITORING_ENABLED=true, add:
```
    Grafana:  http://localhost:${GRAFANA_PORT:-3000} (admin/admin)
    Prometheus: http://localhost:${PROMETHEUS_PORT:-9090}
```
And print warning: `⚠ Change Grafana admin password in production!`

#### M-02: docker-compose.yml

**op-node environment** (add `environment:` key since op-node currently has none):
```yaml
    environment:
      - METRICS_ENABLED=${METRICS_ENABLED:-false}
```

**op-node command** (line 50, before `2>&1`):
```bash
$$([ "${METRICS_ENABLED}" = "true" ] && echo "--metrics.enabled --metrics.addr=0.0.0.0 --metrics.port=7300") \
```

**op-geth** — Convert from entrypoint+command-array to `entrypoint: sh` + `command: -c` wrapper (consistent with op-node and op-reth), then append:
```bash
$$([ "${METRICS_ENABLED}" = "true" ] && echo "--metrics --metrics.addr=0.0.0.0 --metrics.port=6060")
```
Preserve existing healthcheck. Add `METRICS_ENABLED` to environment.

**op-reth command** (before `$${FLASHBLOCKS_FLAG}`):
```bash
$$([ "${METRICS_ENABLED}" = "true" ] && echo "--metrics 0.0.0.0:9001") \
```
Add `METRICS_ENABLED` to environment list.

**New services** (appended after op-reth):
```yaml
  prometheus:
    image: prom/prometheus:v2.47.0
    container_name: xlayer-${NETWORK_TYPE}-${RPC_TYPE}-prometheus
    profiles: [monitoring]
    networks:
      - xlayer-network
    ports:
      - "${PROMETHEUS_PORT:-9090}:9090"
    volumes:
      - ./${TARGET_DIR}/monitoring/prometheus.yml:/etc/prometheus/prometheus.yml:ro
      - ./${TARGET_DIR}/data/prometheus:/prometheus
    command:
      - '--config.file=/etc/prometheus/prometheus.yml'
      - '--storage.tsdb.path=/prometheus'
      - '--storage.tsdb.retention.time=15d'
      - '--web.enable-lifecycle'
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "wget", "--spider", "--quiet", "http://localhost:9090/-/ready"]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 10s

  grafana:
    image: grafana/grafana:10.1.0
    container_name: xlayer-${NETWORK_TYPE}-${RPC_TYPE}-grafana
    profiles: [monitoring]
    networks:
      - xlayer-network
    ports:
      - "${GRAFANA_PORT:-3000}:3000"
    volumes:
      - ./${TARGET_DIR}/data/grafana:/var/lib/grafana
      - ./${TARGET_DIR}/monitoring/grafana/provisioning:/etc/grafana/provisioning:ro
    environment:
      - GF_SECURITY_ADMIN_USER=admin
      - GF_SECURITY_ADMIN_PASSWORD=admin
      - GF_USERS_ALLOW_SIGN_UP=false
    depends_on:
      prometheus:
        condition: service_healthy
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "wget", "--spider", "--quiet", "http://localhost:3000/api/health"]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 15s

  node-exporter:
    image: prom/node-exporter:v1.7.0
    container_name: xlayer-${NETWORK_TYPE}-${RPC_TYPE}-node-exporter
    profiles: [monitoring]
    networks:
      - xlayer-network
    volumes:
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
      - /:/rootfs:ro
    command:
      - '--path.procfs=/host/proc'
      - '--path.rootfs=/rootfs'
      - '--path.sysfs=/host/sys'
      - '--collector.filesystem.mount-points-exclude=^/(sys|proc|dev|host|etc)($$|/)'
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "wget", "--spider", "--quiet", "http://localhost:9100/metrics"]
      interval: 10s
      timeout: 5s
      retries: 3
      start_period: 5s
```

#### M-03: Makefile

**`run` target**: After reading MONITORING_ENABLED from .env, if "true":
- Add `--profile monitoring` to all `docker compose up` commands
- After all services start, print monitoring connection info

**`stop` target**: If MONITORING_ENABLED=true:
- Add `--profile monitoring` to `docker compose down`

**`status` target**: If MONITORING_ENABLED=true:
- Add `--profile monitoring` to `docker compose ps`
- Append Grafana/Prometheus URLs to connection info banner

#### M-04: README.md

Add section after "Service Management":
```markdown
## Monitoring (Optional)

Deploy with built-in Prometheus + Grafana monitoring:
\```bash
./one-click-setup.sh --with-monitoring
\```

After setup:
- Grafana: http://localhost:3000 (admin/admin)
- Prometheus: http://localhost:9090

Pre-built dashboards:
- Sync & Head Lag
- P2P Peers

Custom ports: set PROMETHEUS_PORT and GRAFANA_PORT environment variables before running setup.
```

---

## 6. Acceptance Criteria

### AC-01: Default path unchanged
```gherkin
Given the operator runs ./one-click-setup.sh WITHOUT --with-monitoring
When setup completes
Then no monitoring containers exist (docker compose ps shows only op-node + EL)
And no extra ports are bound (ss -tlnp shows no 9090, 3000, 9100)
And no monitoring files exist in ${TARGET_DIR}/monitoring/
And .env does NOT contain MONITORING_ENABLED=true
```
**Verification:** Run setup without flag, inspect `docker compose ps`, `ss -tlnp`, and `ls ${TARGET_DIR}/monitoring/`.

### AC-02: Monitoring services healthy
```gherkin
Given the operator runs ./one-click-setup.sh --with-monitoring
When setup completes
Then docker compose --profile monitoring ps lists prometheus, grafana, node-exporter as running and healthy
```
**Verification:** `docker compose -p <project> --profile monitoring ps` shows all 3 services with status "healthy".

### AC-03: Grafana accessible
```gherkin
Given monitoring is enabled and services are healthy
When the operator curls http://localhost:${GRAFANA_PORT}/api/health
Then the response status is 200
And the response body contains "ok"
```
**Verification:** `curl -sf http://localhost:3000/api/health | jq .status`

### AC-04: Prometheus ready
```gherkin
Given monitoring is enabled and services are healthy
When the operator curls http://localhost:${PROMETHEUS_PORT}/-/ready
Then the response status is 200
```
**Verification:** `curl -sf http://localhost:9090/-/ready`

### AC-05: All Prometheus targets up
```gherkin
Given monitoring is enabled and all services have been running for 60s
When the operator queries Prometheus targets API
Then all configured targets (op-node, active EL, node-exporter, prometheus) report state="up"
```
**Verification:** `curl -s http://localhost:9090/api/v1/targets | jq '.data.activeTargets[] | select(.health != "up")'` returns empty.

### AC-06: Dashboards render data
```gherkin
Given monitoring is enabled and targets are up
When the operator opens Grafana dashboards
Then "Sync & Head Lag" dashboard appears under "XLayer RPC" folder
And "P2P Peers" dashboard appears under "XLayer RPC" folder
And all panels show data (no "No data" placeholders)
```
**Verification:** Grafana API: `curl -s http://localhost:3000/api/search?folderTitle=XLayer+RPC` returns 2 dashboards.

### AC-07: RPC_TYPE-aware scraping
```gherkin
Given the operator runs with --with-monitoring and RPC_TYPE=reth
When Prometheus scrape config is inspected
Then only op-reth:9001 is listed as an EL target
And op-geth:6060 is NOT present in the scrape config
```
**Verification:** `grep 'op-geth' ${TARGET_DIR}/monitoring/prometheus.yml` returns no match when RPC_TYPE=reth, and vice versa.

### AC-08: Metrics ports internal-only
```gherkin
Given monitoring is enabled and services are running
When the operator checks host port bindings
Then ports 7300, 9001, 6060 are NOT bound to the host
And they are only reachable from inside the docker network
```
**Verification:** `ss -tlnp | grep -E '7300|9001|6060'` returns empty. `docker exec <prometheus-container> wget -qO- http://op-node:7300/metrics | head -1` returns metrics data.

### AC-09: make stop preserves monitoring data
```gherkin
Given monitoring is enabled and has been running (Prometheus has scraped data)
When the operator runs make stop
Then monitoring services stop along with EL/CL
And ${TARGET_DIR}/data/prometheus/ retains TSDB data
And ${TARGET_DIR}/data/grafana/ retains Grafana state
And a subsequent make run restores the monitoring stack with historical data intact
```
**Verification:** `make stop && ls ${TARGET_DIR}/data/prometheus/` shows WAL/chunks. `make run && curl prometheus targets` shows targets.

### AC-10: Add monitoring to existing deployment
```gherkin
Given an existing deployment was set up WITHOUT --with-monitoring
When the operator re-runs ./one-click-setup.sh --with-monitoring
Then monitoring profile is activated
And EL/CL data directories are NOT re-initialized
And monitoring services start successfully
```
**Verification:** Run setup without flag, note EL data. Re-run with flag, verify EL data unchanged and monitoring healthy.

### AC-11: Devnet unbroken after refactor
```gherkin
Given the shared monitoring assets have been refactored to monitoring/shared/
And devnet provisioning directories now symlink to shared assets
When the operator runs devnet's existing make run flow
Then prometheus and grafana start successfully in devnet
And the existing op-reth-state-root dashboard loads correctly
```
**Verification:** In devnet/, run `docker compose up prometheus grafana` and verify health + dashboard load.

---

## Appendix: Prometheus Config Template

```yaml
# rpc-setup/presets/monitoring/prometheus.yml.tpl
global:
  scrape_interval: 15s
  evaluation_interval: 15s

scrape_configs:
  - job_name: 'prometheus'
    static_configs:
      - targets: ['localhost:9090']

  - job_name: 'op-node'
    static_configs:
      - targets: ['op-node:7300']
    metrics_path: /metrics

  - job_name: '{{EL_JOB_NAME}}'
    static_configs:
      - targets: ['{{EL_TARGET}}']
    metrics_path: {{EL_METRICS_PATH}}

  - job_name: 'node-exporter'
    static_configs:
      - targets: ['node-exporter:9100']
    metrics_path: /metrics
```

Template substitution values by RPC_TYPE:
- **reth**: `{{EL_JOB_NAME}}` → `op-reth`, `{{EL_TARGET}}` → `op-reth:9001`, `{{EL_METRICS_PATH}}` → `/metrics`
- **geth**: `{{EL_JOB_NAME}}` → `op-geth`, `{{EL_TARGET}}` → `op-geth:6060`, `{{EL_METRICS_PATH}}` → `/debug/metrics/prometheus`

## Appendix: Metrics Endpoint Reference

| Service | Flag | Port | Path |
|---------|------|------|------|
| op-node | `--metrics.enabled --metrics.addr=0.0.0.0 --metrics.port=7300` | 7300 | /metrics |
| op-reth | `--metrics 0.0.0.0:9001` | 9001 | /metrics |
| op-geth | `--metrics --metrics.addr=0.0.0.0 --metrics.port=6060` | 6060 | /debug/metrics/prometheus |
| node-exporter | (always on) | 9100 | /metrics |
