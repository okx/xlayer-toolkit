package main

import (
	"bytes"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"gitlab.okg.com/github/xlayer-sdk/pqc/go/mldsa"
	"math/big"
	"os"
	"path/filepath"
	"testing"
)

func TestTwentyThousandUniqueKeys(t *testing.T) {
	seen := map[common.Hash]bool{}
	for i := 0; i < 20000; i++ {
		k, e := pqKey(i)
		if e != nil {
			t.Fatal(e)
		}
		h := crypto.Keccak256Hash(k.PublicKey())
		if seen[h] {
			t.Fatalf("duplicate key %d", i)
		}
		seen[h] = true
	}
}
func TestOperationModesAndNonceBinding(t *testing.T) {
	k, e := pqKey(42)
	if e != nil {
		t.Fatal(e)
	}
	m := manifest{Mode: "calldata", Wallets: []common.Address{{1}}, Target: common.Address{2}, Implementation: common.Address{3}}
	a, h, e := makeOp(m, 0, big.NewInt(1), k)
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := mldsa.Verify(k.PublicKey(), walletDigest(h, m.Implementation), a.Signature[38+1952:]); e != nil || !ok {
		t.Fatalf("signature %v/%v", ok, e)
	}
	m.Mode = "storage"
	b, hb, e := makeOp(m, 0, big.NewInt(1), k)
	if e != nil {
		t.Fatal(e)
	}
	if h != hb || !bytes.Equal(a.Signature[38+1952:], b.Signature[38:]) {
		t.Fatal("mode changed signed message")
	}
	wa, e := epABI.Pack("handleOps", []userOp{a}, common.Address{4})
	if e != nil {
		t.Fatal(e)
	}
	wb, e := epABI.Pack("handleOps", []userOp{b}, common.Address{4})
	if e != nil {
		t.Fatal(e)
	}
	if len(wa)-len(wb) != 1952 {
		t.Fatal("wrong ABI delta")
	}
	_, other, e := makeOp(m, 0, big.NewInt(2), k)
	if e != nil {
		t.Fatal(e)
	}
	if h == other {
		t.Fatal("nonce not bound")
	}
	m.Wallets[0] = common.Address{5}
	_, other, e = makeOp(m, 0, big.NewInt(1), k)
	if e != nil {
		t.Fatal(e)
	}
	if h == other {
		t.Fatal("wallet not bound")
	}
}
func TestReceiptRequiresUserOperationAndMint(t *testing.T) {
	h := common.Hash{1}
	w, target := common.Address{2}, common.Address{3}
	data := make([]byte, 128)
	data[63] = 1
	amount := make([]byte, 32)
	amount[31] = 1
	r := &types.Receipt{Status: 1, Logs: []*types.Log{{Address: entryPoint, Topics: []common.Hash{opEvent, h, common.BytesToHash(w.Bytes()), {}}, Data: data}, {Address: target, Topics: []common.Hash{mintEvent, common.BytesToHash(w.Bytes())}, Data: amount}}}
	if e := validateReceipt(r, h, w, target); e != nil {
		t.Fatal(e)
	}
	r.Logs[0].Data[63] = 0
	if e := validateReceipt(r, h, w, target); e == nil {
		t.Fatal("accepted failed operation")
	}
	r.Logs[0].Data[63] = 1
	r.Logs = r.Logs[:1]
	if e := validateReceipt(r, h, w, target); e == nil {
		t.Fatal("accepted missing execution")
	}
}
func TestReportRejectsTruncatedLog(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "operations.jsonl"), []byte(`{"event":"operation"`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := report(dir); e == nil {
		t.Fatal("accepted truncated log")
	}
}
