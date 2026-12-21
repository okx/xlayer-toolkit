# Capture batcher memory during a devnet rerun

Use this procedure to distinguish live Go heap growth from retained idle heap and Docker memory accounting. Keep the previous workload and batcher settings for the first run. No total run duration is imposed. Observe the first hour and continue only while resources and evidence collection remain healthy.

## Preserve the failed run

Before rebuilding the devnet, preserve its logs, generated configuration, old L1 state, old L2 state, and benchmark deployment artifacts. Stop devnet writers before moving database directories. Keep this backup outside the devnet directory because `make run` invokes `clean.sh`.

Do not use global Docker prune. The mainnet containers are a separate project. Do not delete the previous stability result directory.

A fresh chain needs fresh `erc20-init`, `uni-init`, and `precompile-init` deployments. Preserve the account keys, but replace the old contract addresses and PQ artifact with the new deployment outputs. The addresses in `config-stability.example.json` belong to the prior run and must not be assumed valid on a rebuilt chain.

## Enable observation and resource limits

Merge `devnet/docker-compose.batcher-profile.yml` after the base compose and generated cluster compose. It adds:

- Batcher metrics on host `127.0.0.1:17300`.
- Batcher pprof on host `127.0.0.1:16060`.
- A 16 GiB Docker hard memory limit for each devnet EL and the batcher, with no additional swap allowance.
- A 100 MiB, ten-file Docker log policy for those three containers.
- The previously tested sequencer `FLASHBLOCK_SEND_OFFSET_MS=-100` value.

The override does not change `brotli-10`, poll interval, channel duration, pending L1 transaction limit, or Go GC environment variables. Resource limits and profiling are explicit differences from the original run; record them when comparing results.

For a fresh devnet launch, retain the other existing `.env` values and set:

```text
COMPOSE_FILE=docker-compose.yml:docker-compose.cluster.yml:docker-compose.batcher-profile.yml
```

This must be set before starting devnet components, so memory limits apply from startup. On an existing devnet, compose changes require container recreation. Do not recreate failed-run containers until their logs and metadata are preserved.

Check the endpoints after the devnet is ready:

```bash
curl -fsS --max-time 10 http://127.0.0.1:17300/metrics \
  | grep -E 'process_resident_memory_bytes|go_memstats_heap_(alloc|inuse|idle|released)_bytes|go_memstats_num_gc'
curl -fsS --max-time 10 http://127.0.0.1:16060/debug/pprof/
```

Do not start the load if these endpoints fail. The bind addresses restrict host access to localhost. Other containers on the same Docker network can still access the container endpoints.

## Start the instrumented mixed workload

After initializing all workloads and creating a config with the new addresses, run from `tools/adventure` inside a dedicated tmux session:

```bash
export SOAK_RUN_DIR="/data/cliff/bench-results/batcher-memory-$(date +%Y%m%d-%H%M%S)"
mkdir -p "$SOAK_RUN_DIR"
printf '%s\n' "$SOAK_RUN_DIR" > /data/cliff/bench-results/latest-stability-run.txt

docker cp op-batcher:/app/op-batcher/bin/op-batcher "$SOAK_RUN_DIR/op-batcher"

python3 scripts/run-stability.py \
  -f testdata/config-stability.json \
  --binary ./adventure \
  --output "$SOAK_RUN_DIR" \
  --replica-rpc http://127.0.0.1:8223 \
  --batcher-metrics-url http://127.0.0.1:17300/metrics \
  --batcher-pprof-url http://127.0.0.1:16060 \
  --batcher-max-rss-gib 12 \
  --heap-interval 300 \
  --heap-growth-gib 1 \
  --require-devnet-running \
  --min-free-gib 30
```

No node image rebuild is required for these flags. The monitor supports Python 3.6 and uses the standard library.

The supervisor records the existing resource/head samples plus a `batcher_go` event with Go memory and batcher metrics. Its terminal prints RSS, HeapAlloc, and HeapReleased at each successful sample. These samples distinguish the batcher process RSS from Docker's container memory figure.

It captures a binary heap profile at the first successful sample, every five minutes, or after RSS increases by at least 1 GiB relative to the last capture. It retains the baseline and the newest eleven profiles, with a 128 MiB capture limit per file. Profiles use the runtime's sampled heap accounting. They do not force GC and are not an exact instantaneous census of every live object.

At 12 GiB RSS, the supervisor requests the generator to stop, attempts a final profile, and then stops only `op-batcher`. The EL container limits provide additional protection; they can also terminate a run before a batcher threshold is reached. An exited monitored EL or batcher, repeated metrics failures, failed profile capture, or low output-filesystem space also stops new load. Failed evidence capture does not automatically stop every node. Preserve the final events and inspect the failure before another run.

The RSS threshold is sampled and not a hard limit. The Docker limits are hard limits. Neither guarantees that all host memory pressure is eliminated. Keep adequate host headroom and watch the other services.

Pressing Ctrl-C requests a normal generator stop and drain. Except for the batcher RSS guard, the supervisor does not automatically stop node containers.

## Inspect and compare

Find the newest memory sample:

```bash
jq -c 'select(.event == "batcher_go") | {time, values}' \
  "$SOAK_RUN_DIR/monitor.jsonl" | tail -n 1
```

Compare profile files with the saved binary:

```bash
ls -lh "$SOAK_RUN_DIR"/batcher-heap-*.pb.gz

go tool pprof -top -inuse_space \
  "$SOAK_RUN_DIR/op-batcher" /path/to/later-heap.pb.gz

go tool pprof -top -inuse_space \
  -base /path/to/baseline-heap.pb.gz \
  "$SOAK_RUN_DIR/op-batcher" /path/to/later-heap.pb.gz
```

Replace the two profile paths with actual files. Focus on allocation stacks that account for the growing live heap. Compare `alloc_space` separately to identify high allocation churn; it is cumulative and does not by itself prove retained memory.

Interpretation:

- Growing HeapAlloc and in-use profile differences indicate increasing retained heap.
- Flat HeapAlloc with rising or persistently high RSS needs inspection of idle/released heap, stacks, runtime memory, and native allocations.
- Growth tied to channel/block counts suggests retained batching data, but heap stacks must identify its owners.
- A drop after safe advancement/pruning is evidence of backlog-linked retention. Do not require RSS to immediately fall after every object release.

Use the same workload and capture settings for a later candidate-fix run. A shorter, memory-capped run can establish growth and identify objects without reproducing a host-wide OOM. It does not establish four-day stability.


## Capture after forced GC for A/B verification

Add `--heap-force-gc` to the supervisor command in both newly initialized comparison runs. Each heap request then uses `heap?gc=1`, saves a `.gc.pb.gz` file, and emits a `batcher_go_after_gc` metrics sample. The original `batcher_go` event is the pre-capture sample. Forcing GC changes normal collection behavior, so compare baseline and fixed runs with this setting matched. The existing non-forced-GC run remains useful evidence but is not a matched post-GC baseline.

The queue-reference candidate and its regression runner are in the optimism branch `feature/xlop-1376-batcher`, documented in `docs/ai/batcher-memory-ab.md` there. A test-machine failure to build the package is not evidence that the GC regression reproduced.

## Start matched baseline and fixed devnets

After building `op-stack:batcher-ab-baseline` and `op-stack:batcher-ab-fixed`, run from `devnet`:

```bash
bash scripts/rerun-batcher-ab.sh baseline --fresh-devnet
```

The explicit `--fresh-devnet` argument authorizes creating a new chain. The helper first requires the generator to have exited, saves configuration and container evidence, stops only the devnet compose project, then moves the old L1/L2 state into a snapshot directory next to the toolkit checkout. It leaves the previous benchmark result directory intact. It selects only the batcher image through a compose override and skips node image rebuilds. It never operates on mainnet containers. The backup contains private configuration; do not publish it.

After the baseline completes and its evidence is saved, use the same helper with `fixed --fresh-devnet`. Reinitialize all workloads on each new chain, regenerate the config from actual deployment logs, and use a separate output directory and saved binary for each case.

For controlled forced-GC observation, use `--heap-force-gc --heap-interval 300 --heap-growth-gib 1024` on both runs. The 1024 GiB growth threshold is intentionally unreachable under the 16 GiB container cap, so growth-triggered profiles do not give the two variants different forced-GC frequencies. Profiles are taken at startup, five-minute intervals, and the RSS guard. A guard-triggered final capture is an additional terminal observation, not a matched elapsed-time comparison point.


### Resume after a non-TTY init failure

The one-off init containers in `3-op-init.sh` use `docker compose run -T` so startup also works from redirected stdin. If an older checkout failed with `the input device is not a TTY` immediately after `Initializing selected Reth service`, do not rerun `make run`: L1 contracts have already been deployed.

Apply the `-T` fix. Before re-entering `3-op-init.sh`, remove only the generated `.config.legacyXLayerBlock` JSON key with jq so its existing sed insertion does not duplicate it. Then run `3-op-init.sh`, `4-op-start-service.sh`, `scripts/enable-gasless.sh`, `5-run-op-succinct.sh`, and `6-run-kailua.sh` in that order. This recovery is for the failed pre-start initialization stage, not for reinitializing an active L2 node.
