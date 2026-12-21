#!/usr/bin/env bash
# Back up the current devnet, then create a fresh chain for one matched A/B run.
set -euo pipefail
umask 077

variant=${1:-}
if [[ "$variant" != baseline && "$variant" != fixed ]] || [[ "${2:-}" != --fresh-devnet ]] || [[ $# != 2 ]]; then
  echo "Usage: bash scripts/rerun-batcher-ab.sh {baseline|fixed} --fresh-devnet" >&2
  exit 1
fi
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
devnet_dir=$(cd "$script_dir/.." && pwd)
repo_dir=$(cd "$devnet_dir/.." && pwd)
parent_dir=$(dirname "$repo_dir")
image="op-stack:batcher-ab-$variant"
cd "$devnet_dir"

for program in docker python3 make pgrep; do
  command -v "$program" >/dev/null || { echo "Missing command: $program" >&2; exit 1; }
done
[[ -f .env && -f docker-compose.cluster.yml && -f docker-compose.batcher-profile.yml ]] || {
  echo "Expected an existing devnet configuration; no state was changed." >&2
  exit 1
}
docker image inspect "$image" >/dev/null
# Ensure the previous generator has exited before changing its chain. No process is killed here.
if pgrep -f '[a]dventure stability-bench' >/dev/null; then
  echo "A stability generator is still running. Stop it and allow it to drain before rerunning." >&2
  exit 1
fi

mkdir -p "$parent_dir/devnet-snapshots" "$parent_dir/bench-results"
backup=$(mktemp -d "$parent_dir/devnet-snapshots/before-batcher-ab-$variant-$(date +%Y%m%d-%H%M%S)-XXXXXX")
printf '%s\n' "$backup" > "$parent_dir/bench-results/latest-devnet-backup.txt"
echo "Preserving previous evidence and chain state in $backup"
cp -a .env config-op "$backup/"
cp -a ../tools/adventure/testdata "$backup/adventure-testdata"
for file in docker-compose*.yml; do cp -a "$file" "$backup/"; done
git -C "$repo_dir" rev-parse HEAD > "$backup/toolkit-commit.txt"
for container in op-batcher op-reth-seq op-reth-rpc op-seq op-rpc l1-geth; do
  docker inspect "$container" > "$backup/$container-inspect.json"
  docker logs --timestamps --tail 20000 "$container" > "$backup/$container.log" 2>&1
done

# Explicit files keep the stop scoped to this devnet compose project.
docker compose -f docker-compose.yml -f docker-compose.cluster.yml \
  -f docker-compose.batcher-profile.yml stop --timeout 180
for container in op-batcher op-reth-seq op-reth-rpc op-seq op-rpc l1-geth l1-beacon-chain l1-validator; do
  if [[ "$(docker inspect --format '{{.State.Running}}' "$container")" != false ]]; then
    echo "$container is still running; refusing to move chain data." >&2
    exit 1
  fi
done

for path in data l1-geth/execution/geth l1-geth/execution/keystore \
  l1-geth/execution/genesis.json l1-geth/consensus/beacondata \
  l1-geth/consensus/validatordata l1-geth/consensus/genesis.ssz; do
  if [[ -e "$path" ]]; then
    mkdir -p "$backup/$(dirname "$path")"
    mv "$path" "$backup/$path"
  fi
done

python3 - "$variant" <<'PY'
from pathlib import Path
import sys
p = Path('.env')
updates = dict(
    BATCHER_AB_IMAGE='op-stack:batcher-ab-' + sys.argv[1],
    COMPOSE_FILE='docker-compose.yml:docker-compose.cluster.yml:docker-compose.batcher-profile.yml:docker-compose.batcher-ab.yml',
    SKIP_OP_STACK_BUILD='true', SKIP_OP_CONTRACTS_BUILD='true',
    SKIP_OP_GETH_BUILD='true', SKIP_OP_RETH_BUILD='true')
lines = []
for line in p.read_text().splitlines():
    key = line.split('=', 1)[0].strip()
    if key in updates:
        line = key + '=' + updates.pop(key)
    lines.append(line)
lines.extend(k + '=' + v for k, v in updates.items())
p.write_text('\n'.join(lines) + '\n')
PY
unset COMPOSE_FILE BATCHER_AB_IMAGE
docker compose config --quiet
echo "Starting fresh $variant devnet with $image. Previous chain is backed up, not deleted."
make run

docker inspect op-batcher --format '{{.Name}} image={{.Config.Image}} id={{.Image}} limit={{.HostConfig.Memory}}'
echo "Fresh devnet ready. Reinitialize ERC20, AMM and ML-DSA contracts before starting load."
echo "Previous run backup: $backup"
