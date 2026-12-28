package main

import (
	"context"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

// Only an explicitly selected local Anvil fixture permits the test-only precompile stub.
// Never run this against an external RPC. The contract tests separately check exact precompile input.
func TestLocalAnvilHandleOps(t *testing.T) {
	root := os.Getenv("SMARTWALLET_ANVIL_FIXTURES")
	if root == "" {
		t.Skip("set SMARTWALLET_ANVIL_FIXTURES for local deployment smoke test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ec, e := ethclient.DialContext(ctx, "http://127.0.0.1:18599")
	if e != nil {
		t.Fatal(e)
	}
	defer ec.Close()
	var version string
	if e = ec.Client().CallContext(ctx, &version, "web3_clientVersion"); e != nil || !strings.Contains(strings.ToLower(version), "anvil") {
		t.Fatal("local Anvil required", e)
	}
	var ignored interface{}
	if raw, e := os.ReadFile("../../testdata/accounts/accounts-8.txt"); e == nil {
		for _, text := range strings.Fields(string(raw)) {
			key, e := crypto.HexToECDSA(strings.TrimPrefix(text, "0x"))
			if e != nil {
				t.Fatal(e)
			}
			if e = ec.Client().CallContext(ctx, &ignored, "anvil_setBalance", crypto.PubkeyToAddress(key.PublicKey), "0x8ac7230489e80000"); e != nil {
				t.Fatal(e)
			}
		}
	}
	if e = ec.Client().CallContext(ctx, &ignored, "anvil_setCode", common.HexToAddress("0x786C617965720000000000000000000000000100"), "0x600160005260206000f3"); e != nil {
		t.Fatal(e)
	}
	k, e := crypto.HexToECDSA("59c6995e998f97a5a0044966f0945389dc9e86dae88c7a8412f4603b6b78690d")
	if e != nil {
		t.Fatal(e)
	}
	hashABI := mustABI(`[{"type":"function","name":"getUserOpHash","stateMutability":"view","inputs":[` + strings.Replace(opTuple, `"tuple[]"`, `"tuple"`, 1) + `],"outputs":[{"type":"bytes32"}]}]`)
	for _, mode := range []string{"calldata", "storage"} {
		b, e := os.ReadFile(filepath.Join(root, "anvil-"+mode+".json"))
		if e != nil {
			t.Fatal(e)
		}
		var m manifest
		if e = json.Unmarshal(b, &m); e != nil {
			t.Fatal(e)
		}
		pq, e := pqKey(0)
		if e != nil {
			t.Fatal(e)
		}
		v, e := query(ctx, ec, entryPoint, epABI, "getNonce", m.Wallets[0], new(big.Int))
		if e != nil {
			t.Fatal(e)
		}
		op, h, e := makeOp(m, 0, v[0].(*big.Int), pq)
		if e != nil {
			t.Fatal(e)
		}
		wire, e := hashABI.Pack("getUserOpHash", op)
		if e != nil {
			t.Fatal(e)
		}
		raw, e := ec.CallContract(ctx, ethereum.CallMsg{To: &entryPoint, Data: wire}, nil)
		if e != nil {
			t.Fatal(e)
		}
		if common.BytesToHash(raw) != h {
			t.Fatalf("Go/EntryPoint hash mismatch %s", mode)
		}
		state := accountState{key: k, pq: pq}
		for range 2 {
			r := submit(ctx, ec, m, 0, &state, crypto.PubkeyToAddress(k.PublicKey))
			if r.err != nil {
				t.Fatal(mode, r.err)
			}
		}
	}
}
