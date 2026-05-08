# PLAN: Built-in Observability Stack Implementation

**Spec:** SPEC.md  
**Date:** 2026-05-08  
**Branch:** `feature/REQ-1778241479683-2346d4-0508_115759` (from `main`)

---

## Implementation Order & TDD Rhythm

This plan uses a **test-first approach adapted for shell/Docker projects**:
- "Test" = write a verification script or assertion check that FAILS before implementation
- "Implement" = write the production code
- "Verify" = run the verification and confirm it passes

Since this is a shell+Docker project with no automated test framework, "tests" are verification scripts (`tests/verify-*.sh`) that encode acceptance criteria as executable checks.

---

## Phase 1: Foundation — Shared Assets & Monitoring Config Template

### Task 1.1: Create shared monitoring assets directory
**Files:** `monitoring/shared/grafana/provisioning/datasources/datasource.yml`, `monitoring/shared/grafana/provisioning/dashboards/dashboard.yml`

**TDD Rhythm:**
1. RED: Write `tests/verify-shared-assets.sh` that checks:
   - `monitoring/shared/grafana/provisioning/datasources/datasource.yml` exists
   - Contains `url: http://prometheus:9090`
   - `monitoring/shared/grafana/provisioning/dashboards/dashboard.yml` exists
   - Contains `path: /etc/grafana/provisioning/dashboards`
2. GREEN: Create the two files with content from existing devnet configs
3. VERIFY: Run script — passes

### Task 1.2: Create Prometheus scrape config template
**Files:** `rpc-setup/presets/monitoring/prometheus.yml.tpl`

**TDD Rhythm:**
1. RED: Write `tests/verify-prometheus-template.sh` that checks:
   - Template file exists
   - Contains `{{EL_JOB_NAME}}` placeholder
   - Contains `{{EL_TARGET}}` placeholder
   - Contains `{{EL_METRICS_PATH}}` placeholder (for op-geth's non-standard path)
   - Contains `op-node:7300` as static target
   - Contains `node-exporter:9100` as static target
2. GREEN: Create the template file per SPEC appendix
3. VERIFY: Run script — passes

### Task 1.3: Refactor devnet to use shared assets (symlinks)
**Files:** `devnet/monitoring/grafana/provisioning/datasources/datasource.yml` (→ symlink), `devnet/monitoring/grafana/provisioning/dashboards/dashboard.yml` (→ symlink)

**TDD Rhythm:**
1. RED: Write `tests/verify-devnet-symlinks.sh` that checks:
   - `devnet/monitoring/grafana/provisioning/datasources/datasource.yml` is a symlink
   - Symlink target is `../../../../../monitoring/shared/grafana/provisioning/datasources/datasource.yml` (5 levels up from datasources/ dir)
   - Symlink resolves to a real file and content matches shared file
   - `devnet/monitoring/grafana/provisioning/dashboards/dashboard.yml` is a symlink
   - Symlink target is `../../../../../monitoring/shared/grafana/provisioning/dashboards/dashboard.yml`
   - `devnet/monitoring/grafana/provisioning/dashboards/op-reth-state-root.json` still exists (not deleted)
2. GREEN: Remove original files, create symlinks with correct relative paths
3. VERIFY: Run script — passes. Also verify AC-11 by checking `readlink -f` resolves correctly from repo root.

---

## Phase 2: Docker Compose — Services & Metrics Flags

### Task 2.1: Add monitoring services to docker-compose.yml
**Files:** `rpc-setup/docker-compose.yml`

**TDD Rhythm:**
1. RED: Write `tests/verify-compose-services.sh` that:
   - Parses docker-compose.yml (using `docker compose config` or grep)
   - Checks `prometheus` service exists with `profiles: [monitoring]`
   - Checks `grafana` service exists with `profiles: [monitoring]`
   - Checks `node-exporter` service exists with `profiles: [monitoring]`
   - Checks image versions are pinned (v2.47.0, 10.1.0, v1.7.0)
   - Checks prometheus volume mounts `${TARGET_DIR}/data/prometheus`
   - Checks grafana volume mounts `${TARGET_DIR}/data/grafana`
   - Checks NO ports mapping for 7300, 9001, 6060 (internal-only)
2. GREEN: Append the three service definitions to docker-compose.yml per SPEC §5.3
3. VERIFY: Run script — passes

### Task 2.2: Add metrics flags to op-node
**Files:** `rpc-setup/docker-compose.yml`

**TDD Rhythm:**
1. RED: Write `tests/verify-metrics-flags.sh` that:
   - Checks op-node has `environment:` key with `METRICS_ENABLED`
   - Checks op-node command contains `METRICS_ENABLED` conditional
   - Checks the conditional includes `--metrics.enabled --metrics.addr=0.0.0.0 --metrics.port=7300`
2. GREEN: Add `environment:` block with `METRICS_ENABLED=${METRICS_ENABLED:-false}` to op-node, add the conditional metrics line to op-node command block (before `2>&1 | tee`)
3. VERIFY: Run script — passes

### Task 2.3: Add metrics flags to op-reth
**Files:** `rpc-setup/docker-compose.yml`

**TDD Rhythm:**
1. RED: Extend `tests/verify-metrics-flags.sh`:
   - Checks op-reth command contains `METRICS_ENABLED` conditional
   - Checks the conditional includes `--metrics 0.0.0.0:9001`
   - Checks `METRICS_ENABLED` is in op-reth environment list
2. GREEN: Add conditional metrics line and env var to op-reth block
3. VERIFY: Run script — passes

### Task 2.4: Convert op-geth to sh -c and add metrics flags
**Files:** `rpc-setup/docker-compose.yml`

**TDD Rhythm:**
1. RED: Extend `tests/verify-metrics-flags.sh`:
   - Checks op-geth entrypoint is `sh` (not `geth`)
   - Checks op-geth command uses `-c` pattern
   - Checks op-geth command contains `METRICS_ENABLED` conditional
   - Checks the conditional includes `--metrics --metrics.addr=0.0.0.0 --metrics.port=6060`
   - Checks healthcheck is preserved
2. GREEN: Rewrite op-geth service to use `sh -c` wrapper, add METRICS_ENABLED env and conditional
3. VERIFY: Run script — passes

---

## Phase 3: Setup Script — Flag, Config Generation, Startup

### Task 3.1: Add --with-monitoring flag parsing
**Files:** `rpc-setup/one-click-setup.sh`

**TDD Rhythm:**
1. RED: Write `tests/verify-setup-flag.sh` that:
   - Sources/greps one-click-setup.sh for `--with-monitoring` in case statement
   - Checks MONITORING_ENABLED variable initialization (defaults to false)
   - Checks show_usage includes `--with-monitoring` description
2. GREEN: Add flag parsing to `parse_arguments`, add variable init, update usage
3. VERIFY: Run script — passes

### Task 3.2: Implement monitoring config generation function
**Files:** `rpc-setup/one-click-setup.sh`

**TDD Rhythm:**
1. RED: Write `tests/verify-config-generation.sh` that:
   - Checks function `generate_monitoring_config` exists in script
   - Simulates a call by sourcing functions and invoking with test vars
   - Verifies `prometheus.yml` is generated with correct EL target for reth (`op-reth:9001`, metrics_path `/metrics`)
   - Verifies `prometheus.yml` is generated with correct EL target for geth (`op-geth:6060`, metrics_path `/debug/metrics/prometheus`)
   - Verifies datasource.yml and dashboard.yml are copied
   - Verifies dashboard JSONs are copied
2. GREEN: Implement `generate_monitoring_config` function (uses `sed` to substitute all 3 template placeholders)
3. VERIFY: Run script — passes

### Task 3.3: Update .env generation for monitoring
**Files:** `rpc-setup/one-click-setup.sh`

**TDD Rhythm:**
1. RED: Write `tests/verify-env-monitoring.sh` that:
   - Calls generate_env_file (or greps the function) with MONITORING_ENABLED=true
   - Checks output contains `MONITORING_ENABLED=true`
   - Checks output contains `METRICS_ENABLED=true`
   - Checks output contains `PROMETHEUS_PORT=`
   - Checks output contains `GRAFANA_PORT=`
   - With MONITORING_ENABLED=false, checks none of monitoring vars are present
2. GREEN: Add monitoring env vars to `generate_env_file` function
3. VERIFY: Run script — passes

### Task 3.4: Update service startup with --profile monitoring
**Files:** `rpc-setup/one-click-setup.sh`

**TDD Rhythm:**
1. RED: Write `tests/verify-startup-profile.sh` that:
   - Greps `start_services` function for `--profile monitoring` conditional
   - Verifies it only adds profile when MONITORING_ENABLED=true
2. GREEN: Update `start_services` to pass `--profile monitoring` conditionally
3. VERIFY: Run script — passes

### Task 3.5: Update connection banner for monitoring
**Files:** `rpc-setup/one-click-setup.sh`

**TDD Rhythm:**
1. RED: Write `tests/verify-banner.sh` that:
   - Checks final summary section includes Grafana URL when MONITORING_ENABLED=true
   - Checks password warning is printed
2. GREEN: Add Grafana/Prometheus URLs and warning to banner output
3. VERIFY: Run script — passes

---

## Phase 4: Makefile — Profile-Aware Commands

### Task 4.1: Update `make run` for monitoring profile
**Files:** `rpc-setup/Makefile`

**TDD Rhythm:**
1. RED: Write `tests/verify-makefile.sh` that:
   - Greps Makefile `run` target for MONITORING_ENABLED check
   - Verifies `--profile monitoring` is added when enabled
   - Verifies monitoring services are started after EL is healthy
2. GREEN: Add MONITORING_ENABLED conditional to `run` target
3. VERIFY: Run script — passes

### Task 4.2: Update `make stop` for monitoring profile
**Files:** `rpc-setup/Makefile`

**TDD Rhythm:**
1. RED: Extend `tests/verify-makefile.sh`:
   - Greps `stop` target for `--profile monitoring` conditional
2. GREEN: Add `--profile monitoring` to `docker compose down` when MONITORING_ENABLED=true
3. VERIFY: Run script — passes

### Task 4.3: Update `make status` for monitoring info
**Files:** `rpc-setup/Makefile`

**TDD Rhythm:**
1. RED: Extend `tests/verify-makefile.sh`:
   - Greps `status` target for `--profile monitoring` in `docker compose ps`
   - Checks Grafana URL is printed when MONITORING_ENABLED=true
2. GREEN: Add monitoring status output to `status` target
3. VERIFY: Run script — passes

---

## Phase 5: Dashboards — Grafana JSON

### Task 5.1: Create "Sync & Head Lag" dashboard
**Files:** `rpc-setup/presets/monitoring/grafana/provisioning/dashboards/sync-and-head-lag.json`

**TDD Rhythm:**
1. RED: Write `tests/verify-dashboards.sh` that:
   - Checks file exists and is valid JSON
   - Checks `title` field contains "Sync"
   - Checks `uid` is set and unique
   - Checks dashboard has panels (panels array is non-empty)
   - Checks at least one panel queries op-node metrics (e.g. `op_node_`)
2. GREEN: Create dashboard JSON with panels for:
   - Unsafe head lag (op_node_default_refs_number{layer="l2",type="unsafe"} - op_node_default_refs_number{layer="l2",type="l1_origin"})
   - Safe head number vs finalized
   - Sync distance
   - Current L1 head vs derived L2 head
3. VERIFY: Run script — passes. Also `jq . < file` succeeds.

### Task 5.2: Create "P2P Peers" dashboard
**Files:** `rpc-setup/presets/monitoring/grafana/provisioning/dashboards/p2p-peers.json`

**TDD Rhythm:**
1. RED: Extend `tests/verify-dashboards.sh`:
   - Checks file exists and is valid JSON
   - Checks `title` field contains "P2P" or "Peers"
   - Checks dashboard has panels
   - Checks at least one panel queries peer metrics
2. GREEN: Create dashboard JSON with panels for:
   - Total peer count over time
   - Inbound vs outbound peers
   - Peer churn rate
3. VERIFY: Run script — passes

---

## Phase 6: Documentation & Integration Testing

### Task 6.1: Update README.md
**Files:** `rpc-setup/README.md`

**TDD Rhythm:**
1. RED: Write `tests/verify-readme.sh` that:
   - Checks README contains `--with-monitoring`
   - Checks README mentions Grafana and Prometheus
   - Checks README mentions default ports (3000, 9090)
2. GREEN: Add monitoring section per SPEC §M-04
3. VERIFY: Run script — passes

### Task 6.2: Integration verification (all acceptance criteria)
**Files:** `tests/verify-all-ac.sh` (master verification script)

**TDD Rhythm:**
1. Create a comprehensive shell script that exercises AC-01 through AC-11
2. Document which ACs require a running Docker environment (AC-02 through AC-10) vs static analysis (AC-01 partial, AC-07, AC-08 partial, AC-11)
3. Static analysis ACs can be verified in CI; Docker ACs require manual E2E

---

## Verification Entry Points

| Phase | Test Script | Validates |
|-------|------------|-----------|
| 1 | `tests/verify-shared-assets.sh` | AC-11 (partially) |
| 1 | `tests/verify-prometheus-template.sh` | AC-07 |
| 1 | `tests/verify-devnet-symlinks.sh` | AC-11 |
| 2 | `tests/verify-compose-services.sh` | AC-02, AC-08 |
| 2 | `tests/verify-metrics-flags.sh` | AC-05, AC-06, AC-08 |
| 3 | `tests/verify-setup-flag.sh` | AC-01 |
| 3 | `tests/verify-config-generation.sh` | AC-07 |
| 3 | `tests/verify-env-monitoring.sh` | AC-01 |
| 3 | `tests/verify-startup-profile.sh` | AC-02 |
| 3 | `tests/verify-banner.sh` | AC-03 (info) |
| 4 | `tests/verify-makefile.sh` | AC-09 |
| 5 | `tests/verify-dashboards.sh` | AC-06 |
| 6 | `tests/verify-readme.sh` | Documentation |
| 6 | `tests/verify-all-ac.sh` | All ACs |

---

## Dependency Graph

```
Phase 1 (Foundation)
  ├── Task 1.1: Shared assets
  ├── Task 1.2: Prometheus template
  └── Task 1.3: Devnet symlinks (depends on 1.1)

Phase 2 (Docker Compose) — depends on Phase 1.2
  ├── Task 2.1: Monitoring services
  ├── Task 2.2: op-node metrics
  ├── Task 2.3: op-reth metrics
  └── Task 2.4: op-geth metrics (independent of 2.2/2.3)

Phase 3 (Setup Script) — depends on Phase 1.1, 1.2, 2.x
  ├── Task 3.1: Flag parsing
  ├── Task 3.2: Config generation (depends on 3.1)
  ├── Task 3.3: .env generation (depends on 3.1)
  ├── Task 3.4: Startup (depends on 3.1)
  └── Task 3.5: Banner (depends on 3.1)

Phase 4 (Makefile) — depends on Phase 3.3 (.env vars)
  ├── Task 4.1: make run
  ├── Task 4.2: make stop
  └── Task 4.3: make status

Phase 5 (Dashboards) — independent, can parallel with Phase 3-4
  ├── Task 5.1: Sync & Head Lag
  └── Task 5.2: P2P Peers

Phase 6 (Docs & Integration) — depends on all above
  ├── Task 6.1: README
  └── Task 6.2: Full verification
```

---

## Commands Reference

```bash
# Static verification (no Docker needed)
cd xlayer-toolkit
bash tests/verify-shared-assets.sh
bash tests/verify-prometheus-template.sh
bash tests/verify-devnet-symlinks.sh
bash tests/verify-compose-services.sh
bash tests/verify-metrics-flags.sh
bash tests/verify-setup-flag.sh
bash tests/verify-config-generation.sh
bash tests/verify-env-monitoring.sh
bash tests/verify-makefile.sh
bash tests/verify-dashboards.sh
bash tests/verify-readme.sh

# Run all static verifications
bash tests/verify-all-ac.sh --static-only

# E2E verification (requires Docker)
bash tests/verify-all-ac.sh --e2e
```

---

## Risk Mitigations

| Risk | Mitigation in Plan |
|------|-------------------|
| op-geth sh -c conversion breaks healthcheck | Task 2.4 test explicitly verifies healthcheck preserved |
| Symlinks break on git clone (Windows) | Document Linux/macOS-only for devnet; symlinks work on all CI runners |
| Dashboard PromQL queries wrong | Phase 5 tests validate JSON structure; E2E validates actual data rendering |
| Profile not activated on `make stop` | Task 4.2 explicitly tests this case |
