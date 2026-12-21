package bench

import (
	"context"
	"errors"
	"math/big"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
)

func lifecycleRunner(t *testing.T) *stabilityRunner {
	t.Helper()
	dir := t.TempDir()
	log, err := newStabilityLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	w := &stabilityWorkload{cfg: StabilityConfig{WindowBlocks: 2, MaxTPS: 100, TargetUtilization: .5, DrainTimeoutSeconds: 1},
		sqrtPrice: big.NewInt(1), pq: []stabilityTemplate{{kind: stabilityPQ}}, accounts: []*stabilityAccount{{}}}
	return &stabilityRunner{w: w, price: big.NewInt(1), log: log, pendingFile: filepath.Join(dir, "pending.json"),
		rate: 10, pending: make(map[common.Hash]*stabilityPending), latencies: make(latencyHistogram)}
}

func TestCanceledSessionWritesFinalStatus(t *testing.T) {
	for _, profile := range []string{"devnet", "testnet"} {
		t.Run(profile, func(t *testing.T) {
			r := lifecycleRunner(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			chain := big.NewInt(195)
			want := "completed"
			if profile == "testnet" {
				chain = big.NewInt(1952)
				r.w.cfg.Testnet = &mixedConfig{Duration: 10, RunLimit: "1ETH", MaxTx: 1}
				want = "failed" // Testnet cannot report a successful run with zero submissions.
			}
			err := r.run(ctx, r.w.cfg, 1, chain, r.log.dir)
			if (err != nil) != (want == "failed") || r.summary.Status != want {
				t.Fatalf("status %s: %v", r.summary.Status, err)
			}
			recovered, err := recoverStabilitySummary(r.log.dir)
			if err != nil || recovered.Status != want {
				t.Fatalf("recovery %s: %v", recovered.Status, err)
			}
		})
	}
}

func TestReceiptBatchAtomicValidation(t *testing.T) {
	r := lifecycleRunner(t)
	sender := &stabilityAccount{busy: true, balance: big.NewInt(100)}
	receiver := &stabilityAccount{busy: true, balance: big.NewInt(3)}
	tx := types.NewTransaction(7, receiver.address, big.NewInt(20), 21000, big.NewInt(2), nil)
	r.pending[tx.Hash()] = &stabilityPending{tx: tx, account: sender, first: time.Now(),
		template: stabilityTemplate{kind: stabilityRefill, receiver: receiver}}
	block := common.Hash{1}
	receipt := &types.Receipt{TxHash: tx.Hash(), BlockHash: block, Status: 1, GasUsed: 3}
	if err := r.applyReceipts(block, []*types.Receipt{receipt, {BlockHash: common.Hash{2}}}); err == nil {
		t.Fatal("accepted a mixed block")
	}
	if !sender.busy || sender.nonce != 0 || len(r.pending) != 1 {
		t.Fatal("partially applied an invalid batch")
	}
	if err := r.applyReceipts(block, []*types.Receipt{receipt, receipt}); err != nil {
		t.Fatal(err)
	}
	if sender.balance.Int64() != 74 || receiver.balance.Int64() != 23 || sender.busy || receiver.busy || sender.nonce != 8 {
		t.Fatal("incorrect refill accounting")
	}
	if r.counts[stabilityRefill].Successful != 1 || len(r.latencies) != 0 {
		t.Fatal("duplicate or business metric contamination")
	}
}

func TestRevertedReceiptReleasesAccounts(t *testing.T) {
	r := lifecycleRunner(t)
	sender := &stabilityAccount{busy: true, balance: big.NewInt(50)}
	receiver := &stabilityAccount{busy: true, balance: big.NewInt(1)}
	tx := types.NewTransaction(3, receiver.address, big.NewInt(10), 21000, big.NewInt(2), nil)
	p := &stabilityPending{tx: tx, account: sender, first: time.Now(), template: stabilityTemplate{kind: stabilityRefill, receiver: receiver}}
	r.pending[tx.Hash()] = p
	err := r.acceptReceipt(p, &types.Receipt{TxHash: tx.Hash(), GasUsed: 2, EffectiveGasPrice: big.NewInt(3)})
	if !errors.Is(err, errStabilityInvariant) || sender.busy || receiver.busy || sender.nonce != 4 ||
		sender.balance.Int64() != 44 || receiver.balance.Int64() != 1 || r.counts[stabilityRefill].Failed != 1 {
		t.Fatalf("revert did not charge just the effective fee: %v", err)
	}
}

func TestSwapDirectionAndPrice(t *testing.T) {
	r := lifecycleRunner(t)
	r.w.cfg.Testnet = &mixedConfig{}
	r.w.poolID = common.Hash{7}
	p := &stabilityPending{template: stabilityTemplate{kind: stabilityAMM, value: big.NewInt(1)}}
	topic := crypto.Keccak256Hash([]byte("Swap(bytes32,address,int128,int128,uint160,uint128,int24,uint24)"))
	event := &types.Log{Topics: []common.Hash{topic, r.w.poolID}, Data: make([]byte, 96)}
	receipt := &types.Receipt{Logs: []*types.Log{nil, event}}
	event.Data[31], event.Data[63], event.Data[95] = 1, 1, 42
	if err := r.validateEvent(p, receipt); err == nil {
		t.Fatal("same sign accepted")
	}
	event.Data[32] = 0xff
	if err := r.validateEvent(p, receipt); err == nil || r.w.sqrtPrice.Int64() != 1 {
		t.Fatal("wrong direction mutated price")
	}
	event.Data[0], event.Data[32] = 0xff, 0
	if err := r.validateEvent(p, receipt); err != nil || r.w.sqrtPrice.Int64() != 42 {
		t.Fatalf("valid swap: %v", err)
	}
	event.Data = event.Data[:64]
	if err := r.validateEvent(p, receipt); err == nil {
		t.Fatal("truncated swap accepted")
	}
}

func TestWindowAndFeeFloor(t *testing.T) {
	r := lifecycleRunner(t)
	fee := hexutil.Big(*big.NewInt(10))
	for n := uint64(1); n <= 3; n++ {
		h := &stabilityHeader{GasUsed: hexutil.Uint64(n * 10), GasLimit: 100, BaseFee: &fee}
		if err := r.advanceCursor(n, h); err != nil {
			t.Fatal(err)
		}
	}
	if r.cursor != 3 || r.lastControl != 2 || r.price.Int64() != 12 || len(r.gasWindow) != 2 || r.gasWindow[0] != 20 {
		t.Fatal("bad rolling window")
	}
	r.w.cfg.Testnet = &mixedConfig{}
	rate := r.rate
	fee = hexutil.Big(*big.NewInt(100))
	if err := r.advanceCursor(4, &stabilityHeader{GasLimit: 100, BaseFee: &fee}); err != nil {
		t.Fatal(err)
	}
	if r.price.Int64() != 12 || r.rate != rate {
		t.Fatal("testnet fee or rate changed")
	}
}

// The test server deliberately implements no transaction submission methods.
type readOnlyReplica struct {
	preflightNode
	keyHash common.Hash
}

func (readOnlyReplica) ChainId() hexutil.Uint64                     { return 1952 }
func (n readOnlyReplica) Call(map[string]any, string) hexutil.Bytes { return n.keyHash.Bytes() }

func TestReadOnlyTestnetSession(t *testing.T) {
	ctx := context.Background()
	raw, err := openSSLRandom(ctx, 2*scalarSize)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(raw)
	t.Setenv("XLAYER_BENCH_ACCOUNTS", hexutil.Encode(raw[:scalarSize])+" "+hexutil.Encode(raw[scalarSize:]))
	vectors, err := SignPQVectors(SchemeMLDSA, 1)
	if err != nil {
		t.Fatal(err)
	}
	server := rpc.NewServer()
	defer server.Stop()
	if err = server.RegisterName("eth", readOnlyReplica{keyHash: crypto.Keccak256Hash(vectors[0].pk)}); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(server)
	defer httpServer.Close()
	t.Setenv("XLAYER_TESTNET_RPC", httpServer.URL)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Error(err)
		}
	})
	const file = "profile.json"
	const profile = `{"accounts":2,"gasPriceGwei":1,"maxBatchSize":2,"precompileParams":{"keys":1},
        "stability":{"initialTPS":1,"testnet":{"accountSource":"environment","durationSeconds":1,
        "maxTransactions":1,"fundingPerAccount":"1ETH","l1ReservePerTx":"0.001ETH",
        "initLimit":"5ETH","runLimit":"1ETH","mix":{"ml-dsa-65":1}}}}`
	if err = os.WriteFile(file, []byte(profile), 0600); err != nil {
		t.Fatal(err)
	}
	base, s, err := readStabilityConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	w, err := stabilityAccounts(ctx, base, s, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = StabilityCheck(ctx, file); err == nil || !strings.Contains(err.Error(), "stability-init") {
		t.Fatalf("missing deployment: %v", err)
	}
	var m mixedManifest
	if err = m.load(w); err != nil {
		t.Fatal(err)
	}
	m.Ready, m.MLOnly, m.Keys = true, true, 1
	m.ML = pqArtifact{Format: pqCalldataFormat, Scheme: SchemeMLDSA, PQAccount: common.Address{1}.Hex(), GasLimit: 50000, Keys: 1}
	if err = writeMixed(mixedPath, m); err != nil {
		t.Fatal(err)
	}
	// A ready journal must let init verify the deployment without a deployer
	// or any submission RPC, and must release the lock before the next check.
	t.Setenv("XLAYER_DEPLOYER_KEY", "")
	if err = StabilityInit(ctx, file); err != nil {
		t.Fatal(err)
	}
	if err = StabilityCheck(ctx, file); err != nil {
		t.Fatal(err)
	}
	if err = writeMixed(pendingPath, []mixedPending{{Hash: common.Hash{1}}}); err != nil {
		t.Fatal(err)
	}
	if err = StabilityCheck(ctx, file); err == nil || !strings.Contains(err.Error(), "reconcile previous") {
		t.Fatalf("unresolved journal: %v", err)
	}
}
