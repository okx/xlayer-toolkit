# Compare ML-DSA public key placement through ERC-4337

This devnet experiment uses the OKX SmartWallet factory and implementation at revision `7f37a0c8a186efeb262d69442ee6ff49f69836b7`. Each L2 transaction calls EntryPoint v0.7 `handleOps` with one UserOperation. The wallet checks its registered owner and validates a fresh ML-DSA signature before calling `BenchMint.mint(1)`.

The calldata arm supplies `pk || signature` to an external validator. The storage arm registers the complete public key in the validator contract and supplies only the signature. Both wallets retain the upstream key-hash owner configuration. The storage registry is shared by wallets and indexed by the public key hash. It is outside the wallet proxy storage.

Both arms retain the same wallet signature header, gas limits, fee caps, EntryPoint, operation count per transaction and mint call. The calldata difference for the current ABI is exactly 1,952 bytes. The local mint smoke run produces 6,180-byte and 4,228-byte handleOps calldata, respectively. Measure complete `handleOps` calldata and compressed channel bytes separately. Setup transactions and public key registration are excluded from measured load.

## Build

Run from the toolkit checkout root with Go and Foundry installed.

```sh
git submodule update --init --recursive --depth 1 \
  tools/smartwallet-bench/contracts/lib/okx-smart-wallet \
  tools/adventure/third_party/xlayer-sdk
forge build --root tools/smartwallet-bench/contracts
go -C tools/adventure build -o smartwallet-bench ./cmd/smartwallet-bench
forge test --root tools/smartwallet-bench/contracts
go -C tools/adventure test ./cmd/smartwallet-bench
```

The Go tests derive and check all 20,000 public keys for uniqueness. Solidity tests drive real EntryPoint `handleOps`, wallet nonce rejection, both validators and mint execution. They mock the ML-DSA precompile and assert its complete input. The Go tests verify real SDK signatures. X Layer precompile compatibility still requires a devnet smoke run.

## Prepare one arm

Stop other generators first. Keep the same chain configuration, batcher build, batch type, compression quality, frame target and resource limits for both arms. Use fresh matched devnets for the measured comparison, including the same initial chain state. Run deployment and funding before recording load.

The tool permits chain ID 195 only. Test seeds are deterministic and public. Never use these keys for assets outside a disposable devnet.

Run these commands from `tools/adventure`. Use an existing adventure configuration containing the devnet funding key. The command reads that key from the file and does not print it. Preserve the existing `accounts-20000.txt` file. Fund these 20,000 outer transaction senders through the existing `native-init` command if needed.

```sh
CONFIG=testdata/config-adaptive-mldsa300-hour.json
./adventure native-init 1ETH -f "$CONFIG"
./smartwallet-bench entrypoint --config "$CONFIG"

# Select calldata or storage, and use a separate manifest for each fresh chain.
MODE=calldata
./smartwallet-bench init \
  --config "$CONFIG" \
  --mode "$MODE" \
  --accounts 20000 \
  --manifest "testdata/smartwallet-$MODE.json"
```

The EntryPoint command verifies the pinned CREATE2 address before deploying. It uses the official `@account-abstraction/contracts@0.7.0` creation bytecode and the public deterministic deployment proxy bootstrap transaction. If the devnet rejects unprotected bootstrap transactions, provision the standard deployment proxy in devnet genesis before starting the experiment. Do not substitute a different EntryPoint address. The wallet fixes the standard v0.7 address.

Initialization creates 20,000 distinct wallet proxies and assigns key index i to wallet i. The same public-key corpus is used for both arms. It deposits 1 ETH into EntryPoint for each wallet by default. Setup runs in batches of eight and checkpoints the manifest after each mined transaction. A restart at a checkpoint can top up a previously mined batch if the process stopped before writing its checkpoint. Record setup costs separately.

Do not reuse a manifest after resetting the chain. Use a new path. Initialization checks that its saved environment still has deployed code. Stop load and confirm its last transaction block has become safe before changing cases or resetting the chain.

## Verify the real precompile

After preparation, run a small smoke load on the X Layer devnet before scheduling a long test. The local Anvil test uses a verification stub and cannot replace this step.

```sh
./smartwallet-bench run \
  --config "$CONFIG" \
  --manifest "testdata/smartwallet-$MODE.json" \
  --output "testdata/smartwallet-smoke-$MODE-$(date -u +%Y%m%dT%H%M%SZ)" \
  --accounts 20000 --tps 1 --workers 4 --duration 5s
```

Require zero failed operations and a matching mint for each successful operation. The run advances wallet and relayer nonces. Later runs read their current nonces again.

## Run and observe

Start at 25 or 50 UserOperations per second. The diverse corpus changes compressibility and DA consumption, so the previous 16-key stability result is not a capacity prediction.

Use tmux. From `tools/adventure`, run one prepared arm.

```sh
python3 ../smartwallet-bench/scripts/run-case.py \
  --config "$CONFIG" \
  --manifest "testdata/smartwallet-$MODE.json" \
  --output "/data/cliff/bench-results/smartwallet-$MODE-$(date -u +%Y%m%dT%H%M%SZ)" \
  --tps 50 --minutes 10
```

The runner uses a fixed offered rate and bounded in-flight operations. It does not use the adventure stability controller. It serializes each wallet through receipt completion, then advances its nonce. The account order is one deterministic permutation, repeated only after all 20,000 accounts have been visited. It computes a fresh signature over each wallet UserOperation hash and nonce.

The wrapper captures batcher metrics and safe progress, requests a forced-GC heap profile every five minutes during load, and observes recovery for ten minutes after successful load completion. It requests a graceful load stop at 12 GiB RSS or less than 30 GiB free disk. It keeps the batcher running. Observer failures appear in its JSON output and need investigation before accepting the run.

`operations.jsonl` records one matching successful `UserOperationEvent` and one matching mint event per accepted result. An outer transaction receipt with status 1 alone is insufficient. A send, validation or execution failure stops admission and drains existing workers. Receipt counts are observations before rollup safety or L1 finality. Compare them with safe progress separately.

`report.json` includes per-block UserOperation counts, unique public-key counts and duplicate occurrences. It covers operations issued by this runner. It does not claim uniqueness for unrelated chain traffic. Each report should show 20,000 distinct public keys once the load has covered a complete account cycle, and zero or explained duplicate keys within a block.

Before raising the rate, compare actual successful UserOperations/s, transaction calldata bytes, execution gas, batcher CPU, post-GC memory, safe gap and published blobs per successful UserOperation. Include all channels required to make the last load block safe. A fixed ten-minute observer can finish before an overloaded batcher drains.

## Source provenance

- Wallet and dependencies are pinned by Git submodule gitlinks.
- Wallet source is MIT licensed, with its license retained in the submodule.
- EntryPoint creation bytecode and ABI come from the published npm package `@account-abstraction/contracts@0.7.0`, which is GPL-3.0 licensed. The adjacent license is retained.
- Deployment proxy transaction comes from `https://github.com/Arachnid/deterministic-deployment-proxy/blob/master/README.md`.
- The ML-DSA implementation is the toolkit pinned X Layer SDK submodule.
