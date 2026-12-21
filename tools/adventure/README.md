# Adventure - X Layer Benchmark Tool

## 📖 Background

Adventure is a stress testing tool for X Layer (Optimism L2), using **20,000 accounts** for concurrent ERC20 token and native token transfer benchmarks to evaluate chain performance and stability.

## OKOne build

Set the build root to `tools/adventure`. Run `.okone-cicd/compile/build.sh` without
arguments on a Linux runner with Go 1.22 or newer, a C compiler and static libc
development files. Use the same CPU architecture for compilation and packaging.
The script initializes the pinned PQ SDK submodule if needed and writes a
statically linked Linux executable to `dist/adventure`. The compile job needs
no Docker CLI or daemon.

Publish only `dist/` as the compile artifact. Restore it under the same build
root before running the image job with `.okone-cicd/dockerfile/Dockerfile`.
The Docker build context must contain `dist/adventure`. The image job can
override `RUNTIME_IMAGE` with an Alpine-compatible base.

## Local Docker build

From the repository root, run these commands with Docker BuildKit enabled.
The first build exports the binary to `dist/adventure`. The second packages
it with the same runtime Dockerfile used in CI. Neither step pushes an image.

```bash
cd tools/adventure
./scripts/build-image.sh
docker run --rm adventure:local --help
```

To choose a tag and target architecture, run `./scripts/build-image.sh adventure:amd64 --platform linux/amd64` or `./scripts/build-image.sh adventure:arm64 --platform linux/arm64`. Cross-platform builds require a builder capable of running the target architecture. The runtime includes OpenSSL for testnet account generation.

The script forwards optional `BUILDER_IMAGE` and `RUNTIME_IMAGE` environment variables as Docker build arguments. They default to `golang:1.25-alpine` and `alpine:3.23`. Use Alpine-compatible replacements because both stages install packages with `apk`. The builder also needs the Go toolchain.

The build context excludes testdata. Mount the selected config read-only and persist the encrypted account cache, deployment journal and metrics in a separate volume. For an existing deployment, bind its original artifacts directory instead of using a new volume. The container runs as UID/GID 10001 by default. Ensure it can read the config and write to the artifacts directory.

The following example assumes an **already initialized** ML-DSA deployment in the named volume and the two environment variables described in the [testnet guide](docs/mixed-testnet.md). It performs a read-only check.

```bash
docker run --rm \
  -e XLAYER_TESTNET_RPC -e XLAYER_DEPLOYER_KEY \
  -v "$PWD/testdata/config-ml-dsa-65.json:/app/config.json:ro" \
  -v adventure-ml:/app/testdata/artifacts \
  adventure:local stability-bench -f /app/config.json --check
```

For a new deployment, use the same mounts with `stability-init -f /app/config.json` after checking the account range and budget. Initialization broadcasts transactions. Keep the same volume for subsequent checks and runs. Use separate volumes for different account ranges.

## 🚀 Usage

```bash
# ERC20 token stress test (deploy contract + distribute tokens + benchmark)
make erc20

# Or run manually:
adventure erc20-init 10ETH -f ./testdata/config.json 
adventure erc20-bench -f ./testdata/config.json --contract 0xContractAddress

# Uniswap v4 swap stress test (deploy v4 + ERC20 + pool, provision accounts, benchmark swaps)
make uni

# Or run manually. uni-init prints SwapRouter and ERC20 in its UNI_DEPLOYMENT line:
adventure uni-init 10ETH -f ./testdata/config.json
adventure uni-bench -f ./testdata/config.json --router 0xSwapRouter --token 0xERC20

# Gasless ERC20 stress test (deploy + register as gasless token + zero-gas-price benchmark)
make gasless
make gasless GASLESS_SCENARIO=approve   # run the approve scenario instead of transfer

# Or run manually (devnet: --contract is the gasless-init ERC20, used as both approve/transfer token):
# On 1952 / 196, set tokenApprove / tokenTransfer / approveSpender in config.json. No need to set --contract.
adventure gasless-init -f ./testdata/config.json
adventure gasless-bench -f ./testdata/config.json --scenario transfer --contract 0x8464135c8F25Da09e49BC8782676a84730C318bC

# On 1952 / 196, set tokenApprove / tokenTransfer / approveSpender in config.json to
# already-whitelisted tokens and run the bench directly (no --contract):
# On devnet set tokenApprove in config.json or --contract 0xContractAddress
adventure gasless-bench -f ./testdata/config.json --scenario approve

# Partition accounts across two benches running at the same time (no account/nonce collisions) via
# the accountOffset config field — see Configuration below. accountOffset applies to BOTH init and
# bench, so each partition runs its OWN init+bench with the SAME offset (init funds exactly the
# slice its bench sends from). config-gasless.json: "accountOffset":"0:1000"; config-erc20.json: "1000:5000":
adventure gasless-init  -f ./testdata/config-gasless.json                              # funds 0..999 + registers gasless token
adventure gasless-bench -f ./testdata/config-gasless.json --contract 0x<gaslessERC20>  # sends from 0..999
adventure erc20-init 10ETH -f ./testdata/config-erc20.json                             # funds 1000..4999 + deploys token
adventure erc20-bench   -f ./testdata/config-erc20.json   --contract 0x<erc20>         # sends from 1000..4999

# Hybrid stress test: alternates one gasless transfer and one normal (gas-paying) ERC20 transfer of
# the same token. hybrid-init deploys + whitelists an ERC20 and funds accounts with native gas AND
# the token.
make hybrid

# Or run manually (devnet: --contract is the hybrid-init ERC20, overriding config tokenTransfer):
adventure hybrid-init 10ETH -f ./testdata/config.json
adventure hybrid-bench -f ./testdata/config.json --contract 0xContractAddress

# On 1952 / 196, set tokenTransfer in config.json to an already gasless-whitelisted token and run the
# bench directly (no --contract):
adventure hybrid-bench -f ./testdata/config.json

# Native token stress test (distribute tokens + benchmark)
make native

# Or run manually:
adventure native-init 10ETH -f ./testdata/config.json
adventure native-bench -f ./testdata/config.json

# io bench
make io

# Or run manually:
adventure simulator-init 10ETH -f ./testdata/config.json
adventure io-bench -f ./testdata/config.json


# fib bench
make fib

# Or run manually:
adventure simulator-init 10ETH -f ./testdata/config.json
adventure fib-bench -f ./testdata/config.json

# create bench
make create

# Or run manually:
adventure native-init 10ETH -f ./testdata/config.json
adventure create-bench -f ./testdata/config.json



# Post-quantum precompile bench (ML-DSA-65 / SLH-DSA-SHA2-128s)
make precompile PRECOMPILE_SCHEME=ml-dsa     # or slh-dsa; PQ_KEYS=16 sets how many keys to register

# Or run manually (adventure signs the vectors itself with the xlayer-sdk Go SDK; needs the submodule, see below):
adventure precompile-init 10ETH --scheme slh-dsa --keys 16 -f ./testdata/config.json
adventure precompile-bench --scheme slh-dsa -f ./testdata/config.json
adventure precompile-status -f ./testdata/config.json   # signatures verified on-chain, per key

# Optional: export the signed vectors as JSON
make pq-vectors PRECOMPILE_SCHEME=slh-dsa
```

**Notes:**
- Ensure RPC node is running (default: `http://127.0.0.1:8123`)
- Configuration file located at `testdata/config.json`
- Test accounts file is auto-generated at `testdata/accounts/accounts-<N>.txt` from the `accounts` config value (e.g. `accounts-5000.txt` for 5000 accounts)
- Sender private key (for initialization) is configured in `testdata/config.json`

## 📝 Configuration

Edit `testdata/config.json` to adjust benchmark parameters:

```json
{
  "rpc": ["http://127.0.0.1:8123"],
  "accounts": 5000,
  "accountOffset": "",
  "senderPrivateKey": "0x59c6995e998f97a5a0044966f0945389dc9e86dae88c7a8412f4603b6b78690d",
  "concurrency": 20,
  "mempoolPauseThreshold": 50000,
  "targetTPS": 0,
  "maxBatchSize": 100,
  "gasPriceGwei": 100,
  "saveTxHashes": false,
  "tokenApprove": "",
  "approveSpender": "0x203B9aD06aeb929427E233587F0020661dd23B11",
  "tokenTransfer": "",
  "simulatorParams": {
    "simulatorConfig": {
      "load_accounts": 12,
      "update_accounts": 5,
      "create_accounts": 0,
      "load_storage": 49,
      "update_storage": 9,
      "delete_storage": 0,
      "create_storage": 2,
      "fib": 100
    }
  }
}
```

### Top-level fields

- **rpc**: RPC endpoint URLs (list; transactions are distributed across them)
- **accounts**: Number of benchmark accounts to use as both senders and receivers. On first run, `testdata/accounts/accounts-<N>.txt` is auto-generated with this many private keys and reused on subsequent runs
- **accountOffset**: Optional half-open sub-range `"start:end"` of the accounts file — `"0:4000"` uses accounts `0..3999`. Empty (the default) uses **all** accounts. It applies to **both** `*-init` (funds that slice) and `*-bench` (sends from that slice)
- **senderPrivateKey**: Private key used by `*-init` commands to deploy contracts and distribute tokens to the benchmark accounts
- **tokenApprove** / **tokenTransfer**: Gasless-whitelisted ERC20 used by `gasless-bench` for the `approve` / `transfer` scenarios respectively. On the local devnet (chain id 195) these are left empty and overridden by `gasless-init`'s freshly deployed ERC20 (the Makefile passes it via `--contract`); on 1952 / 196 set them to already-whitelisted tokens. `gasless-bench` sends zero-gas-price legacy transactions (gas price forced to `0`, ignoring `gasPriceGwei`); the node accepts them only because the token is whitelisted
- **approveSpender**: Spender address passed to `approve(spender, 0)` in the gasless `approve` scenario (any address works). Defaults to `0x203B9aD06aeb929427E233587F0020661dd23B11`

Note: on chain id 195 only, `gasless-init` enables gasless and registers the deployed ERC20 as a gasless transfer token using a built-in devnet owner key — no owner key is needed in the config.
- **concurrency**: Number of concurrent senders
- **mempoolPauseThreshold**: Mempool size threshold; sending pauses when the pending pool exceeds this value
- **targetTPS**: Target transactions per second. `0` means no rate limit
- **maxBatchSize**: Maximum transactions per batch (default `100`)
- **gasPriceGwei**: Gas price in Gwei
- **saveTxHashes**: Enable saving transaction hashes to `./txhashes.log` (default: `false`)

### Uniswap v4 benchmark

`uni-init` deploys an embedded build of v4-core's `PoolManager`, `PoolModifyLiquidityTest`, and
`PoolSwapTest`, plus an `Adventure Token (ADV)`. It creates a 0.3% ETH/ADV pool, adds liquidity,
funds the selected accounts with the native amount passed on the command line, and provisions each
account with `1,000,000 ADV` and an unlimited allowance to the swap router. The benchmark-only token
uses an owner batch initializer so setup does not require one approve transaction per account.

`uni-bench` repeatedly sends exact-input `ADV -> ETH` swaps (1 gwei of ADV per transaction). The
small input keeps the initialized pool usable for a long TPS run while exercising v4's complete
unlock, swap, ERC20 settlement, and native take path. Concurrency, RPC distribution, batching,
mempool backpressure, target TPS, account offsets, and transaction-hash output use the same top-level
configuration fields as `erc20-bench`. The target chain must support Cancun transient storage
(EIP-1153), which Uniswap v4's PoolManager uses.

### `simulatorParams.simulatorConfig` (used by `io-bench` / `fib-bench`)

These parameters are passed to the on-chain simulator contract to shape each transaction's workload:

- **load_accounts**: Number of account loads per tx (reads of existing accounts)
- **update_accounts**: Number of account updates per tx
- **create_accounts**: Number of new accounts created per tx
- **load_storage**: Number of storage slot reads per tx
- **update_storage**: Number of storage slot updates per tx
- **delete_storage**: Number of storage slot deletions per tx
- **create_storage**: Number of new storage slots written per tx
- **fib**: Fibonacci iteration count — controls CPU/compute load per tx (used by `fib-bench`)

## 🔐 Post-quantum precompile bench

Every tx is an ordinary EOA tx to `PQAccount` (`simulator/src/PQAccount.sol`), a minimal AA-style
verifier: each call carries the full PQ public key in calldata, checks its registered hash, verifies a signature through the XLayer
precompile (`0x…0100` ML-DSA-65, `0x…0101` SLH-DSA-SHA2-128s), and bumps a per-key counter.

- `precompile-init` first calls each precompile directly (valid signature must return 1, tampered
  must return 0) and aborts otherwise, so a node without the precompiles cannot produce a
  misleading TPS number. The precompiles exist only on XLayer chain ids (195 for devnet) and are on
  by default there; nothing needs enabling.
- adventure signs the vectors itself, in-process, with the xlayer-sdk Go PQC SDK (`pqc/go/mldsa`,
  `pqc/go/slhdsa`), vendored as the git submodule `third_party/xlayer-sdk`, pinned to a commit and
  wired in through a `replace` in `go.mod`. Initialise it once with
  `git submodule update --init tools/adventure/third_party/xlayer-sdk`. To move to a newer SDK
  commit, check it out inside the submodule and commit the new pointer. Keys and signatures depend
  only on the key index, so `precompile-init` (which registers public-key hashes) and
  `precompile-bench` (which signs again) agree exactly; every vector is verified before use.
  The number of keys comes from `--keys`, else `precompileParams.keys`, else 16 (`PQ_KEYS` in
  the Makefile); slh-dsa supports at most 256.
- `adventure pq-vectors` exports the same vectors as `testdata/pq-vectors-<scheme>.json`.
- One signed digest is reused per key, with no replay protection, so every tx pays for a full
  verification. Accounts are spread round-robin over the registered keys.
- `precompileParams.invalidRatio` (0..1) makes that fraction of keys send a tampered signature; those
  txs revert after paying for verification.
- `register(id, pk)` stores only `keccak256(pk)`. Both execute methods take
  `(uint256 id, bytes32 digest, bytes pk, bytes sig)`. Each verification reads one key-hash slot
  and checks the supplied public key, rather than loading the full key from storage. The success
  counter still reads and writes storage. This benchmark is not a production AA wallet: registration
  is unrestricted, outer transactions use ECDSA, and signed digests are replayed deliberately.
- ML-DSA-65 calldata is 5,476 bytes, including its 1,952-byte public key and 3,309-byte signature.
  SLH-DSA calldata is 8,100 bytes. These sizes include the selector and ABI padding. Larger calldata
  can trigger the EIP-7623 floor, so removing public-key SLOADs does not guarantee lower total gas.
  The old storage-key gas measurements do not apply; use the new init estimate and actual receipts.
- After updating, re-run `precompile-init` to deploy the new contract. Old
  `testdata/artifacts/pqaccount.json` files are rejected by their missing or incompatible `format`.
  Fresh artifacts identify `format=pubkey-calldata-v1`; `precompile-bench` and `precompile-status`
  both use that deployment. No node image rebuild or devnet reset is needed.
- Changing `PQAccount.sol` requires regenerating `bench/pq_account.go` (command in its header).

### Continuous mixed stability test

Run `adventure stability-bench` to mix ERC20, Uniswap v4, and ML-DSA-65 calldata transactions until manually stopped. The controller targets 50% block gas utilization over 30 blocks. See [the stability runbook](docs/stability-bench.md) for the existing RC deployments, configuration generation, bounded monitoring logs, native refill, shutdown, and restart procedures.
