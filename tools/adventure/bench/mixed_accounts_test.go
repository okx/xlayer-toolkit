package bench

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/okx/adventure/utils"
)

func testOwners(t *testing.T) []*stabilityAccount {
	t.Helper()
	raw, err := openSSLRandom(context.Background(), 2*scalarSize)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(raw)
	owners, err := decodeAccounts(raw, common.Address{})
	if err != nil {
		t.Fatal(err)
	}
	return owners
}

func TestMixedInitGeneratedAccounts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "deployment.json")
	cache := path + ".accounts.enc"
	owners := testOwners(t)
	start, end, err := stabilityRange(utils.TransferConfig{Accounts: 5000, AccountOffset: "0:20"})
	if err != nil || start != 0 || end != 20 {
		t.Fatal("unexpected range")
	}
	if _, err = mixedAccounts(ctx, path, owners[0], start, end, false); err == nil {
		t.Fatal("bench created accounts")
	}
	if _, err = os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("read-only load wrote cache")
	}
	first, err := mixedAccounts(ctx, path, owners[0], start, end, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 20 {
		t.Fatal("wrong account count")
	}
	info, err := os.Stat(cache)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe permissions", err)
	}
	sealed, err := os.ReadFile(cache)
	if err != nil || !bytes.HasPrefix(sealed, []byte(accountHeader)) {
		t.Fatal("missing encrypted cache")
	}
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, create := range []bool{true, false} {
		again, err := mixedAccounts(ctx, path, owners[0], start, end, create)
		if err != nil {
			t.Fatal(err)
		}
		for i, a := range first {
			if a.address != again[i].address || a.address == owners[0].address || bytes.Contains(sealed, crypto.FromECDSA(a.key)) {
				t.Fatal("account reuse or confidentiality failed")
			}
		}
	}
	if _, err = mixedAccounts(ctx, path, owners[1], start, end, true); err == nil {
		t.Fatal("wrong owner accepted")
	}
	if _, err = mixedAccounts(ctx, path, owners[0], 1, 21, true); err == nil {
		t.Fatal("shifted range accepted")
	}
	if err = saveAccounts(cache, sealed); err == nil {
		t.Fatal("replaced existing cache")
	}
	current, err := os.ReadFile(cache)
	if err != nil || !bytes.Equal(current, sealed) {
		t.Fatal("cache mutated")
	}
	sealed[len(sealed)-1] ^= 1
	if err = os.WriteFile(cache, sealed, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = mixedAccounts(ctx, path, owners[0], start, end, true); err == nil {
		t.Fatal("tamper accepted")
	}
	if err = os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if _, err = mixedAccounts(ctx, path, owners[0], start, end, true); err == nil {
		t.Fatal("silently regenerated funded accounts")
	}
}

func TestMixedAccountSource(t *testing.T) {
	for _, source := range []string{"", "generated", "environment", "unknown"} {
		c := mixedConfig{AccountSource: source, Duration: 1, MaxTx: 1, Mix: map[string]int{"amm": 1}, Funding: "1ETH", InitLimit: "1ETH", RunLimit: "1ETH", L1Reserve: "1ETH"}
		b := utils.TransferConfig{MaxBatchSize: 1, PrecompileParams: utils.PQParams{Keys: 1}}
		t.Setenv("XLAYER_TESTNET_RPC", "http://localhost")
		err := c.validate(&b, []byte(`{"initialTPS":1}`))
		if (err != nil) != (source == "unknown") || source == "" && c.AccountSource != "generated" {
			t.Fatal(source, err)
		}
	}
}
