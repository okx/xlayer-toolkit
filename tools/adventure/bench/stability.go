package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/okx/adventure/utils"
)

type stabilityPending struct {
	tx          *types.Transaction
	account     *stabilityAccount
	template    stabilityTemplate
	first, last time.Time
}
type stabilityCount struct {
	Submitted         uint64  `json:"submitted"`
	Successful        uint64  `json:"successful"`
	Failed            uint64  `json:"failed"`
	GasUsed           uint64  `json:"gasUsed"`
	CalldataBytes     uint64  `json:"calldataBytes,omitempty"`
	LatencySeconds    float64 `json:"latencySecondsSum"`
	MaxLatencySeconds float64 `json:"maxLatencySeconds"`
}
type stabilityRunner struct {
	results                chan batchResult
	outstanding            int
	pendingFile            string
	lastCredit             time.Time
	summary                stabilitySummary
	latencies              latencyHistogram
	remaining              int
	runBudget              *big.Int
	refreshAccount         int
	rpc                    *rpc.Client
	ec                     *ethclient.Client
	w                      *stabilityWorkload
	signer                 types.Signer
	price                  *big.Int
	low, refill            *big.Int
	pending                map[common.Hash]*stabilityPending
	counts                 [stabilityKinds]stabilityCount
	log                    *stabilityLog
	cursor                 uint64
	cursorHash             common.Hash
	rate, tokens           float64
	gasWindow, limitWindow []uint64
	nextAccount            int
	lastControl            uint64
	lastHealthy            time.Time
	rejected               uint64
}

// StabilityBench runs until cancellation or the configured testnet session limit.
func StabilityBench(ctx context.Context, configPath, out string) error {
	return runStability(ctx, configPath, out, false)
}
func StabilityCheck(ctx context.Context, path string) error { return runStability(ctx, path, "", true) }
func runStability(ctx context.Context, configPath, out string, check bool) (result error) {
	base, s, err := readStabilityConfig(configPath)
	if err != nil {
		return err
	}
	if check && s.Testnet == nil {
		return errors.New("--check requires testnet configuration")
	}
	var lock *os.File
	var raw *rpc.Client
	if s.Testnet != nil {
		defer func() { result = mixedError(result) }()
		lock, err = mixedLock()
	} else {
		lock, err = os.OpenFile(fmt.Sprintf("testdata/accounts/accounts-%d.txt", base.Accounts), os.O_RDONLY, 0)
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	if s.Testnet == nil {
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return fmt.Errorf("accounts locked: %w", err)
		}
	}
	var l *stabilityLog
	if !check {
		if err = os.MkdirAll(out, 0700); err != nil {
			return err
		}
		l, err = newStabilityLog(out)
		if err != nil {
			return err
		}
		defer l.Close()
		l.private = s.Testnet != nil
	}
	if s.Testnet != nil {
		raw, err = mixedDial(ctx, base.Rpc[0])
	} else {
		raw, err = rpc.DialContext(ctx, base.Rpc[0])
	}
	if err != nil {
		return err
	}
	defer raw.Close()
	ec := ethclient.NewClient(raw)
	if s.Testnet == nil {
		// Recover from a prior interrupted run by waiting for the existing pool to drain, then reading
		// canonical nonces. Never redeploy, reset the chain, or discard a pending nonce on restart.
		fmt.Println("Waiting for an empty transaction pool before starting/resuming stability-bench")
		for {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			n, e := stabilityPool(c, raw)
			cancel()
			if e == nil && n == 0 {
				break
			}
			if err = l.Write(map[string]interface{}{"event": "startup_wait", "pending": n, "error": errorString(e)}); err != nil {
				return err
			}
			if err = stabilitySleep(ctx, 5*time.Second); err != nil {
				return err
			}
		}
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	chain, err := ec.ChainID(c)
	if err != nil {
		cancel()
		return err
	}
	expected := int64(195)
	if s.Testnet != nil {
		expected = 1952
	}
	if chain.Cmp(big.NewInt(expected)) != 0 {
		cancel()
		return fmt.Errorf("unexpected chain for stability profile")
	}
	w, err := loadStabilityWorkload(c, ec, base, s)
	cancel()
	if err != nil {
		return err
	}
	r := &stabilityRunner{rpc: raw, ec: ec, w: w, signer: types.NewLondonSigner(chain), price: utils.ParseGasPriceToBigInt(base.GasPriceGwei, 9), pending: make(map[common.Hash]*stabilityPending), log: l, rate: s.InitialTPS, lastHealthy: time.Now()}
	r.low, _ = parseAmountWithETH(s.MinBalance)
	r.refill, _ = parseAmountWithETH(s.RefillBalance)
	initCtx, initCancel := context.WithTimeout(ctx, 2*time.Minute)
	err = r.initialize(initCtx)
	initCancel()
	if err != nil {
		return err
	}
	if check {
		fmt.Println("Testnet preflight passed; no transactions sent")
		return nil
	}
	if s.Testnet != nil {
		r.results = make(chan batchResult, base.Concurrency)
		r.remaining = s.Testnet.MaxTx
		r.runBudget, _ = parseAmountWithETH(s.Testnet.RunLimit)
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, time.Duration(s.Testnet.Duration)*time.Second)
		defer stop()
	}
	r.summary = stabilitySummary{Started: time.Now().UTC(), Status: "running"}
	r.latencies = make(latencyHistogram)
	r.lastCredit = r.summary.Started
	progress := stabilityProgress{at: r.summary.Started}
	report := time.NewTicker(10 * time.Second)
	defer report.Stop()
	if err = l.Write(map[string]interface{}{"event": "start", "chainId": chain, "settings": s, "accounts": len(w.accounts), "startBlock": r.cursor, "pqaccount": w.pq[0].to, "kinds": stabilityNames[:r.kindCount()]}); err != nil {
		return err
	}
	fmt.Printf("stability-bench started seed=%d initialTPS=%.2f\n", s.Seed, s.InitialTPS)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	var runErr error
	lastProgress := time.Now()
	lastBlock := r.cursor
	running := true
	for running {
		select {
		case <-ctx.Done():
			running = false
		case result := <-r.results:
			if e := r.finishBatch(result); e != nil {
				runErr = e
				running = false
			}
		case <-report.C:
			progress.report(os.Stdout, time.Now(), r.counts[:r.kindCount()], r.rate)
			if e := r.logSnapshot(map[string]interface{}{"event": "progress"}); e != nil {
				runErr = e
				running = false
			}
		case <-poll.C:
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			e := r.collect(c)
			cancel()
			if e != nil {
				if errors.Is(e, errStabilityInvariant) {
					runErr = e
					running = false
					break
				}
				r.summary.RPCPauses++
				if err = l.Write(map[string]interface{}{"event": "rpc_pause", "error": e.Error()}); err != nil {
					runErr = err
					running = false
				}
				// Stale observations must not be interpreted as an empty pool or a reason to accelerate.
				r.lastHealthy = time.Time{}
			} else {
				if r.lastHealthy.IsZero() {
					r.tokens = 0
					r.lastCredit = time.Now()
				}
				r.lastHealthy = time.Now()
			}
		case <-ticker.C:
			if s.Testnet != nil {
				if r.cursor != lastBlock {
					lastBlock = r.cursor
					lastProgress = time.Now()
				}
				if time.Since(lastProgress) > 30*time.Second {
					runErr = errors.New("no canonical block progress for 30 seconds")
					running = false
					break
				}
			}
			if s.Testnet != nil && r.remaining == 0 {
				running = false
				break
			}
			if s.Testnet != nil {
				r.credit(time.Now())
			} else {
				if time.Since(r.lastHealthy) > 5*time.Second {
					r.tokens = 0
					continue
				}
				r.tokens = math.Min(r.tokens+r.rate*.1, math.Min(500, r.rate*.2+1))
			}
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			e := r.send(c)
			cancel()
			if e != nil {
				runErr = e
				running = false
			}
		}
	}
	r.summary.SendDuration = time.Since(r.summary.Started).Seconds()
	if e := r.receiveBatches(true); e != nil && runErr == nil {
		runErr = e
	}
	// SIGINT/SIGTERM stops new traffic but keeps receipt collection and exact-byte retries active.
	drainCtx, drainCancel := context.WithTimeout(context.Background(), time.Duration(s.DrainTimeoutSeconds)*time.Second)
	defer drainCancel()
	for len(r.pending) > 0 && drainCtx.Err() == nil {
		c, cancel := context.WithTimeout(drainCtx, 10*time.Second)
		e := r.collect(c)
		cancel()
		if errors.Is(e, errStabilityInvariant) && runErr == nil {
			runErr = e
		}
		if e == nil && s.Testnet == nil {
			c, cancel = context.WithTimeout(drainCtx, 10*time.Second)
			e = r.retry(c)
			cancel()
		}
		if e != nil {
			_ = l.Write(map[string]interface{}{"event": "drain_error", "error": e.Error()})
		}
		if len(r.pending) > 0 {
			_ = stabilitySleep(drainCtx, time.Second)
		}
	}
	if s.Testnet != nil {
		if e := r.saveMixedPending(); e != nil && runErr == nil {
			runErr = e
		}
	}
	if s.Testnet != nil && r.remaining == s.Testnet.MaxTx && runErr == nil {
		runErr = errors.New("no testnet transactions submitted")
	}
	if len(r.pending) > 0 && runErr == nil {
		runErr = fmt.Errorf("drain deadline reached with %d unresolved transactions", len(r.pending))
	}
	if e := r.logSnapshot(map[string]interface{}{"event": "stop", "remaining": len(r.pending), "error": errorString(runErr)}); e != nil {
		runErr = errors.Join(runErr, e)
	}
	r.summary.Status = "completed"
	if runErr != nil {
		r.summary.Status = "failed"
	}
	r.summary.calculate(r.counts[:r.kindCount()])
	if e := r.summary.publish(out); e != nil {
		runErr = errors.Join(runErr, e)
	}
	fmt.Printf("stability-bench stopped: remaining=%d\n", len(r.pending))
	return runErr
}

var errStabilityInvariant = errors.New("stability invariant violated")

func invariant(format string, args ...interface{}) error {
	return fmt.Errorf("%w: %s", errStabilityInvariant, fmt.Sprintf(format, args...))
}
func errorString(e error) string {
	if e == nil {
		return ""
	}
	return e.Error()
}
func stabilitySleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
func stabilityPool(ctx context.Context, raw *rpc.Client) (uint64, error) {
	var p map[string]hexutil.Uint64
	if err := raw.CallContext(ctx, &p, "txpool_status"); err != nil {
		return 0, err
	}
	pending, ok := p["pending"]
	queued, ok2 := p["queued"]
	if !ok || !ok2 {
		return 0, fmt.Errorf("txpool_status missing pending/queued")
	}
	return uint64(pending) + uint64(queued), nil
}

func (r *stabilityRunner) initialize(ctx context.Context) error {
	all := r.w.accounts
	if r.w.treasury != nil {
		all = append(append([]*stabilityAccount{}, all...), r.w.treasury)
	}
	if r.w.cfg.Testnet != nil {
		if e := checkFree(ctx, r.ec, r.w); e != nil {
			return e
		}
		if e := r.checkMixedPending(ctx); e != nil {
			return e
		}
	}
	chunk := 100
	if r.w.cfg.Testnet != nil {
		chunk = 14
	}
	for start := 0; start < len(all); start += chunk {
		end := start + chunk
		if end > len(all) {
			end = len(all)
		}
		batch := make([]rpc.BatchElem, 0, (end-start)*3)
		pending := make([]hexutil.Uint64, end-start)
		allowances := make([]hexutil.Bytes, end-start)
		ammToken := make([]hexutil.Bytes, end-start)
		ammApproval := make([]hexutil.Bytes, end-start)
		nonces := make([]hexutil.Uint64, end-start)
		balances := make([]hexutil.Big, end-start)
		tokens := make([]hexutil.Bytes, end-start)
		for i, a := range all[start:end] {
			batch = append(batch, rpc.BatchElem{Method: "eth_getTransactionCount", Args: []interface{}{a.address, "latest"}, Result: &nonces[i]}, rpc.BatchElem{Method: "eth_getBalance", Args: []interface{}{a.address, "latest"}, Result: &balances[i]})
			if r.w.cfg.Testnet != nil {
				batch = append(batch, rpc.BatchElem{Method: "eth_getTransactionCount", Args: []interface{}{a.address, "pending"}, Result: &pending[i]})
				if r.w.cfg.Testnet.weights[stabilityAMM] > 0 {
					balanceData, _ := r.w.erc20ABI.Pack("balanceOf", a.address)
					approvalData := append(crypto.Keccak256([]byte("allowance(address,address)"))[:4], common.LeftPadBytes(a.address.Bytes(), 32)...)
					approvalData = append(approvalData, common.LeftPadBytes(common.HexToAddress(r.w.cfg.Router).Bytes(), 32)...)
					batch = append(batch, rpc.BatchElem{Method: "eth_call", Args: []any{map[string]any{"to": r.w.cfg.Token, "data": hexutil.Bytes(balanceData)}, "latest"}, Result: &ammToken[i]}, rpc.BatchElem{Method: "eth_call", Args: []any{map[string]any{"to": r.w.cfg.Token, "data": hexutil.Bytes(approvalData)}, "latest"}, Result: &ammApproval[i]})
				}
				if t := r.w.free[1]; t.data != nil {
					data := append(crypto.Keccak256([]byte("allowance(address,address)"))[:4], common.LeftPadBytes(a.address.Bytes(), 32)...)
					data = append(data, t.data[4:36]...)
					batch = append(batch, rpc.BatchElem{Method: "eth_call", Args: []any{map[string]any{"to": t.to, "data": hexutil.Bytes(data)}, "latest"}, Result: &allowances[i]})
				}
			}
			if r.w.cfg.Testnet.mlOnly() {
				continue
			}
			data, _ := r.w.erc20ABI.Pack("balanceOf", a.address)
			batch = append(batch, rpc.BatchElem{Method: "eth_call", Args: []interface{}{map[string]interface{}{"to": r.w.cfg.ERC20, "data": hexutil.Bytes(data)}, "latest"}, Result: &tokens[i]})
		}
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := readStabilityBatch(c, r.rpc, batch, r.w.cfg.Testnet != nil)
		cancel()
		if err != nil {
			return err
		}
		for _, b := range batch {
			if b.Error != nil {
				return b.Error
			}
		}
		for i, a := range all[start:end] {
			if !r.w.cfg.Testnet.mlOnly() && len(tokens[i]) != 32 {
				return fmt.Errorf("invalid ERC20 balance response")
			}
			if r.w.cfg.Testnet != nil {
				if r.w.cfg.Testnet.weights[stabilityAMM] > 0 {
					for _, v := range []hexutil.Bytes{ammToken[i], ammApproval[i]} {
						if len(v) != 32 || new(big.Int).SetBytes(v).Cmp(big.NewInt(uniSwapAmount)) < 0 {
							return fmt.Errorf("insufficient AMM balance or allowance for %s", a.address)
						}
					}
				}
				if r.w.cfg.Testnet.weights[stabilityERC20] > 0 && common.BytesToHash(tokens[i]) == (common.Hash{}) {
					return fmt.Errorf("no ERC20 balance for %s", a.address)
				}
				if pending[i] != nonces[i] {
					return fmt.Errorf("unresolved nonce for %s", a.address)
				}
				if r.w.free[1].data != nil && (len(allowances[i]) != 32 || common.BytesToHash(allowances[i]) != (common.Hash{})) {
					return fmt.Errorf("refusing to reset existing or unknown allowance for %s", a.address)
				}
			}
			a.nonce = uint64(nonces[i])
			a.balance = new(big.Int).Set((*big.Int)(&balances[i]))
			a.tokenBalance.SetBytes(tokens[i])
		}
	}
	h, err := r.header(ctx, "latest")
	if err != nil {
		return err
	}
	if r.w.cfg.Testnet != nil {
		var receipts []*types.Receipt
		if err := r.rpc.CallContext(ctx, &receipts, "eth_getBlockReceipts", hexutil.EncodeUint64(uint64(h.Number))); err != nil || receipts == nil {
			return errors.New("testnet requires eth_getBlockReceipts")
		}
	}
	r.cursor = uint64(h.Number)
	r.cursorHash = h.Hash
	// Simulate each leg, including both AMM directions, before starting any stress traffic.
	a := r.w.accounts[0]
	for _, kind := range []int{stabilityERC20, stabilityAMM, stabilityAMM, stabilityPQ, stabilitySLH, stabilityFreeTransfer, stabilityFreeApprove} {
		if c := r.w.cfg.Testnet; c != nil {
			if c.weights[kind] == 0 {
				continue
			}
		} else if kind > stabilityPQ {
			continue
		}
		t, err := r.w.template(a, 0, kind)
		if err != nil {
			return err
		}
		gas, err := r.ec.EstimateGas(ctx, ethereum.CallMsg{From: a.address, To: &t.to, GasPrice: r.priceFor(kind), Value: t.value, Data: t.data})
		if err != nil {
			return fmt.Errorf("%s preflight failed (fund accounts and initialize pool/allowance first): %w", stabilityNames[kind], err)
		}
		if gas > t.gas {
			return fmt.Errorf("%s preflight gas %d exceeds limit %d", stabilityNames[kind], gas, t.gas)
		}
		if kind == stabilityAMM {
			r.w.sqrtPrice.Sub(r.w.sqrtPrice, big.NewInt(1))
		}
	}
	r.w.sqrtPrice.Lsh(big.NewInt(1), 96)
	return nil
}

func (r *stabilityRunner) signed(a *stabilityAccount, t stabilityTemplate) (*stabilityPending, error) {
	tx, err := types.SignTx(types.NewTransaction(a.nonce, t.to, t.value, t.gas, r.priceFor(t.kind), t.data), r.signer, a.key)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return &stabilityPending{tx: tx, account: a, template: t, first: now, last: now}, nil
}
func (r *stabilityRunner) send(ctx context.Context) error {
	// Testnet submissions are journaled. Do not turn a pending RPC hash into a new attempt.
	if r.runBudget == nil {
		if err := r.retry(ctx); err != nil {
			return err
		}
	}
	for _, p := range r.pending {
		if time.Since(p.first) > 3*time.Minute {
			return invariant("transaction %s unresolved for 3 minutes; stopping new submissions", p.tx.Hash())
		}
	}
	budget := int(r.tokens + 1e-9)
	if budget < 1 {
		return nil
	}
	room := r.w.cfg.MaxPending - len(r.pending)
	if room < budget {
		budget = room
	}
	if budget > 500 {
		budget = 500
	}
	if c := r.w.cfg.Testnet; c != nil {
		if err := r.receiveBatches(false); err != nil {
			return err
		}
		budget = min(budget, c.batch*(cap(r.results)-r.outstanding), r.remaining)
	}
	if budget <= 0 {
		return nil
	}
	var reserved big.Int
	var send []*stabilityPending
	// A preparation failure must release accounts whose transactions never reached submit().
	defer func() {
		for _, p := range send {
			if _, ok := r.pending[p.tx.Hash()]; !ok {
				p.account.busy = false
				if p.template.kind == stabilityRefill {
					p.template.receiver.busy = false
				}
			}
		}
	}()
	for checked := 0; checked < len(r.w.accounts) && len(send) < budget; checked++ {
		i := r.nextAccount % len(r.w.accounts)
		r.nextAccount++
		a := r.w.accounts[i]
		if a.busy {
			continue
		}
		if r.w.treasury != nil && a.balance.Cmp(r.low) < 0 {
			// Cache is conservative for swap proceeds/refunds; refresh before spending treasury funds.
			balance, err := r.ec.BalanceAt(ctx, a.address, nil)
			if err != nil {
				r.lastHealthy = time.Time{}
				if e := r.log.Write(map[string]interface{}{"event": "balance_rpc_pause", "error": err.Error()}); e != nil {
					return e
				}
				break
			}
			a.balance = balance
			if balance.Cmp(r.low) < 0 {
				if r.w.treasury != nil && !r.w.treasury.busy {
					value := new(big.Int).Sub(r.refill, balance)
					need := new(big.Int).Add(value, new(big.Int).Mul(big.NewInt(21000), r.price))
					if r.w.treasury.balance.Cmp(need) < 0 {
						return fmt.Errorf("refill treasury balance insufficient; replenish %s and restart", r.w.treasury.address)
					}
					t := stabilityTemplate{kind: stabilityRefill, to: a.address, value: value, gas: 21000, receiver: a}
					p, err := r.signed(r.w.treasury, t)
					if err != nil {
						return err
					}
					a.busy = true
					r.w.treasury.busy = true
					send = append(send, p)
				}
				continue
			}
		}
		kind := r.w.chooseKind()
		if kind == stabilityERC20 && a.tokenBalance.Sign() == 0 {
			continue
		}
		t, err := r.w.template(a, i, kind)
		if err != nil {
			return err
		}
		p, err := r.signed(a, t)
		if err != nil {
			return err
		}
		if r.runBudget != nil {
			cost := p.tx.Cost()
			cost.Add(cost, r.w.cfg.Testnet.reserve)
			if a.balance.Cmp(cost) < 0 {
				return invariant("insufficient testnet funds for %s", a.address)
			}
			reserved.Add(&reserved, cost)
			if r.runBudget.Cmp(&reserved) < 0 {
				return invariant("runLimit reached")
			}

		}
		a.busy = true
		send = append(send, p)
	}
	r.tokens -= float64(len(send))
	return r.submit(ctx, send, true)
}
func (r *stabilityRunner) submit(ctx context.Context, send []*stabilityPending, fresh bool) error {
	if len(send) == 0 {
		return nil
	}
	batch := make([]rpc.BatchElem, len(send))
	hashes := make([]common.Hash, len(send))
	for i, p := range send {
		data, err := p.tx.MarshalBinary()
		if err != nil {
			return err
		}
		batch[i] = rpc.BatchElem{Method: "eth_sendRawTransaction", Args: []interface{}{hexutil.Bytes(data)}, Result: &hashes[i]}
		p.last = time.Now()
		if fresh && r.runBudget == nil {
			r.pending[p.tx.Hash()] = p
			r.counts[p.template.kind].Submitted++
		}
	}
	if r.runBudget != nil {
		return r.dispatch(ctx, send, batch)
	}
	err := r.rpc.BatchCallContext(ctx, batch)
	// A transport error may occur after acceptance. Retain the identical signed tx and its nonce.
	var firstError string
	for i, b := range batch {
		if err != nil || b.Error != nil {
			if firstError == "" && b.Error != nil {
				firstError = b.Error.Error()
			}
			r.rejected++
			continue
		}
		if hashes[i] != send[i].tx.Hash() {
			return invariant("RPC returned an unexpected transaction hash")
		}
	}
	if firstError != "" {
		if e := r.log.Write(map[string]interface{}{"event": "send_rejected_or_uncertain", "error": firstError}); e != nil {
			return e
		}
	}
	if err != nil {
		r.lastHealthy = time.Time{}
		return r.log.Write(map[string]interface{}{"event": "send_uncertain", "transactions": len(send), "error": err.Error()})
	}
	return nil
}
func (r *stabilityRunner) retry(ctx context.Context) error {
	var retry []*stabilityPending
	for _, p := range r.pending {

		if time.Since(p.last) > 10*time.Second {
			retry = append(retry, p)
			if len(retry) == 100 {
				break
			}
		}
	}
	return r.submit(ctx, retry, false)
}

func (r *stabilityRunner) collect(ctx context.Context) error {
	head, err := r.header(ctx, "latest")
	if err != nil {
		return err
	}
	h, err := r.header(ctx, hexutil.EncodeUint64(r.cursor))
	if err != nil {
		return err
	}
	if h.Hash != r.cursorHash {
		return invariant("canonical reorg at block %d; record and reconcile before restarting", r.cursor)
	}
	stop := uint64(head.Number)
	if stop > r.cursor+20 {
		stop = r.cursor + 20
	}
	for n := r.cursor + 1; n <= stop; n++ {
		h, err = r.header(ctx, hexutil.EncodeUint64(n))
		if err != nil {
			return err
		}
		if h.ParentHash != r.cursorHash {
			return invariant("non-contiguous canonical chain")
		}
		var receipts []*types.Receipt
		if err = r.rpc.CallContext(ctx, &receipts, "eth_getBlockReceipts", hexutil.EncodeUint64(n)); err != nil {
			return err
		}
		if len(receipts) == 0 && h.GasUsed != 0 {
			return fmt.Errorf("empty receipt response for block %d", n)
		}
		for _, receipt := range receipts {
			if receipt.BlockHash != h.Hash {
				return fmt.Errorf("receipt block hash mismatch")
			}
		}
		for _, receipt := range receipts {
			p, ok := r.pending[receipt.TxHash]
			if !ok {
				continue
			}
			if err = r.acceptReceipt(p, receipt); err != nil {
				return err
			}
		}
		r.cursor = n
		r.cursorHash = h.Hash
		if h.BaseFee != nil && r.w.cfg.Testnet == nil {
			floor := new(big.Int).Div(new(big.Int).Mul((*big.Int)(h.BaseFee), big.NewInt(12)), big.NewInt(10))
			if floor.Cmp(r.price) > 0 {
				r.price = floor
			}
		}
		r.gasWindow = append(r.gasWindow, uint64(h.GasUsed))
		r.limitWindow = append(r.limitWindow, uint64(h.GasLimit))
		if len(r.gasWindow) > r.w.cfg.WindowBlocks {
			r.gasWindow = r.gasWindow[1:]
			r.limitWindow = r.limitWindow[1:]
		}
		var used, limit uint64
		for i := range r.gasWindow {
			used += r.gasWindow[i]
			limit += r.limitWindow[i]
		}
		utilization := float64(used) / float64(limit)
		if r.w.cfg.Testnet == nil && len(r.gasWindow) == r.w.cfg.WindowBlocks && n-r.lastControl >= uint64(r.w.cfg.WindowBlocks) {
			backlog := 0
			if len(r.pending) > int(math.Max(10, r.rate*2)) {
				backlog = len(r.pending)
			}
			r.rate = adjustStabilityTPS(r.rate, utilization, r.w.cfg.TargetUtilization, r.w.cfg.MaxTPS, backlog)
			r.lastControl = n
		}
		if err = r.logSnapshot(map[string]interface{}{"event": "block", "block": n, "hash": h.Hash, "gasUsed": uint64(h.GasUsed), "gasLimit": uint64(h.GasLimit), "weightedWindowUtilization": utilization, "pending": len(r.pending), "sendErrorsOrUncertain": r.rejected}); err != nil {
			return err
		}
	}
	if r.cursor < uint64(head.Number) {
		return fmt.Errorf("catching up receipt collection at %d of %d", r.cursor, uint64(head.Number))
	}
	return r.refreshBalances(ctx)
}
func (r *stabilityRunner) acceptReceipt(p *stabilityPending, receipt *types.Receipt) error {
	count := &r.counts[p.template.kind]
	elapsed := time.Since(p.first).Seconds()
	if p.template.kind != stabilityRefill && r.latencies != nil {
		r.latencies.record(elapsed)
	}
	count.LatencySeconds += elapsed
	count.MaxLatencySeconds = math.Max(count.MaxLatencySeconds, elapsed)
	count.GasUsed += receipt.GasUsed
	delete(r.pending, p.tx.Hash())
	p.account.busy = false
	p.account.nonce = p.tx.Nonce() + 1
	price := receipt.EffectiveGasPrice
	if price == nil {
		price = p.tx.GasPrice()
	}
	p.account.balance.Sub(p.account.balance, new(big.Int).Mul(new(big.Int).SetUint64(receipt.GasUsed), price))
	if receipt.Status != types.ReceiptStatusSuccessful {
		count.Failed++
		if p.template.kind == stabilityRefill {
			p.template.receiver.busy = false
		}
		_ = r.log.Write(map[string]interface{}{"event": "failed_receipt", "hash": receipt.TxHash, "kind": stabilityNames[p.template.kind], "block": receipt.BlockNumber})
		return invariant("%s transaction reverted: %s", stabilityNames[p.template.kind], receipt.TxHash)
	}
	if err := r.validateEvent(p, receipt); err != nil {
		count.Failed++
		return err
	}
	count.Successful++
	p.account.balance.Sub(p.account.balance, p.tx.Value()) // Conservative: swap refunds/proceeds are refreshed before refills.
	switch p.template.kind {
	case stabilityERC20:
		p.account.tokenBalance.Sub(p.account.tokenBalance, big.NewInt(1))
		p.template.receiver.tokenBalance.Add(p.template.receiver.tokenBalance, big.NewInt(1))
	case stabilityRefill:
		p.template.receiver.balance.Add(p.template.receiver.balance, p.tx.Value())
		p.template.receiver.busy = false
	}
	return nil
}
func (r *stabilityRunner) validateEvent(p *stabilityPending, receipt *types.Receipt) error {
	if p.template.kind == stabilityRefill {
		return nil
	}
	topic := crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))
	address := p.template.to
	if p.template.kind == stabilityFreeTransfer || p.template.kind == stabilityFreeApprove {
		return r.checkFreeReceipt(p, receipt)
	}
	if p.template.kind == stabilityPQ || p.template.kind == stabilitySLH {
		topic = crypto.Keccak256Hash([]byte("Executed(uint256)"))
	}
	var pool common.Hash
	if p.template.kind == stabilityAMM {
		topic = crypto.Keccak256Hash([]byte("Swap(bytes32,address,int128,int128,uint160,uint128,int24,uint24)"))
		address = common.HexToAddress(r.w.cfg.Manager)
		pool = r.w.poolID
	}
	for _, l := range receipt.Logs {
		if l.Address != address || len(l.Topics) == 0 || l.Topics[0] != topic {
			continue
		}
		switch p.template.kind {
		case stabilityERC20:
			if len(l.Topics) != 3 || common.BytesToAddress(l.Topics[1].Bytes()) != p.account.address || common.BytesToAddress(l.Topics[2].Bytes()) != p.template.receiver.address || new(big.Int).SetBytes(l.Data).Cmp(big.NewInt(1)) != 0 {
				continue
			}
		case stabilityAMM:
			if len(l.Topics) < 2 || l.Topics[1] != pool || len(l.Data) < 96 {
				continue
			}
			if new(big.Int).SetBytes(l.Data[:32]).Sign() == 0 || new(big.Int).SetBytes(l.Data[32:64]).Sign() == 0 {
				continue
			}
			if r.w.cfg.Testnet != nil && ((l.Data[0]&0x80 != 0) != (p.template.value.Sign() > 0) || (l.Data[0]^l.Data[32])&0x80 == 0) {
				continue
			}
			r.w.sqrtPrice.SetBytes(l.Data[64:96])
		case stabilityPQ, stabilitySLH:
			if len(l.Topics) != 2 || new(big.Int).SetBytes(l.Topics[1].Bytes()).Cmp(new(big.Int).SetBytes(p.template.data[4:36])) != 0 {
				continue
			}
		}
		return nil
	}
	return invariant("successful %s receipt missing expected business event: %s", stabilityNames[p.template.kind], receipt.TxHash)
}

// Rotated JSONL keeps detailed counters bounded on disk. Archives are pruned, never chain data.
type stabilityLog struct {
	private bool
	dir     string
	file    *os.File
	size    int64
}

var stabilityLogSequence atomic.Uint64

func newStabilityLog(dir string) (*stabilityLog, error) {
	l := &stabilityLog{dir: dir}
	return l, l.rotate()
}
func (l *stabilityLog) rotate() error {
	if l.file != nil {
		if err := l.file.Close(); err != nil {
			return err
		}
	}
	name := filepath.Join(l.dir, "metrics-"+time.Now().UTC().Format("20060102T150405.000000000")+"-"+strconv.FormatUint(stabilityLogSequence.Add(1), 10)+".jsonl")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	l.file = f
	l.size = 0
	files, err := filepath.Glob(filepath.Join(l.dir, "metrics-*.jsonl"))
	if err != nil {
		return err
	}
	for len(files) > 16 {
		if err = os.Remove(files[0]); err != nil {
			return err
		}
		files = files[1:]
	}
	return nil
}
func (l *stabilityLog) Write(event map[string]interface{}) error {
	if l.private && event["error"] != nil && event["error"] != "" {
		event["error"] = "testnet operation failed"
	}
	if _, ok := event["time"]; !ok {
		event["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if l.size+int64(len(data)+1) > 64<<20 {
		if err = l.rotate(); err != nil {
			return err
		}
	}
	n, err := l.file.Write(append(data, '\n'))
	l.size += int64(n)
	return err
}
func (l *stabilityLog) Close() error {
	if l.file == nil {
		return nil
	}
	return l.file.Close()
}

// OP receipts also charge L1 data fees. Refresh canonical balances in bounded batches instead of
// estimating solvency from execution gas alone. At 5,000 accounts each is checked every ~50 seconds.
func (r *stabilityRunner) refreshBalances(ctx context.Context) error {
	tag := hexutil.EncodeUint64(r.cursor)
	n := 100
	if r.w.cfg.Testnet != nil {
		// The gateway accepts latest for balances but rejects block numbers.
		// Rotate a single bounded batch and keep the receipt cursor pinned.
		tag = "latest"
		n = min(testnetBatchLimit, max(1, int(math.Ceil(r.rate))))
	}
	if n > len(r.w.accounts) {
		n = len(r.w.accounts)
	}
	balances := make([]hexutil.Big, n)
	batch := make([]rpc.BatchElem, n)
	for i := range batch {
		a := r.w.accounts[(r.refreshAccount+i)%len(r.w.accounts)]
		batch[i] = rpc.BatchElem{Method: "eth_getBalance", Args: []interface{}{a.address, tag}, Result: &balances[i]}
	}
	if err := readStabilityBatch(ctx, r.rpc, batch, r.w.cfg.Testnet != nil); err != nil {
		return err
	}
	for i, b := range batch {
		if b.Error != nil {
			return b.Error
		}
		r.w.accounts[(r.refreshAccount+i)%len(r.w.accounts)].balance.Set((*big.Int)(&balances[i]))
	}
	r.refreshAccount = (r.refreshAccount + n) % len(r.w.accounts)
	if r.w.treasury != nil && !r.w.treasury.busy {
		b, err := r.ec.BalanceAt(ctx, r.w.treasury.address, new(big.Int).SetUint64(r.cursor))
		if err != nil {
			return err
		}
		r.w.treasury.balance = b
	}
	return nil
}

// Use the hash returned by RPC, not Header.Hash(): the pinned go-ethereum predates Prague header
// fields and recomputing a newer header would produce a different hash.
type stabilityHeader struct {
	Number     hexutil.Uint64 `json:"number"`
	Hash       common.Hash    `json:"hash"`
	ParentHash common.Hash    `json:"parentHash"`
	GasUsed    hexutil.Uint64 `json:"gasUsed"`
	GasLimit   hexutil.Uint64 `json:"gasLimit"`
	BaseFee    *hexutil.Big   `json:"baseFeePerGas"`
}

func (r *stabilityRunner) header(ctx context.Context, tag string) (*stabilityHeader, error) {
	var h *stabilityHeader
	if err := r.rpc.CallContext(ctx, &h, "eth_getBlockByNumber", tag, false); err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ethereum.NotFound
	}
	if h.Hash == (common.Hash{}) || h.GasLimit == 0 {
		return nil, fmt.Errorf("invalid block header at %s", tag)
	}
	return h, nil
}
