package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

func TestStabilityControllerConvergesAndBacksOff(t *testing.T) {
	current := 100.0
	for i := 0; i < 20; i++ {
		current = adjustStabilityTPS(current, current*124000/210000000, .5, 3000, 0)
	}
	if utilization := current * 124000 / 210000000; math.Abs(utilization-.5) > .025 {
		t.Fatalf("controller failed to converge: %.3f", utilization)
	}
	if got := adjustStabilityTPS(current, .3, .5, 3000, 50); got >= current {
		t.Fatal("backlog must lower the offered rate even below target")
	}
	if got := adjustStabilityTPS(100, .001, .5, 110, 0); got > 110 {
		t.Fatal("maximum TPS exceeded")
	}
	if got := adjustStabilityTPS(100, .51, .5, 3000, 0); got != 100 {
		t.Fatal("deadband should suppress oscillation")
	}
}
func TestStabilityRandomMixAndNativeSwapValue(t *testing.T) {
	w := &stabilityWorkload{cfg: StabilityConfig{Weights: [3]int{1, 2, 1}}, rng: rand.New(rand.NewSource(42))}
	other := &stabilityWorkload{cfg: w.cfg, rng: rand.New(rand.NewSource(42))}
	counts := [3]int{}
	for i := 0; i < 20000; i++ {
		k := w.chooseKind()
		if k != other.chooseKind() {
			t.Fatal("seed not reproducible")
		}
		counts[k]++
	}
	if counts[0] < 4700 || counts[0] > 5300 || counts[1] < 9700 || counts[1] > 10300 {
		t.Fatal(counts)
	}
	_, parsed, err := loadUniArtifact("PoolSwapTest")
	if err != nil {
		t.Fatal(err)
	}
	w.routerABI = parsed
	for _, offset := range []int64{-1, 1} {
		w.sqrtPrice = new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(offset))
		p, err := w.template(nil, 0, stabilityAMM)
		if err != nil {
			t.Fatal(err)
		}
		if (p.value.Sign() > 0) != (offset > 0) {
			t.Fatal("native direction must carry native settlement value")
		}
		args, err := parsed.Methods["swap"].Inputs.Unpack(p.data[4:])
		if err != nil || len(args) != 4 {
			t.Fatal("malformed swap", err)
		}
	}
}
func TestStabilityConfigRejectsUnsafeInputs(t *testing.T) {
	good := map[string]interface{}{"rpc": []string{"http://localhost:8123"}, "accounts": 10, "gasPriceGwei": 1, "stability": map[string]interface{}{"erc20": "0x1111111111111111111111111111111111111111", "token": "0x2222222222222222222222222222222222222222", "router": "0x3333333333333333333333333333333333333333", "manager": "0x4444444444444444444444444444444444444444"}}
	path := filepath.Join(t.TempDir(), "config.json")
	write := func() {
		b, _ := json.Marshal(good)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	_, s, err := readStabilityConfig(path)
	if err != nil || s.TargetUtilization != .5 || s.Weights != [3]int{1, 1, 1} {
		t.Fatal(s, err)
	}
	for _, key := range []string{"targetUtilization", "windowBlocks", "maxPending", "initialTPS", "drainTimeoutSeconds"} {
		good["stability"].(map[string]interface{})[key] = 0
		write()
		if _, _, err = readStabilityConfig(path); err == nil {
			t.Fatalf("accepted zero %s", key)
		}
		delete(good["stability"].(map[string]interface{}), key)
	}
	for _, bad := range []string{"InfETH", "NaNETH", "-1ETH", "0ETH"} {
		good["stability"].(map[string]interface{})["minBalance"] = bad
		write()
		if _, _, err = readStabilityConfig(path); err == nil {
			t.Fatalf("accepted invalid balance %s", bad)
		}
	}
	delete(good["stability"].(map[string]interface{}), "minBalance")
	good["stability"].(map[string]interface{})["typoField"] = 1
	write()
	if _, _, err = readStabilityConfig(path); err == nil {
		t.Fatal("unknown setting accepted")
	}
}

type stabilityRPCStub struct {
	Calls        []hexutil.Bytes
	BalanceError bool
}

func (s *stabilityRPCStub) SendRawTransaction(_ context.Context, data hexutil.Bytes) (common.Hash, error) {
	s.Calls = append(s.Calls, append(hexutil.Bytes(nil), data...))
	if len(s.Calls) == 1 {
		return common.Hash{}, errors.New("simulated lost response after acceptance")
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(data); err != nil {
		return common.Hash{}, err
	}
	return tx.Hash(), nil
}
func TestStabilityRetriesIdenticalTransactionWithoutAdvancingNonce(t *testing.T) {
	server := rpc.NewServer()
	stub := &stabilityRPCStub{}
	if err := server.RegisterName("eth", stub); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(server)
	defer httpServer.Close()
	client, err := rpc.Dial(httpServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	a, _ := newStabilityAccount(strings.Repeat("1", 64))
	a.nonce = 7
	a.busy = true
	to := common.HexToAddress("0x1234")
	tx, err := types.SignTx(types.NewTransaction(7, to, new(big.Int), 21000, big.NewInt(1), nil), types.NewLondonSigner(big.NewInt(195)), a.key)
	if err != nil {
		t.Fatal(err)
	}
	l, err := newStabilityLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	r := &stabilityRunner{rpc: client, pending: map[common.Hash]*stabilityPending{}, log: l}
	p := &stabilityPending{tx: tx, account: a, template: stabilityTemplate{kind: stabilityPQ}, first: time.Now()}
	if err = r.submit(context.Background(), []*stabilityPending{p}, true); err != nil {
		t.Fatal(err)
	}
	if len(r.pending) != 1 || a.nonce != 7 || !a.busy {
		t.Fatal("uncertain submit released the nonce")
	}
	p.last = time.Now().Add(-11 * time.Second)
	if err = r.retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(stub.Calls) != 2 || string(stub.Calls[0]) != string(stub.Calls[1]) || a.nonce != 7 || r.counts[stabilityPQ].Submitted != 1 {
		t.Fatal("retry must preserve signed bytes, nonce and submitted count")
	}
}
func TestStabilityReceiptRequiresBusinessEvent(t *testing.T) {
	a, _ := newStabilityAccount(strings.Repeat("1", 64))
	a.balance = big.NewInt(1000000000)
	a.busy = true
	to := common.HexToAddress("0x1234")
	data := make([]byte, 36)
	data[35] = 3
	tx := types.NewTransaction(4, to, new(big.Int), 300000, big.NewInt(1), data)
	p := &stabilityPending{tx: tx, account: a, template: stabilityTemplate{kind: stabilityPQ, to: to, data: data}, first: time.Now()}
	r := &stabilityRunner{pending: map[common.Hash]*stabilityPending{tx.Hash(): p}}
	receipt := &types.Receipt{TxHash: tx.Hash(), Status: 1, GasUsed: 50000}
	if err := r.acceptReceipt(p, receipt); !errors.Is(err, errStabilityInvariant) {
		t.Fatal("receipt without Executed was accepted", err)
	}
	if r.counts[stabilityPQ].Successful != 0 || r.counts[stabilityPQ].Failed != 1 {
		t.Fatal("missing event counted as success")
	}
	r.pending[tx.Hash()] = p
	receipt.Logs = []*types.Log{{Address: to, Topics: []common.Hash{crypto.Keccak256Hash([]byte("Executed(uint256)")), common.BigToHash(big.NewInt(3))}}}
	if err := r.acceptReceipt(p, receipt); err != nil {
		t.Fatal(err)
	}
	if r.counts[stabilityPQ].Successful != 1 || a.nonce != 5 || a.busy {
		t.Fatal("confirmed receipt did not release account/advance nonce")
	}
}
func TestStabilityLogRotationPreservesBound(t *testing.T) {
	dir := t.TempDir()
	l, err := newStabilityLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i := 0; i < 20; i++ {
		l.size = 64 << 20
		if err = l.Write(map[string]interface{}{"event": "test"}); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "metrics-*.jsonl"))
	if len(files) != 16 {
		t.Fatal(len(files))
	}
}

func (s *stabilityRPCStub) GetBalance(context.Context, common.Address, string) (hexutil.Big, error) {
	if s.BalanceError {
		return hexutil.Big{}, errors.New("balance RPC unavailable")
	}
	return hexutil.Big{}, nil
}
func TestStabilityPreparationFailureDoesNotStrandAccounts(t *testing.T) {
	for _, rpcFailure := range []bool{true, false} {
		t.Run(fmt.Sprint(rpcFailure), func(t *testing.T) {
			server := rpc.NewServer()
			stub := &stabilityRPCStub{BalanceError: rpcFailure}
			if err := server.RegisterName("eth", stub); err != nil {
				t.Fatal(err)
			}
			httpServer := httptest.NewServer(server)
			defer httpServer.Close()
			client, err := rpc.Dial(httpServer.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			a, _ := newStabilityAccount(strings.Repeat("1", 64))
			b, _ := newStabilityAccount(strings.Repeat("2", 64))
			treasury, _ := newStabilityAccount(strings.Repeat("3", 64))
			a.balance = big.NewInt(100)
			a.tokenBalance = big.NewInt(100)
			parsed, _ := abi.JSON(strings.NewReader(ERC20ABI))
			l, err := newStabilityLog(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			r := &stabilityRunner{rpc: client, ec: ethclient.NewClient(client), w: &stabilityWorkload{cfg: StabilityConfig{MaxPending: 10, Weights: [3]int{1, 0, 0}}, accounts: []*stabilityAccount{a, b}, treasury: treasury, erc20ABI: parsed, rng: rand.New(rand.NewSource(1))}, low: big.NewInt(1), refill: big.NewInt(10), price: big.NewInt(1), signer: types.NewLondonSigner(big.NewInt(195)), pending: map[common.Hash]*stabilityPending{}, tokens: 2, log: l}
			err = r.send(context.Background())
			if rpcFailure {
				if err != nil || len(r.pending) != 1 || !a.busy {
					t.Fatal("prepared transaction must be submitted despite subsequent balance outage", err)
				}
			} else {
				if err == nil || len(r.pending) != 0 || a.busy {
					t.Fatal("fatal preparation must release reservations without submitting", err)
				}
			}
			if b.busy || treasury.busy {
				t.Fatal("unsubmitted refill stranded its sender/recipient")
			}
		})
	}
}
