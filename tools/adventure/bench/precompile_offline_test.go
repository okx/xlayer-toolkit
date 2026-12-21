package bench

import (
	"bytes"
	"errors"
	"math/big"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/okx/adventure/utils"
)

type statusReplica struct {
	calls atomic.Int32
}

func (s *statusReplica) Call(msg map[string]any, _ string) (hexutil.Bytes, error) {
	input, _ := msg["input"].(string)
	if input == "" {
		input, _ = msg["data"].(string)
	}
	data := common.FromHex(input)
	if len(data) != 36 || !bytes.Equal(data[:4], crypto.Keccak256([]byte("executed(uint256)"))[:4]) {
		return nil, errors.New("unexpected status query")
	}
	id := new(big.Int).SetBytes(data[4:])
	if !id.IsInt64() || id.Int64() != int64(s.calls.Add(1)-1) {
		return nil, errors.New("unexpected counter index")
	}
	return common.LeftPadBytes(id.Bytes(), 32), nil
}

func TestPrecompileOfflineCommands(t *testing.T) {
	temporaryDeployment(t)
	old := utils.TransferCfg
	t.Cleanup(func() { utils.TransferCfg = old })
	utils.TransferCfg = utils.TransferConfig{}
	node := new(statusReplica)
	server := rpc.NewServer()
	defer server.Stop()
	if err := server.RegisterName("eth", node); err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(server)
	defer endpoint.Close()
	// The status command only needs a readable accounts file. Keep it empty.
	const accounts = "testdata/accounts/accounts-1.txt"
	if err := os.MkdirAll(filepath.Dir(accounts), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(accounts, nil, 0600); err != nil {
		t.Fatal(err)
	}
	const file = "offline.json"
	cfg := utils.TransferConfig{Accounts: 1, Rpc: []string{endpoint.URL}, PrecompileParams: utils.PQParams{Keys: 1, Scheme: SchemeMLDSA, InvalidRatio: 2}}
	if err := writeMixed(file, cfg); err != nil {
		t.Fatal(err)
	}
	if err := PrecompileStatus(file); err == nil {
		t.Fatal("missing deployment accepted")
	}
	art := pqArtifact{Format: pqCalldataFormat, Scheme: SchemeMLDSA, PQAccount: common.Address{1}.Hex(), Keys: 2, GasLimit: 100000}
	if err := writeMixed(pqAccountArtifacts, art); err != nil {
		t.Fatal(err)
	}
	if err := PrecompileStatus(file); err != nil {
		t.Fatal(err)
	}
	if node.calls.Load() != 2 {
		t.Fatal("status did not query both counters")
	}
	if err := PrecompileBench(file, SchemeSLHDSA); err == nil || !strings.Contains(err.Error(), "initialised") {
		t.Fatalf("scheme mismatch: %v", err)
	}
	if err := PrecompileBench(file, ""); err == nil || !strings.Contains(err.Error(), "invalidRatio") {
		t.Fatalf("bad ratio: %v", err)
	}
	if err := PrecompileInit("1ETH", file, "", 0); err == nil || !strings.Contains(err.Error(), "senderPrivateKey") {
		t.Fatalf("missing sender: %v", err)
	}
}

type preflightReply struct {
	first, second hexutil.Bytes
	calls         atomic.Int32
}

func (*preflightReply) ChainId() hexutil.Uint64 { return 1952 }
func (s *preflightReply) Call(map[string]any, string) (hexutil.Bytes, error) {
	reply := s.first
	if s.calls.Add(1) > 1 {
		reply = s.second
	}
	if reply == nil {
		return nil, errors.New("simulated RPC error")
	}
	return reply, nil
}

func TestPrecompilePreflightFailures(t *testing.T) {
	zero := make(hexutil.Bytes, 32)
	one := common.LeftPadBytes([]byte{1}, 32)
	for _, tc := range []struct {
		name          string
		first, second hexutil.Bytes
		want          string
	}{
		{"call failed", nil, nil, "precompile call to"},
		{"missing", hexutil.Bytes{}, nil, "returned 0 bytes"},
		{"valid rejected", zero, nil, "rejected a valid"},
		{"second call failed", one, nil, "tampered signature failed"},
		{"invalid accepted", one, one, "accepted a tampered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := rpc.NewServer()
			defer server.Stop()
			if err := server.RegisterName("eth", &preflightReply{first: tc.first, second: tc.second}); err != nil {
				t.Fatal(err)
			}
			raw := rpc.DialInProc(server)
			defer raw.Close()
			err := preflight(ethclient.NewClient(raw), SchemeMLDSA, fakeVector(SchemeMLDSA))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestReceiptStatusAndPQQueryErrors(t *testing.T) {
	contract, err := abi.JSON(strings.NewReader(PQAccountABI))
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []uint64{0, 1} {
		server := rpc.NewServer()
		defer server.Stop()
		tx := common.Hash{1}
		receipt := &types.Receipt{Status: status, TxHash: tx, BlockNumber: big.NewInt(1), Logs: []*types.Log{}}
		if err := server.RegisterName("eth", &confirmedStub{receipt}); err != nil {
			t.Fatal(err)
		}
		raw := rpc.DialInProc(server)
		defer raw.Close()
		ec := ethclient.NewClient(raw)
		if err := waitReceipt(ec, tx); (err == nil) != (status == 1) {
			t.Fatalf("status %d: %v", status, err)
		}
		if _, err := callPQ(ec, contract, common.Address{}, "executed"); err == nil {
			t.Fatal("missing index accepted")
		}
		if _, err := callPQ(ec, contract, common.Address{}, "executed", big.NewInt(0)); err == nil {
			t.Fatal("missing RPC accepted")
		}
	}
}
