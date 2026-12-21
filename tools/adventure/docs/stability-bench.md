# Run a continuous mixed devnet workload

For chain 1952, use the [mixed testnet instructions](mixed-testnet.md). The supervisor below is for local devnet only.

`stability-bench` sends ERC20 transfers, Uniswap v4 swaps, and ML-DSA-65 calldata transactions until you stop it. It targets 50% of the sequencer's block gas limit over a rolling 30-block window. Four days is an observation milestone. There is no total-duration setting.

## Prepare the existing devnet

Use Python 3.6 or newer for the supervisor. No additional Python packages are required.

Use chain 195 and the same account file used for the earlier benchmarks. Stop other traffic generators. Keep the sequencer, RPC replica, op-node, L1, and batcher running. Preserve the tested `FLASHBLOCK_SEND_OFFSET_MS=-100` override.

The command reuses the deployed contracts. It does not build node images, deploy contracts, or reset chain data. Do not run `make run` to start this test.

Run these commands from `/data/cliff/xlayer-toolkit/tools/adventure`:

```bash
go build -o ./adventure .
cast chain-id --rpc-url http://127.0.0.1:8123
cast rpc txpool_status --rpc-url http://127.0.0.1:8123
df -h /data/cliff
```

Expect chain ID 195 and an empty transaction pool. Verify that `testdata/accounts/accounts-5000.txt` and `testdata/artifacts/pqaccount.json` are the original files. The PQ artifact must identify an ML-DSA account with format `pubkey-calldata-v1`.

Create the configuration without printing the existing refill private key:

```bash
python3 - <<'PY'
import json
import os
from pathlib import Path

source = json.loads(Path('testdata/config-mldsa65-calldata.json').read_text())
config = json.loads(Path('testdata/config-stability.example.json').read_text())
config['senderPrivateKey'] = source['senderPrivateKey']
config['accounts'] = source['accounts']
config['accountOffset'] = source.get('accountOffset', '')
path = Path('testdata/config-stability.json')
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
os.fchmod(fd, 0o600)
with os.fdopen(fd, 'w') as stream:
    json.dump(config, stream, indent=2)
    stream.write('\n')
print('Created', path)
PY
```

The example contains the addresses from the December 18 RC benchmarks. If the chain or deployments changed, update the four addresses under `stability`. The refill account must differ from the benchmark accounts. Initialization simulates all three workloads and both swap directions before sending traffic. All selected accounts must already have AMM tokens and router allowances.

At 105M gas per second and 1 Gwei, execution fees alone consume about 36,288 devnet ETH in four days across all accounts. L1 data fees add to this amount. Existing account balances count toward the budget. Keep the refill account funded for continued operation.

Check free disk space on the filesystem holding Docker chain data as well as the output directory. Measure database growth during the first hour and extrapolate it before leaving the test unattended. The disk guard below checks the output filesystem. Put the output on the chain-data filesystem to cover both with that guard.

## Start and stop

Create a dedicated terminal session:

```bash
tmux new -s stability
```

Inside that session:

```bash
cd /data/cliff/xlayer-toolkit/tools/adventure
export SOAK_RUN_DIR="/data/cliff/bench-results/stability-$(date +%Y%m%d-%H%M%S)"
mkdir -p "$SOAK_RUN_DIR"
printf '%s\n' "$SOAK_RUN_DIR" > /data/cliff/bench-results/latest-stability-run.txt
python3 scripts/run-stability.py \
  -f testdata/config-stability.json \
  --binary ./adventure \
  --output "$SOAK_RUN_DIR" \
  --replica-rpc http://127.0.0.1:8223
```

Detach with `Ctrl-b`, then `d`. Reattach with `tmux attach -t stability`.

Press `Ctrl-C` once to stop. The generator stops new submissions, then collects receipts and retries unresolved transactions for up to `drainTimeoutSeconds`, which defaults to 300 seconds. A final `stop` event with `remaining: 0` confirms that this process has no unresolved transactions. It does not claim that another generator's pool entries have drained.

A reverted transaction, a missing business event, a detected canonical reorg, an exhausted refill account, or a transaction unresolved for three minutes stops new submissions and starts the same drain procedure. RPC observation failures pause submissions. The supervisor also requests shutdown below 10 GiB of free disk space. It does not restart or reset nodes.

To resume after a process or host restart, run the same command with the same config, account file, artifact, and output directory. The generator waits for the pool to empty, then reloads canonical balances and nonces. If existing pool entries cannot drain, resolve that condition before resuming. It never skips them automatically. Only one stability process can lock a given account file. Other legacy benchmark commands do not honor that lock and must remain stopped.

## Read the evidence

Inspect the most recent block sample:

```bash
SOAK_RUN_DIR=$(cat /data/cliff/bench-results/latest-stability-run.txt)
LATEST_METRICS=$(ls -1 "$SOAK_RUN_DIR"/metrics-*.jsonl | sort | tail -n 1)
tail -n 1 "$LATEST_METRICS" | jq .
tail -n 1 "$SOAK_RUN_DIR/monitor.jsonl" | jq .
```

The generator writes `metrics-*.jsonl`. Each block sample includes:

- `gasUsed`, `gasLimit`, and `weightedWindowUtilization` for total block gas usage.
- `targetTPS`, the offered rate selected by the controller.
- `pending`, the number of transactions whose outcome this process has not resolved.
- `counts`, in order: ERC20, AMM, ML-DSA-65, and native refill transactions.
- `submitted`, the number of distinct signed transactions attempted, including uncertain submissions. It is not proof of RPC acceptance.
- `successful` and `failed`, based on receipts and expected business events.
- `latencySecondsSum` and `maxLatencySeconds`, measured from initial send preparation to receipt observation. Divide the sum by successful plus failed receipts for the observed mean. Polling adds up to roughly one second during normal operation. These are not latency percentiles.
- `sendErrorsOrUncertain`, a count of RPC send errors or uncertain outcomes, including retries.

The supervisor writes `monitor.jsonl`, with Docker CPU, memory, block I/O, container restart counts, disk usage, and sequencer/replica latest, safe, and finalized heads. RPC failures remain visible in the samples. Compare latest heads for replica lag and safe/finalized heads for batch submission progress.

Detailed metrics rotate at 64 MiB with at most 16 files. The supervisor rotates at 32 MiB with eight backups. Docker container logs have a separate retention policy. Copy evidence elsewhere before its retention window expires.

Counters belong to a single process session and reset after a restart. Start and stop events delimit sessions. A crash can leave receipts unobserved by the previous process. Do not infer a complete cross-restart success rate from those counters. The chain and PQ contract counters can provide an independent reconciliation.

## Workload and controller settings

`weights: [1, 1, 1]` selects transaction types with equal probability by transaction count. It does not give each type an equal gas share. A fixed `seed` makes the random choices reproducible when execution follows the same path. Scheduling, account availability, and retries can change the resulting on-chain order.

ERC20 transfers move one smallest unit to the next benchmark account in a ring. They are nonzero transfers. The ring reuses token balances. An account with no token balance waits for incoming transfers instead of sending a known revert.

AMM swaps use the existing v4 `PoolSwapTest` router and a 1,000,000,000-unit input. The sender supplies native value for ETH-to-ADV swaps. Direction follows the most recently observed pool price back toward 1:1. Price limits stay inside the initialized liquidity range at ticks -500 and +500. Accounts need the ADV balances and allowances created by `uni-init`.

ML-DSA-65 uses the registered keys and the existing public-key-in-calldata format. It verifies real SDK-generated signatures through the devnet precompile. As in the earlier benchmark, signed messages are precomputed and reused. This measures on-chain verification, not end-user signing or a production AA replay-protection flow.

Each account has at most one unresolved transaction. An ambiguous RPC result retains the same nonce and signed bytes for retry. Total unresolved transactions are bounded by `maxPending` and the account count. The refill account has at most one transaction in flight.

The controller starts at `initialTPS`, observes a rolling `windowBlocks` window, and changes the offered rate by at most 20% per window. It holds the rate inside a 2.5 percentage-point deadband. A backlog over approximately two seconds of traffic reduces the rate. `maxTPS` caps the offered rate. Sustained demand from other generators would also consume the target block gas budget.

The occupancy target is a steady-state 30-block average near 50%, normally within 45% to 55% after warmup. Individual blocks can differ. Confirm convergence on the RC devnet before the unattended period. The local test verifies controller behavior in a simulated response model, not live RC throughput.

## Verify changes locally

Run these commands from `tools/adventure`:

```bash
go test -race ./...
go vet ./...
go build -o ./adventure .
python3 scripts/test-stability-local.py \
  --binary ./adventure \
  --output ../../.scratch-stability-local
```

The integration check requires `anvil` and `cast` on `PATH`. It deploys real ERC20 and v4 contracts on a separate local chain. It injects an exact-input PQ precompile test double, then checks three workload types, automatic native refill, graceful drain, and restart. It does not validate real precompile execution performance or four-day stability.

For the batcher OOM investigation, use [the batcher memory capture procedure](batcher-memory-capture.md). It enables opt-in Go metrics, heap captures, component failure detection, and a separate batcher RSS stop threshold.

### Local wrapper boundaries

Run the Python wrappers from `tools/adventure` with the local `./adventure` binary.
The supervisor reads a JSON file directly under `testdata`. Each run directory must
be a direct child of `/data/cliff/bench-results` or the trusted parent set in
`ADVENTURE_RESULTS_ROOT`. Use a private directory without symbolic links.
The local Anvil check uses the repository's `.scratch-stability-local` directory.

The supervisor only monitors the local devnet on 127.0.0.1 using ports 8123
(sequencer), 8223 (replica), 17300 (metrics) and 16060 (pprof). Monitoring
requests ignore proxy settings and reject redirects. For testnet runs use the
Go CLI directly. These wrapper restrictions do not change its RPC configuration.
