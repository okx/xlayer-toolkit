package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
)

type dispatchStub struct {
	active, peak, total atomic.Int32
	delay               time.Duration
	reject              bool
	gate                chan struct{}
}

func (s *dispatchStub) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	n := s.active.Add(1)
	defer s.active.Add(-1)
	for old := s.peak.Load(); old < n; old = s.peak.Load() {
		if s.peak.CompareAndSwap(old, n) {
			break
		}
	}
	var calls []struct {
		ID     int
		Method string
		Params []hexutil.Bytes
	}
	if json.NewDecoder(req.Body).Decode(&calls) != nil || len(calls) == 0 || len(calls) > 10 {
		http.Error(w, "invalid batch", 400)
		return
	}
	if s.gate != nil {
		select {
		case <-s.gate:
		case <-req.Context().Done():
			return
		}
	}
	time.Sleep(s.delay)
	replies := make([]map[string]any, len(calls))
	for i, call := range calls {
		if call.Method != "eth_sendRawTransaction" || len(call.Params) != 1 {
			http.Error(w, "unexpected RPC", 400)
			return
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": call.ID}
		if s.total.Add(1) == 1 && s.reject {
			reply["error"] = map[string]any{"code": -32000, "message": "rejected"}
		} else {
			reply["result"] = crypto.Keccak256Hash(call.Params[0])
		}
		replies[len(calls)-1-i] = reply
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(replies)
}

func dispatchRunner(t testing.TB, rate, n int, stub *dispatchStub) *stabilityRunner {
	t.Helper()
	server := httptest.NewServer(stub)
	t.Cleanup(server.Close)
	t.Setenv("XLAYER_TESTNET_RPC", server.URL)
	base, s, err := readStabilityConfig(fmt.Sprintf("../testdata/config-ml-dsa-65-%dtps.json", rate))
	if err != nil {
		t.Fatal(err)
	}
	if s.InitialTPS != float64(rate) || base.Concurrency != rate/50 || s.Testnet.MaxTx != rate*300 {
		t.Fatal("unexpected load profile")
	}
	client, err := rpc.Dial(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	raw, err := openSSLRandom(context.Background(), scalarSize*n)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(raw)
	accounts, err := decodeAccounts(raw, common.Address{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts {
		a.balance.SetInt64(2_000_000_000_000_000)
	}
	w := &stabilityWorkload{cfg: s, accounts: accounts, rng: rand.New(rand.NewSource(1)), pq: []stabilityTemplate{{kind: stabilityPQ, to: common.Address{19: 1}, value: new(big.Int), gas: 283389, data: make([]byte, 5476)}}}
	limit, _ := parseAmountWithETH(s.Testnet.RunLimit)
	r := &stabilityRunner{w: w, rate: s.InitialTPS, rpc: client, results: make(chan batchResult, base.Concurrency), remaining: s.Testnet.MaxTx, runBudget: limit, price: big.NewInt(23000000), signer: types.NewLondonSigner(big.NewInt(1952)), pending: make(map[common.Hash]*stabilityPending), pendingFile: filepath.Join(t.TempDir(), "pending")}
	r.lastHealthy = time.Now()
	r.lastCredit = r.lastHealthy
	return r
}
func TestConcurrentDispatch(t *testing.T) {
	for _, rate := range []int{100, 1000} {
		t.Run(fmt.Sprint(rate), func(t *testing.T) {
			stub := &dispatchStub{gate: make(chan struct{})}
			r := dispatchRunner(t, rate, rate/5, stub)
			defer func() {
				if stub.gate != nil {
					select {
					case <-stub.gate:
					default:
						close(stub.gate)
					}
				}
			}()
			ctx := context.Background()
			start := r.lastCredit
			for i := 1; i <= 3; i++ {
				r.credit(start.Add(time.Duration(i) * 100 * time.Millisecond))
				if e := r.send(ctx); e != nil {
					t.Fatal(e)
				}
				if got, want := len(r.pending), min(i, 2)*rate/10; got != want {
					t.Fatalf("pending %d want %d", got, want)
				}
			}
			deadline := time.Now().Add(5 * time.Second)
			for int(stub.peak.Load()) < cap(r.results) && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if int(stub.peak.Load()) != cap(r.results) {
				t.Fatalf("peak batch concurrency %d", stub.peak.Load())
			}
			var journal []mixedPending
			data, err := os.ReadFile(r.pendingFile)
			if err != nil || json.Unmarshal(data, &journal) != nil || len(journal) != len(r.pending) {
				t.Fatal("incomplete journal before RPC response")
			}
			seen := map[common.Address]bool{}
			for _, p := range journal {
				if seen[p.Sender] || p.Nonce != 0 || r.pending[p.Hash] == nil {
					t.Fatal("duplicate account or bad journal")
				}
				seen[p.Sender] = true
			}
			close(stub.gate)
			if err = r.receiveBatches(true); err != nil {
				t.Fatal(err)
			}
			if int(stub.total.Load()) != rate/5 || r.outstanding != 0 || r.remaining != rate*300-rate/5 {
				t.Fatal("incorrect totals")
			}
			if err = r.send(ctx); err != nil || r.outstanding != 0 {
				t.Fatal("reused busy sender", err)
			}
		})
	}
}
func TestDispatchLimitsAndErrors(t *testing.T) {
	stub := &dispatchStub{reject: true}
	r := dispatchRunner(t, 1000, 30, stub)
	r.tokens = 100
	r.w.cfg.MaxPending = 19
	r.remaining = 13
	if e := r.send(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := r.receiveBatches(true); e == nil || r.rejected != 1 || len(r.pending) != 13 || r.remaining != 0 || stub.total.Load() != 13 {
		t.Fatal("lost partial rejection or count cap", e)
	}
	if r.counts[stabilityPQ].Submitted != 13 {
		t.Fatal("wrong submission count")
	}
	for _, p := range r.pending {
		if !p.account.busy || p.account.nonce != 0 {
			t.Fatal("uncertain nonce released")
		}
	}
}
func TestDispatchPreparationFailure(t *testing.T) {
	stub := &dispatchStub{}
	r := dispatchRunner(t, 100, 20, stub)
	r.tokens = 20
	r.pendingFile = filepath.Join(t.TempDir(), "absent", "pending")
	budget := new(big.Int).Set(r.runBudget)
	if e := r.send(context.Background()); e == nil {
		t.Fatal("journal error ignored")
	}
	if r.runBudget.Cmp(budget) != 0 || len(r.pending) != 0 || r.outstanding != 0 || r.counts[stabilityPQ].Submitted != 0 || stub.total.Load() != 0 {
		t.Fatal("charged an unsent batch")
	}
	for _, a := range r.w.accounts {
		if a.busy {
			t.Fatal("stranded account")
		}
	}
	r.lastHealthy = time.Time{}
	r.credit(time.Now())
	if r.tokens != 0 {
		t.Fatal("accrued tokens while paused")
	}
}

// One benchmark iteration offers two seconds of transactions to a local HTTP
// endpoint. This measures signing, journaling, throttling and RPC, not mining.
func BenchmarkMixedDispatch(b *testing.B) {
	for _, rate := range []int{100, 1000} {
		b.Run(fmt.Sprint(rate), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				stub := &dispatchStub{delay: 25 * time.Millisecond}
				r := dispatchRunner(b, rate, rate*2, stub)
				start := time.Now()
				r.lastCredit, r.lastHealthy = start, start
				ticker := time.NewTicker(100 * time.Millisecond)
				b.StartTimer()
				for n := 0; n < 20; n++ {
					<-ticker.C
					r.credit(time.Now())
					if err := r.send(context.Background()); err != nil {
						b.Fatal(err)
					}
				}
				ticker.Stop()
				if err := r.receiveBatches(true); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				if stub.total.Load() != int32(len(r.pending)) || len(r.pending) > 2*rate {
					b.Fatal("incorrect dispatch count")
				}
				b.ReportMetric(float64(stub.total.Load())/time.Since(start).Seconds(), "accepted/s")
				b.ReportMetric(float64(stub.total.Load()), "accepted")
			}
		})
	}
}
