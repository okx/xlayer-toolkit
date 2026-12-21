package bench

import (
	"context"
	"math"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"
)

// Only the runner owns pending accounts, nonces, rate limits and counters.
// Each RPC goroutine owns one disjoint section of the encoded request.
type batchResult struct {
	rejected uint64
	err      error
}

func sendMixedBatch(ctx context.Context, client *rpc.Client, batch []rpc.BatchElem, expected []common.Hash, results chan<- batchResult) {
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := client.BatchCallContext(call, batch); err != nil {
		results <- batchResult{uint64(len(batch)), invariant("uncertain testnet submission; reconcile pending hashes")}
		return
	}
	var result batchResult
	for i, b := range batch {
		if b.Error != nil {
			result.rejected++
			result.err = invariant("testnet RPC rejected a submission; reconcile pending hashes")
		} else if *b.Result.(*common.Hash) != expected[i] {
			result.rejected++
			result.err = invariant("RPC returned an unexpected transaction hash")
		}
	}
	results <- result
}

func (r *stabilityRunner) finishBatch(result batchResult) error {
	r.outstanding--
	r.rejected += result.rejected
	return result.err
}

// Consume ready results before reserving more slots. In particular, a queued
// rejection must not be ignored just because the timer was selected first.
func (r *stabilityRunner) receiveBatches(wait bool) error {
	var first error
	for r.outstanding > 0 {
		var result batchResult
		if wait {
			result = <-r.results
		} else {
			select {
			case result = <-r.results:
			default:
				return first
			}
		}
		if e := r.finishBatch(result); first == nil {
			first = e
		}
	}
	return first
}

func (r *stabilityRunner) credit(now time.Time) {
	elapsed := now.Sub(r.lastCredit).Seconds()
	r.lastCredit = now
	if time.Since(r.lastHealthy) > 5*time.Second {
		r.tokens = 0
		return
	}
	// Bound catch-up after a slow block read to two normal ticks.
	r.tokens = math.Min(r.tokens+r.rate*max(elapsed, 0), math.Min(500, r.rate*.2+1))
}

func (r *stabilityRunner) dispatch(ctx context.Context, send []*stabilityPending, batch []rpc.BatchElem) error {
	if err := r.receiveBatches(false); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	size := r.w.cfg.Testnet.batch
	if len(batch) > (cap(r.results)-r.outstanding)*size {
		return invariant("insufficient RPC slots")
	}
	expected := make([]common.Hash, len(send))
	for i, p := range send {
		expected[i] = p.tx.Hash()
		r.pending[expected[i]] = p
	}
	// A single atomic snapshot covers every batch before the first RPC starts.
	// On failure no nonce has left this process and no counters are charged.
	if err := r.saveMixedPending(); err != nil {
		for _, h := range expected {
			delete(r.pending, h)
		}
		return invariant("cannot journal pending transactions")
	}
	for _, p := range send {
		c := &r.counts[p.template.kind]
		c.Submitted++
		c.CalldataBytes += uint64(len(p.template.data))
		r.runBudget.Sub(r.runBudget, p.tx.Cost())
		r.runBudget.Sub(r.runBudget, r.w.cfg.Testnet.reserve)
	}
	r.remaining -= len(send)
	// A timed-out run stops new reservations. Finish already journaled RPCs
	// under their own timeout, then collect receipts before returning.
	callCtx := context.WithoutCancel(ctx)
	for i := 0; i < len(batch); i += size {
		end := min(i+size, len(batch))
		r.outstanding++
		go sendMixedBatch(callCtx, r.rpc, batch[i:end:end], expected[i:end:end], r.results)
	}
	return nil
}
