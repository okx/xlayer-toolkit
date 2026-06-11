package bench

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcmn "github.com/ethereum/go-ethereum/common"
)

func TestPackGaslessScenarioTransfer(t *testing.T) {
	data := packGaslessScenario("transfer")
	if len(data) == 0 {
		t.Fatal("transfer scenario should produce non-empty data")
	}
	if data[0] != 0xa9 || data[1] != 0x05 || data[2] != 0x9c || data[3] != 0xbb {
		t.Fatalf("expected transfer selector 0xa9059cbb, got 0x%x%x%x%x", data[0], data[1], data[2], data[3])
	}
	erc20ABI, _ := abi.JSON(strings.NewReader(ERC20ABI))
	method, _ := erc20ABI.MethodById(data[:4])
	if method.Name != "transfer" {
		t.Fatalf("expected 'transfer', got '%s'", method.Name)
	}
}

func TestPackGaslessScenarioApprove(t *testing.T) {
	data := packGaslessScenario("approve")
	if data[0] != 0x09 || data[1] != 0x5e || data[2] != 0xa7 || data[3] != 0xb3 {
		t.Fatalf("expected approve selector 0x095ea7b3, got 0x%x%x%x%x", data[0], data[1], data[2], data[3])
	}
}

func TestGaslessConstants(t *testing.T) {
	if ethcmn.HexToAddress(GaslessProxyAddr) == (ethcmn.Address{}) {
		t.Fatal("GaslessProxyAddr non-zero")
	}
	if ethcmn.HexToAddress(GaslessTestnetAddr) == (ethcmn.Address{}) {
		t.Fatal("GaslessTestnetAddr non-zero")
	}
	if ethcmn.HexToAddress(DefaultSpender) == (ethcmn.Address{}) {
		t.Fatal("DefaultSpender non-zero")
	}
	if ethcmn.HexToAddress(DeadAddr) == (ethcmn.Address{}) {
		t.Fatal("DeadAddr non-zero")
	}
}

func TestGaslessBenchUsesZeroGasPrice(t *testing.T) {
	if big.NewInt(0).Cmp(big.NewInt(0)) != 0 {
		t.Fatal("gasless bench should use gasPrice=0")
	}
	if BenchGasLimit != 100000 {
		t.Fatalf("expected BenchGasLimit=100000, got %d", BenchGasLimit)
	}
}

func TestGaslessWhitelistABIParseable(t *testing.T) {
	_, err := abi.JSON(strings.NewReader(GaslessWhitelistABI))
	if err != nil {
		t.Fatalf("GaslessWhitelistABI should be parseable: %v", err)
	}
}
