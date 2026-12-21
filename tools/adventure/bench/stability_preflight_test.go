package bench

import (
	"context"
	"errors"
	"math/big"
	"math/rand"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

// Only the reads required for ML-only preflight are registered. Any ERC20
// or AMM call would fail the test with an unknown method.
type preflightNode struct{}

func (preflightNode) GetBalance(common.Address, string) hexutil.Big {
	return hexutil.Big(*big.NewInt(42))
}
func (preflightNode) GetTransactionCount(common.Address, string) hexutil.Uint64 { return 7 }
func (preflightNode) EstimateGas(map[string]any) hexutil.Uint64                 { return 50000 }
func (preflightNode) GetBlockReceipts(string) []*types.Receipt                  { return []*types.Receipt{} }
func (preflightNode) GetBlockByNumber(tag string, _ bool) stabilityHeader {
	if tag == "0x1" {
		return stabilityHeader{Number: 1, Hash: common.Hash{1}, GasLimit: 100}
	}
	return stabilityHeader{Number: 2, Hash: common.Hash{2}, ParentHash: common.Hash{1}, GasLimit: 100}
}

func TestMLOnlyPreflightAndCollection(t *testing.T) {
	server := rpc.NewServer()
	defer server.Stop()
	if err := server.RegisterName("eth", preflightNode{}); err != nil {
		t.Fatal(err)
	}
	client := rpc.DialInProc(server)
	defer client.Close()
	log, err := newStabilityLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cfg := &mixedConfig{}
	cfg.weights[stabilityPQ] = 1
	w := &stabilityWorkload{cfg: StabilityConfig{Testnet: cfg, WindowBlocks: 2},
		rng: rand.New(rand.NewSource(1)), sqrtPrice: new(big.Int),
		pq: []stabilityTemplate{{kind: stabilityPQ, gas: 50000, value: new(big.Int)}}}
	for i := 1; i <= 15; i++ {
		w.accounts = append(w.accounts, &stabilityAccount{address: common.Address{19: byte(i)}, tokenBalance: new(big.Int)})
	}
	r := stabilityRunner{rpc: client, ec: ethclient.NewClient(client), w: w, price: big.NewInt(1), log: log, rate: 10}
	ctx := context.Background()
	if err := r.loadAccountBatch(ctx, w.accounts); err != nil {
		t.Fatal(err)
	}
	for _, a := range w.accounts {
		if a.nonce != 7 || a.balance.Int64() != 42 {
			t.Fatal("incomplete snapshot")
		}
	}
	if err := r.initializeCursor(ctx); err != nil {
		t.Fatal(err)
	}
	if r.cursor != 2 || r.cursorHash != (common.Hash{2}) {
		t.Fatal("wrong head")
	}
	if err := r.simulateLegs(ctx); err != nil {
		t.Fatal(err)
	}
	w.pq[0].gas--
	if err := r.simulateLegs(ctx); err == nil {
		t.Fatal("accepted undersized gas limit")
	}
	r.cursor, r.cursorHash = 1, common.Hash{1}
	if err := r.collect(ctx); err != nil {
		t.Fatal(err)
	}
	if r.cursor != 2 || r.refreshAccount != 10 {
		t.Fatal("receipt cursor or refresh window failed to advance")
	}
	r.cursorHash = common.Hash{3}
	if err := r.collect(ctx); !errors.Is(err, errStabilityInvariant) {
		t.Fatalf("reorg was not detected: %v", err)
	}
}

func TestMixedSnapshotGuards(t *testing.T) {
	cfg := &mixedConfig{}
	cfg.weights[stabilityAMM], cfg.weights[stabilityERC20] = 1, 1
	r := stabilityRunner{w: &stabilityWorkload{cfg: StabilityConfig{Testnet: cfg}}}
	r.w.free[1].data = make([]byte, 36)
	amount := common.LeftPadBytes(big.NewInt(uniSwapAmount).Bytes(), 32)
	valid := accountSnapshot{nonce: 5, pending: 5, tokens: amount, ammToken: amount, ammApproval: amount, allowance: make([]byte, 32)}
	a := &stabilityAccount{tokenBalance: new(big.Int)}
	cases := map[string]func(*accountSnapshot){
		"missing transfer result": func(s *accountSnapshot) { s.tokens = nil },
		"empty token balance":     func(s *accountSnapshot) { s.tokens = make([]byte, 32) },
		"empty AMM balance":       func(s *accountSnapshot) { s.ammToken = make([]byte, 32) },
		"short AMM approval":      func(s *accountSnapshot) { s.ammApproval = []byte{1} },
		"pending nonce":           func(s *accountSnapshot) { s.pending++ },
		"unknown allowance":       func(s *accountSnapshot) { s.allowance = nil },
		"existing allowance":      func(s *accountSnapshot) { s.allowance = amount },
	}
	for name, mutate := range cases {
		s := valid
		mutate(&s)
		if err := r.applyAccount(a, &s); err == nil || a.nonce != 0 {
			t.Errorf("%s should fail before mutating the account", name)
		}
	}
	if err := r.applyAccount(a, &valid); err != nil {
		t.Fatal(err)
	}
	if a.nonce != 5 || a.tokenBalance.Int64() != uniSwapAmount {
		t.Fatal("snapshot not applied")
	}
}

func TestStopAndPauseGuards(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := stabilityRunner{w: &stabilityWorkload{}, tokens: 8}
	if err := r.runLoop(ctx); err != nil {
		t.Fatal(err)
	}
	watch := &blockWatch{}
	if done, err := r.tick(ctx, watch); done || err != nil || r.tokens != 0 {
		t.Fatal("stale observations must suspend local sends")
	}
	r.w.cfg.Testnet = &mixedConfig{}
	if _, err := r.tick(ctx, watch); err == nil {
		t.Fatal("stalled chain accepted")
	}
	r.cursor++
	if done, err := r.tick(ctx, watch); !done || err != nil {
		t.Fatal("expected transaction limit to stop sending")
	}
	if watch.lastBlock != r.cursor || time.Since(watch.lastProgress) > time.Minute {
		t.Fatal("progress not recorded")
	}
}

func TestDeploymentJournalGuards(t *testing.T) {
	ctx := context.Background()
	d := mixedInit{m: mixedManifest{Ready: true, MLOnly: true, Funding: "1ETH", Keys: 1, Steps: map[string]mixedStep{"fund": {}}}}
	c := &mixedConfig{Funding: "1ETH"}
	w := &stabilityWorkload{cfg: StabilityConfig{Testnet: c}}
	if err := d.ensureDeployment(ctx, w, 1); err == nil {
		t.Fatal("accepted incompatible mixed profile")
	}
	c.weights[stabilityPQ] = 1
	if err := d.ensureDeployment(ctx, w, 2); err == nil {
		t.Fatal("accepted changed key count")
	}
	if err := d.ensureDeployment(ctx, w, 1); err != nil {
		t.Fatal(err)
	}
	a := common.Address{1}
	d.limit = big.NewInt(1)
	for _, g := range []fundingBatch{
		{}, {Amount: big.NewInt(1), Addresses: []common.Address{a, a}},
		{Amount: big.NewInt(1), Addresses: []common.Address{{2}}},
		{Amount: big.NewInt(2), Addresses: []common.Address{a}},
	} {
		d.m.TopUps = []fundingBatch{g}
		if err := d.validateFunding(ctx, []common.Address{a}, big.NewInt(2)); err == nil {
			t.Fatal("invalid funding plan accepted")
		}
	}
}
