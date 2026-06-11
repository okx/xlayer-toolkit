---
name: adventure-gas-price-guard
description: sendSimpleBatch silently overrides gasPrice=0 to 100 Gwei default when using > 0 comparison guard
---

## [Pitfall] sendSimpleBatch gasPrice=0 Silent Override

The adventure benchmark framework's `sendSimpleBatch` function (in `tools/adventure/utils/tx.go`) uses a comparison guard to decide whether to apply the caller-specified gasPrice or fall back to the 100 Gwei default. If the guard checks `gasPrice.Cmp(big.NewInt(0)) > 0`, any caller passing `big.NewInt(0)` (e.g. for gasless transactions) will have their value silently replaced with 100 Gwei — the transaction succeeds but with incorrect gas pricing, producing misleading benchmark results.

**Trigger**: Passing `gasPrice = big.NewInt(0)` (or any zero-equivalent) to `NewTxParam` when `sendSimpleBatch` uses `> 0` as the nil-check guard.

**Correct**: The guard must check only for `nil`, not for `> 0`:
```go
// Correct — honors gasPrice=0
gasPrice := defaultGasPrice
if txTemplate.gasPrice != nil {
    gasPrice = txTemplate.gasPrice
}
```

[Rule] When adding nil-check guards for numeric parameters in the tx framework, use `!= nil` — never use value-comparison (`> 0`, `Sign() > 0`) as a proxy for "was explicitly set." Zero is a valid explicit value in blockchain contexts (gasless, zero-value transfers).

**Module**: `tools/adventure/utils/` (batch transaction framework)

**Source**: Code Review finding (XLOP-1103); TD §4.9.1 risk assessment classified as "was actual bug"

**Date**: 2026-06-11

**Hit count**: 1
