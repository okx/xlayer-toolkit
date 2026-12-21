package bench

import (
	"bytes"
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
	"github.com/okx/adventure/utils"
)

// Model a read replica that has already mined every journaled transaction.
// No send method is registered. A resume that broadcasts will fail.
type deploymentReplica struct {
	owner  common.Address
	next   uint64
	inputs map[common.Address][]byte
}

// Match independently prepared fixtures. Reject calls to unknown contracts.
func (n *deploymentReplica) Call(msg map[string]any, _ string) (hexutil.Bytes, error) {
	to, _ := msg["to"].(string)
	expected, ok := n.inputs[common.HexToAddress(to)]
	if !ok {
		return nil, errors.New("unexpected precompile address")
	}
	input, _ := msg["input"].(string)
	if input == "" {
		input, _ = msg["data"].(string)
	}
	result := make(hexutil.Bytes, 32)
	if bytes.Equal(common.FromHex(input), expected) {
		result[31] = 1
	}
	return result, nil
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
	node := &deploymentReplica{owner: actors[0].address, inputs: make(map[common.Address][]byte)}
	for _, scheme := range []string{SchemeMLDSA, SchemeSLHDSA} {
		if mlOnly && scheme == SchemeSLHDSA {
			continue
		}
		vectors, e := SignPQVectors(scheme, 1)
		if e != nil {
			t.Fatal(e)
		}
		node.inputs[precompileAddress(scheme)] = precompileInput(scheme, vectors[0])
	}
	if err = server.RegisterName("eth", node); err != nil {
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
	t.Setenv("XLAYER_DEPLOYER_KEY", hexutil.Encode(raw[:scalarSize]))
	t.Setenv("XLAYER_BENCH_ACCOUNTS", hexutil.Encode(raw[scalarSize:2*scalarSize])+" "+hexutil.Encode(raw[2*scalarSize:]))
	c.AccountSource = "environment"
	return d, w
}

func TestDeploymentResume(t *testing.T) {
	for _, profile := range []string{"mixed", "ml-only"} {
		t.Run(profile, func(t *testing.T) {
			temporaryDeployment(t)
			d, w := newReplicaInit(t, profile == "ml-only")
			ctx := context.Background()
			if err := d.ensureDeployment(ctx, w, 1); err != nil {
				t.Fatal(err)
			}
			if len(d.m.TopUps) != 1 || len(d.m.TopUps[0].Addresses) != 2 {
				t.Fatal("equal deficits not grouped")
			}
			verifyDeployedWorkload(t, w, d.m)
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
			if err := d.ensureDeployment(ctx, w, 1); err != nil {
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

// Use a separate read endpoint to verify that reloading depends only on
// persisted addresses, pool identity and the registered public key hashes.
type contractReplica struct {
	preflightNode
	responses map[common.Address]common.Hash
}

func (n contractReplica) GetCode(a common.Address, _ string) hexutil.Bytes {
	if _, ok := n.responses[a]; ok {
		return hexutil.Bytes{1}
	}
	return nil
}

func (n contractReplica) Call(msg map[string]any, _ string) (hexutil.Bytes, error) {
	to, _ := msg["to"].(string)
	word, ok := n.responses[common.HexToAddress(to)]
	if !ok {
		return nil, errors.New("unknown contract")
	}
	return word.Bytes(), nil
}

func verifyDeployedWorkload(t *testing.T, w *stabilityWorkload, m mixedManifest) {
	t.Helper()
	ctx := context.Background()
	node := contractReplica{responses: map[common.Address]common.Hash{}}
	for _, art := range []pqArtifact{m.ML, m.SLH} {
		if art.Keys == 0 {
			continue
		}
		v, err := SignPQVectors(art.Scheme, art.Keys)
		if err != nil {
			t.Fatal(err)
		}
		node.responses[common.HexToAddress(art.PQAccount)] = crypto.Keccak256Hash(v[0].pk)
	}
	if !m.MLOnly {
		node.responses[m.Router] = common.BytesToHash(m.Manager.Bytes())
		node.responses[m.Manager] = common.Hash{}
		node.responses[m.Token] = common.BigToHash(big.NewInt(uniSwapAmount))
		node.responses[m.ERC20] = common.BigToHash(big.NewInt(1))
		w.cfg.Testnet.weights[stabilityERC20] = 1
		w.cfg.Testnet.weights[stabilitySLH] = 1
	}
	server := rpc.NewServer()
	defer server.Stop()
	if err := server.RegisterName("eth", node); err != nil {
		t.Fatal(err)
	}
	raw := rpc.DialInProc(server)
	defer raw.Close()
	ec := ethclient.NewClient(raw)
	base := utils.TransferConfig{Accounts: 2, PrecompileParams: utils.PQParams{Keys: 1}}
	loaded, err := loadStabilityWorkload(ctx, ec, base, w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.pq) != 1 || (len(loaded.slh) == 0) != m.MLOnly || loaded.poolID != m.PoolID {
		t.Fatal("reloaded wrong legs")
	}
	r := stabilityRunner{w: loaded, ec: ec, rpc: raw, price: big.NewInt(1)}
	if err := r.initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if r.cursor != 2 || loaded.accounts[0].nonce != 7 {
		t.Fatal("preflight did not load initial state")
	}
	if !m.MLOnly {
		wrong := loaded.cfg
		wrong.Manager = m.Token.Hex()
		if err := verifyPoolContracts(ctx, ec, wrong); err == nil {
			t.Fatal("accepted a mismatched router manager")
		}
		m.PoolID = common.Hash{}
		if _, err := loaded.loadContracts(ctx, ec, m); err == nil {
			t.Fatal("accepted an incorrect pool ID")
		}
	}
}
