package bench

import (
	"math/big"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcmn "github.com/ethereum/go-ethereum/common"

	"github.com/okx/adventure/utils"
)

func TestHybridBenchAlternatingPattern(t *testing.T) {
	erc20ABI, _ := abi.JSON(strings.NewReader(ERC20ABI))
	tokenAddr := ethcmn.HexToAddress("0x1234567890abcdef1234567890abcdef12345678")
	normalGasPrice := big.NewInt(10000000000)

	gaslessData, _ := erc20ABI.Pack("transfer", ethcmn.HexToAddress(DeadAddr), big.NewInt(0))
	normalData, _ := erc20ABI.Pack("transfer", ethcmn.HexToAddress(HybridFixedRecipient), big.NewInt(1))

	var counter uint64
	for i := 0; i < 10; i++ {
		c := atomic.AddUint64(&counter, 1)
		var param utils.TxParam
		if c%2 == 1 {
			param = utils.NewTxParam(&tokenAddr, nil, BenchGasLimit, big.NewInt(0), gaslessData)
		} else {
			param = utils.NewTxParam(&tokenAddr, nil, BenchGasLimit, normalGasPrice, normalData)
		}
		if c%2 == 1 {
			if param.GetGasPrice().Cmp(big.NewInt(0)) != 0 {
				t.Fatalf("iter %d: gasless leg should have gasPrice=0", i)
			}
		} else {
			if param.GetGasPrice().Cmp(normalGasPrice) != 0 {
				t.Fatalf("iter %d: normal leg should have gasPrice=10Gwei", i)
			}
		}
	}
}

func TestHybridFixedRecipientConstant(t *testing.T) {
	if ethcmn.HexToAddress(HybridFixedRecipient) == (ethcmn.Address{}) {
		t.Fatal("HybridFixedRecipient should be non-zero")
	}
}
