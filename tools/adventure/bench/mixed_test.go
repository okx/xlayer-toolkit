package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

func exampleMixed(t *testing.T) *stabilityWorkload {
	t.Helper()
	t.Setenv("XLAYER_TESTNET_RPC", "http://localhost")
	b, s, e := readStabilityConfig("../testdata/config-mixed.json")
	if e != nil {
		t.Fatal(e)
	}
	w := &stabilityWorkload{cfg: s, rng: rand.New(rand.NewSource(42)), accounts: []*stabilityAccount{{address: common.HexToAddress("0x01")}}}
	if e = w.loadFree(b); e != nil {
		t.Fatal(e)
	}
	return w
}

func TestMixedWeightsAndPricing(t *testing.T) {
	w := exampleMixed(t)
	r := stabilityRunner{w: w, price: big.NewInt(42)}
	var counts [stabilityKinds]int
	for i := 0; i < 80000; i++ {
		counts[w.chooseKind()]++
	}
	for k, n := range counts {
		want := w.cfg.Testnet.weights[k] * 10000
		if n < want-500 || n > want+500 {
			t.Fatalf("%s: %d", stabilityNames[k], n)
		}
		if (r.priceFor(k).Sign() == 0) != (k == stabilityFreeTransfer || k == stabilityFreeApprove) {
			t.Fatal(k)
		}
	}
	if r.price.Sign() == 0 {
		t.Fatal("mutated paid price")
	}
	w.pq = []stabilityTemplate{{kind: stabilityPQ}}
	w.slh = []stabilityTemplate{{kind: stabilitySLH}}
	for _, k := range []int{stabilityPQ, stabilitySLH, stabilityFreeTransfer, stabilityFreeApprove} {
		tx, e := w.template(nil, 0, k)
		if e != nil || tx.kind != k {
			t.Fatal(k, e)
		}
	}
}

func TestMixedGaslessEvidence(t *testing.T) {
	w := exampleMixed(t)
	r := stabilityRunner{w: w}
	for i, tx := range w.free {
		name := []string{"Transfer", "Approval"}[i]
		p := &stabilityPending{account: w.accounts[0], template: tx}
		log := &types.Log{Address: tx.to, Topics: []common.Hash{crypto.Keccak256Hash([]byte(name + "(address,address,uint256)")), common.BytesToHash(p.account.address.Bytes()), common.BytesToHash(tx.data[4:36])}, Data: make([]byte, 32)}
		receipt := &types.Receipt{Logs: []*types.Log{log}, EffectiveGasPrice: new(big.Int)}
		if e := r.validateEvent(p, receipt); e != nil {
			t.Fatal(e)
		}
		for _, price := range []*big.Int{nil, big.NewInt(1)} {
			receipt.EffectiveGasPrice = price
			if r.validateEvent(p, receipt) == nil {
				t.Fatal("accepted incorrect price")
			}
		}
		receipt.EffectiveGasPrice = new(big.Int)
		log.Topics[2] = common.Hash{}
		if r.validateEvent(p, receipt) == nil {
			t.Fatal("accepted wrong recipient")
		}
	}
}

type mixedStub struct {
	chain hexutil.Uint64
	limit uint64
}

func (s *mixedStub) ChainId() hexutil.Uint64 { return s.chain }
func (s *mixedStub) GetBalance(a common.Address, tag string) hexutil.Big {
	return hexutil.Big(*big.NewInt(int64(a[19])))
}
func (s *mixedStub) GetCode(a common.Address, tag string) hexutil.Bytes { return []byte{1} }
func (s *mixedStub) Call(msg map[string]any, tag string) hexutil.Bytes {
	if common.HexToAddress(msg["to"].(string)) == common.HexToAddress(gaslessWhitelistAddr(1952)) {
		return append(common.LeftPadBytes([]byte{1}, 32), common.LeftPadBytes(new(big.Int).SetUint64(s.limit).Bytes(), 32)...)
	}
	return common.LeftPadBytes([]byte{1}, 32)
}

func TestMixedRPCGuardAndFunding(t *testing.T) {
	ctx := context.Background()
	for _, chain := range []hexutil.Uint64{195, 196, 1952} {
		srv := rpc.NewServer()
		defer srv.Stop()
		stub := &mixedStub{chain: chain, limit: GaslessBenchTxGasLimit}
		if e := srv.RegisterName("eth", stub); e != nil {
			t.Fatal(e)
		}
		http := httptest.NewServer(srv)
		defer http.Close()
		raw, e := mixedDial(ctx, http.URL)
		if chain != 1952 {
			if e == nil {
				t.Fatal("accepted wrong chain")
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		defer raw.Close()
		ec := ethclient.NewClient(raw)
		w := exampleMixed(t)
		if e = checkFree(ctx, ec, w); e != nil {
			t.Fatal(e)
		}
		d := mixedInit{ec: ec}
		if e = d.planFunding(ctx, []common.Address{{19: 1}, {19: 2}, {19: 3}, {19: 4}}, big.NewInt(3)); e != nil {
			t.Fatal(e)
		}
		if len(d.m.TopUps) != 2 || d.m.TopUps[0].Amount.Int64() != 2 || d.m.TopUps[1].Amount.Int64() != 1 {
			t.Fatal(d.m.TopUps)
		}
	}
}
func TestMixedRejectLowGasAllowance(t *testing.T) {
	srv := rpc.NewServer()
	defer srv.Stop()
	if e := srv.RegisterName("eth", &mixedStub{limit: 1}); e != nil {
		t.Fatal(e)
	}
	raw := rpc.DialInProc(srv)
	defer raw.Close()
	if e := checkFree(context.Background(), ethclient.NewClient(raw), exampleMixed(t)); e == nil || !strings.Contains(e.Error(), "whitelist") {
		t.Fatal(e)
	}
}
func TestMixedConfigAndPrivacy(t *testing.T) {
	t.Setenv("XLAYER_TESTNET_RPC", "")
	if _, _, e := readStabilityConfig("../testdata/config-mixed.json"); e == nil {
		t.Fatal("missing RPC")
	}
	endpoint := "http://localhost/private-test-path"
	t.Setenv("XLAYER_TESTNET_RPC", endpoint)
	data, e := os.ReadFile("../testdata/config-mixed.json")
	if e != nil {
		t.Fatal(e)
	}
	for _, change := range [][2]string{{"gasless-approve", "unrecognized"}, {`"maxTransactions": 300`, `"maxTransactions": 0`}, {`"gasPriceGwei": 1`, `"gasPriceGwei": 0`}, {`"accounts": 5000`, `"rpc":["http://localhost"],"accounts":5000`}} {
		path := filepath.Join(t.TempDir(), "test.json")
		if e = os.WriteFile(path, []byte(strings.Replace(string(data), change[0], change[1], 1)), 0600); e != nil {
			t.Fatal(e)
		}
		if _, _, e = readStabilityConfig(path); e == nil {
			t.Fatal("accepted invalid config", change)
		}
	}
	err := &url.Error{URL: endpoint, Err: errors.New("unavailable")}
	if strings.Contains(mixedError(err).Error(), endpoint) {
		t.Fatal("endpoint leaked")
	}
	l, e := newStabilityLog(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	l.private = true
	if e = l.Write(map[string]any{"error": err.Error(), "settings": exampleMixed(t).cfg}); e != nil {
		t.Fatal(e)
	}
	l.Close()
	out, e := os.ReadFile(l.file.Name())
	if e != nil || strings.Contains(string(out), endpoint) || !json.Valid(out) {
		t.Fatal("unsafe metrics")
	}
}

type confirmedStub struct{ receipt *types.Receipt }

func (s *confirmedStub) GetTransactionReceipt(h common.Hash) *types.Receipt { return s.receipt }
func TestMixedAlreadyConfirmed(t *testing.T) {
	to := common.HexToAddress("0x01")
	tx := types.NewTransaction(1, to, big.NewInt(2), 21000, big.NewInt(3), nil)
	step := mixedStep{Hash: tx.Hash(), Nonce: 1, Gas: 21000, Price: big.NewInt(3)}
	receipt := &types.Receipt{Status: 1, TxHash: tx.Hash(), Logs: []*types.Log{}, BlockNumber: big.NewInt(9)}
	server := rpc.NewServer()
	defer server.Stop()
	if e := server.RegisterName("eth", &confirmedStub{receipt}); e != nil {
		t.Fatal(e)
	}
	raw := rpc.DialInProc(server)
	defer raw.Close()
	d := mixedInit{ec: ethclient.NewClient(raw), limit: big.NewInt(1), reserve: big.NewInt(1), m: mixedManifest{Reserved: new(big.Int)}}
	if a, e := d.confirm(context.Background(), "fund", step, tx, true); e != nil || a != to || d.m.Reserved.Sign() != 0 {
		t.Fatal("did not reuse confirmed step", a, e)
	}
	step.Hash = common.Hash{}
	if _, e := d.confirm(context.Background(), "fund", step, tx, true); e == nil {
		t.Fatal("journal mismatch ignored")
	}
	if _, e := d.confirm(context.Background(), "fund", step, tx, false); e == nil || !strings.Contains(e.Error(), "initLimit") {
		t.Fatal("budget ignored", e)
	}
}
func TestMixedJournalRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	m := mixedManifest{Chain: 1952, ML: pqArtifact{Scheme: SchemeMLDSA, PQAccount: "ml"}, SLH: pqArtifact{Scheme: SchemeSLHDSA, PQAccount: "slh"}, Steps: map[string]mixedStep{"fund": {Nonce: 3, Price: big.NewInt(42)}}}
	if e := writeMixed(path, m); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var read mixedManifest
	if json.Unmarshal(data, &read) != nil || read.ML != m.ML || read.SLH != m.SLH || read.Steps["fund"].Price.Int64() != 42 {
		t.Fatal("incomplete deployment journal")
	}
}

func TestMixedReadGatewayLimit(t *testing.T) {
	server := rpc.NewServer()
	defer server.Stop()
	if err := server.RegisterName("eth", &mixedStub{}); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var calls []json.RawMessage
		if err != nil || json.Unmarshal(body, &calls) != nil || len(calls) > 10 {
			http.Error(w, "batch too large", 400)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		server.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	client, err := rpc.Dial(httpServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	batch := make([]rpc.BatchElem, 21)
	values := make([]hexutil.Big, len(batch))
	for i := range batch {
		batch[i] = rpc.BatchElem{Method: "eth_getBalance", Args: []any{common.Address{19: byte(i + 1)}, "latest"}, Result: &values[i]}
	}
	if err = readStabilityBatch(context.Background(), client, batch, true); err != nil {
		t.Fatal(err)
	}
	for i, b := range batch {
		if b.Error != nil || (*big.Int)(&values[i]).Int64() != int64(i+1) {
			t.Fatal(i, b.Error)
		}
	}
	if exampleMixed(t).cfg.Testnet.batch != 10 {
		t.Fatal("send limit not applied")
	}
}

func TestOnlyMLDSASmoke(t *testing.T) {
	t.Setenv("XLAYER_TESTNET_RPC", "http://localhost")
	b, s, err := readStabilityConfig("../testdata/config-ml-dsa-65.json")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Testnet.mlOnly() || b.AccountOffset != "0:20" || s.Testnet.MaxTx != 60 {
		t.Fatal("bad ML smoke settings")
	}
	w := &stabilityWorkload{cfg: s, rng: rand.New(rand.NewSource(1))}
	if err = w.loadFree(b); err != nil {
		t.Fatal(err)
	}
	if err = checkFree(context.Background(), nil, w); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		if w.chooseKind() != stabilityPQ {
			t.Fatal("unexpected non-ML transaction")
		}
	}
	d := mixedInit{m: mixedManifest{MLOnly: true}}
	if err = d.fund(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	for _, k := range []int{stabilityAMM, stabilityERC20, stabilitySLH, stabilityFreeTransfer, stabilityFreeApprove} {
		s.Testnet.weights[k] = 1
		if s.Testnet.mlOnly() {
			t.Fatal("other workload incorrectly skipped")
		}
		s.Testnet.weights[k] = 0
	}
}

type latestBalanceOnly struct{}

func (latestBalanceOnly) GetBalance(a common.Address, tag string) (hexutil.Big, error) {
	if tag != "latest" {
		return hexutil.Big{}, errors.New("unsupported historical balance")
	}
	return hexutil.Big(*big.NewInt(int64(a[19]))), nil
}
func TestTestnetRefreshUsesLatestAndRotates(t *testing.T) {
	srv := rpc.NewServer()
	defer srv.Stop()
	if err := srv.RegisterName("eth", latestBalanceOnly{}); err != nil {
		t.Fatal(err)
	}
	raw := rpc.DialInProc(srv)
	defer raw.Close()
	w := exampleMixed(t)
	w.accounts = []*stabilityAccount{{address: common.Address{19: 1}, balance: new(big.Int)}, {address: common.Address{19: 2}, balance: new(big.Int)}}
	r := stabilityRunner{rpc: raw, w: w, rate: 1, cursor: 123}
	for i := 0; i < 2; i++ {
		if err := r.refreshBalances(context.Background()); err != nil {
			t.Fatal(err)
		}
		if w.accounts[i].balance.Int64() != int64(i+1) || r.refreshAccount != (i+1)%2 || r.cursor != 123 {
			t.Fatal("incorrect balance rotation or cursor")
		}
	}
}
