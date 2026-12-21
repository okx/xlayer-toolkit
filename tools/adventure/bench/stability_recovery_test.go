package bench

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

type recoveryReplica struct {
	preflightNode
	receipts []*types.Receipt
	pool     map[string]hexutil.Uint64
}

func (n recoveryReplica) GetBlockReceipts(string) []*types.Receipt { return n.receipts }
func (n recoveryReplica) Status() map[string]hexutil.Uint64        { return n.pool }

func recoveryClient(t *testing.T, node recoveryReplica) *rpc.Client {
	t.Helper()
	server := rpc.NewServer()
	t.Cleanup(server.Stop)
	for _, name := range []string{"eth", "txpool"} {
		if err := server.RegisterName(name, node); err != nil {
			t.Fatal(err)
		}
	}
	client := rpc.DialInProc(server)
	t.Cleanup(client.Close)
	return client
}

func TestPoolStartupAndCancellation(t *testing.T) {
	r := lifecycleRunner(t)
	ctx := context.Background()
	client := recoveryClient(t, recoveryReplica{pool: map[string]hexutil.Uint64{"pending": 2, "queued": 3}})
	if n, err := stabilityPool(ctx, client); err != nil || n != 5 {
		t.Fatalf("pool size %d: %v", n, err)
	}
	incomplete := recoveryClient(t, recoveryReplica{pool: map[string]hexutil.Uint64{"pending": 0}})
	if _, err := stabilityPool(ctx, incomplete); err == nil {
		t.Fatal("missing queued counter treated as zero")
	}
	empty := recoveryClient(t, recoveryReplica{pool: map[string]hexutil.Uint64{"pending": 0, "queued": 0}})
	if err := waitForPool(ctx, empty, r.log); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := waitForPool(canceled, client, r.log); !errors.Is(err, context.Canceled) {
		t.Fatalf("startup failed to stop: %v", err)
	}
}

func TestPollRecoveryClearsAccumulatedCredit(t *testing.T) {
	r := lifecycleRunner(t)
	r.rpc = recoveryClient(t, recoveryReplica{})
	r.w.cfg.Testnet = &mixedConfig{}
	r.w.accounts[0].balance = new(big.Int)
	r.lastHealthy = time.Now()
	r.cursor, r.cursorHash = 2, common.Hash{2}
	r.tokens = 500
	r.rpc.Close()
	if err := r.pollHead(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.summary.RPCPauses != 1 || !r.lastHealthy.IsZero() {
		t.Fatal("failed observation did not pause sending")
	}
	r.rpc = recoveryClient(t, recoveryReplica{})
	if err := r.pollHead(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.lastHealthy.IsZero() || r.lastCredit.IsZero() || r.tokens != 0 {
		t.Fatal("stale send credit survived recovery")
	}
	r.cursorHash = common.Hash{3}
	if err := r.pollHead(context.Background()); !errors.Is(err, errStabilityInvariant) {
		t.Fatal("canonical reorg was treated as a temporary pause")
	}
}

func TestCanceledSenderDrainsConfirmedRefill(t *testing.T) {
	r := lifecycleRunner(t)
	r.cursor, r.cursorHash = 1, common.Hash{1}
	a := r.w.accounts[0]
	a.balance = big.NewInt(100)
	a.busy = true
	receiver := &stabilityAccount{busy: true, balance: new(big.Int)}
	tx := types.NewTransaction(4, receiver.address, big.NewInt(12), 21000, big.NewInt(1), nil)
	r.pending[tx.Hash()] = &stabilityPending{tx: tx, account: a, first: time.Now(), last: time.Now(),
		template: stabilityTemplate{kind: stabilityRefill, receiver: receiver}}
	receipt := &types.Receipt{TxHash: tx.Hash(), BlockHash: common.Hash{2}, Status: 1, Logs: []*types.Log{}, BlockNumber: big.NewInt(2)}
	r.rpc = recoveryClient(t, recoveryReplica{receipts: []*types.Receipt{receipt}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.w.cfg.DrainTimeoutSeconds = 5
	if err := r.drain(ctx, r.w.cfg, nil); err != nil {
		t.Fatal(err)
	}
	if len(r.pending) != 0 || r.cursor != 2 || a.nonce != 5 || receiver.balance.Int64() != 12 || receiver.busy {
		t.Fatal("canceled sender lost a confirmed refill")
	}
}

func TestUncertainSubmissionAndHashMismatch(t *testing.T) {
	r := lifecycleRunner(t)
	r.lastHealthy = time.Now()
	tx := types.NewTransaction(0, common.Address{1}, big.NewInt(1), 21000, big.NewInt(1), nil)
	send := []*stabilityPending{{tx: tx}}
	batch := make([]rpc.BatchElem, 1)
	hashes := make([]common.Hash, 1)
	if err := r.checkSubmission(send, batch, hashes, nil); !errors.Is(err, errStabilityInvariant) {
		t.Fatal("hash mismatch ignored")
	}
	batch[0].Error = errors.New("simulated rejection")
	if err := r.checkSubmission(send, batch, hashes, nil); err != nil {
		t.Fatal(err)
	}
	if r.rejected != 1 || r.lastHealthy.IsZero() {
		t.Fatal("individual rejection incorrectly paused the transport")
	}
	batch[0].Error = nil
	if err := r.checkSubmission(send, batch, hashes, context.DeadlineExceeded); err != nil {
		t.Fatal(err)
	}
	if r.rejected != 2 || !r.lastHealthy.IsZero() {
		t.Fatal("transport failure did not pause sends")
	}
}

func TestBalanceRefreshFailureAndBusyTreasury(t *testing.T) {
	r := lifecycleRunner(t)
	r.rpc = recoveryClient(t, recoveryReplica{})
	r.ec = ethclient.NewClient(r.rpc)
	r.low, r.refill = big.NewInt(100), big.NewInt(200)
	r.w.treasury = &stabilityAccount{busy: true, balance: big.NewInt(50000)}
	a := r.w.accounts[0]
	a.balance = new(big.Int)
	p, pause, err := r.prepareAccount(context.Background(), a, 0, new(big.Int))
	if err != nil || p != nil || pause || a.busy || a.balance.Int64() != 42 {
		t.Fatal("busy treasury reserved a second refill")
	}
	r.lastHealthy = time.Now()
	r.rpc.Close()
	p, pause, err = r.prepareAccount(context.Background(), a, 0, new(big.Int))
	if err != nil || p != nil || !pause || !r.lastHealthy.IsZero() {
		t.Fatal("balance lookup failure did not pause preparation")
	}
}

// A missing distributor may be retired only when both nonce views agree
// that no other transaction has consumed or reserved its nonce.
type distributorReplica struct{ latest, pending hexutil.Uint64 }

func (distributorReplica) GetTransactionByHash(common.Hash) *types.Transaction { return nil }
func (n distributorReplica) GetTransactionCount(_ common.Address, tag string) hexutil.Uint64 {
	if tag == "pending" {
		return n.pending
	}
	return n.latest
}

func TestInterruptedDistributor(t *testing.T) {
	for _, tc := range []struct {
		name string
		node distributorReplica
		ok   bool
	}{
		{"available", distributorReplica{7, 7}, true},
		{"pending", distributorReplica{7, 8}, false},
		{"consumed", distributorReplica{8, 8}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := rpc.NewServer()
			defer server.Stop()
			if err := server.RegisterName("eth", tc.node); err != nil {
				t.Fatal(err)
			}
			raw := rpc.DialInProc(server)
			defer raw.Close()
			step := mixedStep{Hash: common.Hash{9}, Nonce: 7}
			d := mixedInit{ec: ethclient.NewClient(raw), owner: &stabilityAccount{}, m: mixedManifest{Steps: map[string]mixedStep{"distributor": step}}}
			err := d.skipDistributor(context.Background())
			_, retained := d.m.Steps["distributor"]
			if (err == nil) != tc.ok || retained == tc.ok {
				t.Fatalf("wrong resume decision: %v", err)
			}
			if tc.ok && (d.m.SkippedDistributor == nil || d.m.SkippedDistributor.Hash != step.Hash) {
				t.Fatal("original hash lost")
			}
		})
	}
}
