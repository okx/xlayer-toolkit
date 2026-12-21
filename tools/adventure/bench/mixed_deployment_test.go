package bench

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

// Model a read replica that has already mined every journaled transaction.
// No send method is registered. A resume that broadcasts will fail.
type deploymentReplica struct {
	owner common.Address
	next  uint64
}

func (n *deploymentReplica) GetBalance(a common.Address, _ string) hexutil.Big {
	if a == n.owner {
		return hexutil.Big(*new(big.Int).Lsh(big.NewInt(1), 128))
	}
	return hexutil.Big{}
}
func (n *deploymentReplica) GetTransactionCount(common.Address, string) hexutil.Uint64 {
	return hexutil.Uint64(n.next)
}
func (*deploymentReplica) EstimateGas(map[string]any) hexutil.Uint64    { return 100000 }
func (*deploymentReplica) GetCode(common.Address, string) hexutil.Bytes { return hexutil.Bytes{1} }
func (n *deploymentReplica) GetTransactionReceipt(hash common.Hash) (*types.Receipt, error) {
	data, err := os.ReadFile(mixedPath)
	if err != nil {
		return nil, err
	}
	var journal mixedManifest
	if err := json.Unmarshal(data, &journal); err != nil {
		return nil, err
	}
	for _, step := range journal.Steps {
		if step.Hash != hash {
			continue
		}
		if step.Nonce > n.next {
			return nil, errors.New("nonce gap")
		}
		n.next = max(n.next, step.Nonce+1)
		return &types.Receipt{Status: 1, TxHash: hash, BlockNumber: big.NewInt(1), Logs: []*types.Log{},
			ContractAddress: crypto.CreateAddress(n.owner, step.Nonce)}, nil
	}
	return nil, errors.New("receipt requested before journal write")
}

func temporaryDeployment(t *testing.T) {
	t.Helper()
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
	lock, err := mixedLock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if other, err := mixedLock(); err == nil {
		other.Close()
		t.Fatal("second deployment lock accepted")
	}
}

func newReplicaInit(t *testing.T, mlOnly bool) (*mixedInit, *stabilityWorkload) {
	t.Helper()
	raw, err := openSSLRandom(context.Background(), 3*scalarSize)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(raw)
	actors, err := decodeAccounts(raw, common.Address{})
	if err != nil {
		t.Fatal(err)
	}
	server := rpc.NewServer()
	t.Cleanup(server.Stop)
	if err = server.RegisterName("eth", &deploymentReplica{owner: actors[0].address}); err != nil {
		t.Fatal(err)
	}
	client := rpc.DialInProc(server)
	t.Cleanup(client.Close)
	d := &mixedInit{ec: ethclient.NewClient(client), owner: actors[0], price: big.NewInt(1)}
	c := &mixedConfig{Funding: "1ETH", InitLimit: "1000000ETH", reserve: big.NewInt(1)}
	c.weights[stabilityPQ] = 1
	if !mlOnly {
		c.weights[stabilityAMM] = 1
	}
	w := &stabilityWorkload{cfg: StabilityConfig{Testnet: c}, accounts: actors[1:]}
	if err := d.m.load(w); err != nil {
		t.Fatal(err)
	}
	d.m.Owner, d.m.MLOnly, d.m.Funding, d.m.Keys = d.owner.address, mlOnly, c.Funding, 1
	return d, w
}

func TestDeploymentResume(t *testing.T) {
	for _, profile := range []string{"mixed", "ml-only"} {
		t.Run(profile, func(t *testing.T) {
			temporaryDeployment(t)
			d, w := newReplicaInit(t, profile == "ml-only")
			ctx := context.Background()
			accounts := []common.Address{w.accounts[0].address, w.accounts[1].address}
			if err := d.checkFunding(ctx, w.cfg.Testnet, accounts); err != nil {
				t.Fatal(err)
			}
			if len(d.m.TopUps) != 1 || len(d.m.TopUps[0].Addresses) != 2 {
				t.Fatal("equal deficits not grouped")
			}
			// Only ABI serialization is under test here. The replica does not execute bytecode.
			vectors := map[string][]pqVector{SchemeMLDSA: {{}}, SchemeSLHDSA: {{}}}
			if err := d.deploy(ctx, accounts, vectors); err != nil {
				t.Fatal(err)
			}
			var saved mixedManifest
			if err := saved.loadForRun(w, 1); err != nil {
				t.Fatal(err)
			}
			if saved.ML.GasLimit != 120000 || saved.MLOnly != (saved.PoolID == common.Hash{}) {
				t.Fatal("wrong deployed profile")
			}
			before := new(big.Int).Set(saved.Reserved)
			steps := len(saved.Steps)
			d.m = saved
			d.m.Ready = false
			if err := d.deploy(ctx, accounts, vectors); err != nil {
				t.Fatal(err)
			}
			if d.m.Reserved.Cmp(before) != 0 || len(d.m.Steps) != steps {
				t.Fatal("resume charged an existing deployment twice")
			}
			w.accounts[0], w.accounts[1] = w.accounts[1], w.accounts[0]
			if err := saved.load(w); err == nil {
				t.Fatal("changed account ordering accepted")
			}
		})
	}
}
