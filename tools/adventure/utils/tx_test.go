package utils

import (
	"context"
	"crypto/ecdsa"
	"math/big"
	"testing"

	ethcmn "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

type MockClient struct {
	chainID         *big.Int
	nonce           uint64
	batchTxs        [][]*types.Transaction
	queryNonceCalls int
}

func NewMockClient(chainID int64) *MockClient {
	return &MockClient{chainID: big.NewInt(chainID)}
}

func (m *MockClient) QueryNonce(hexAddr string) (uint64, error) {
	m.queryNonceCalls++
	return m.nonce, nil
}
func (m *MockClient) SendEthereumTx(privatekey *ecdsa.PrivateKey, nonce uint64, to ethcmn.Address, amount *big.Int, gasLimit uint64, gasPrice *big.Int, data []byte) (ethcmn.Hash, error) {
	return ethcmn.Hash{}, nil
}
func (m *MockClient) CreateContract(privatekey *ecdsa.PrivateKey, nonce uint64, amount *big.Int, gasLimit uint64, gasPrice *big.Int, data []byte) (ethcmn.Hash, error) {
	return ethcmn.Hash{}, nil
}
func (m *MockClient) SendMultipleEthereumTx(signedTxs []*types.Transaction) ([]ethcmn.Hash, error) {
	m.batchTxs = append(m.batchTxs, signedTxs)
	hashes := make([]ethcmn.Hash, len(signedTxs))
	for i, tx := range signedTxs {
		hashes[i] = tx.Hash()
	}
	return hashes, nil
}
func (m *MockClient) CodeAt(ctx context.Context, contract ethcmn.Address, blockNumber *big.Int) ([]byte, error) {
	return []byte{0x60, 0x80}, nil
}
func (m *MockClient) ChainID(ctx context.Context) (*big.Int, error) {
	return m.chainID, nil
}

func TestNewTxParamZeroGasPriceIsHonored(t *testing.T) {
	addr := ethcmn.HexToAddress("0x1234567890abcdef1234567890abcdef12345678")
	param := NewTxParam(&addr, nil, 100000, big.NewInt(0), []byte{0x01})
	if param.gasPrice == nil || param.gasPrice.Cmp(big.NewInt(0)) != 0 {
		t.Fatal("gasPrice should be 0")
	}
	gasPrice := defaultGasPrice
	if param.gasPrice != nil {
		gasPrice = param.gasPrice
	}
	if gasPrice.Cmp(big.NewInt(0)) != 0 {
		t.Fatalf("expected gasPrice=0 honored, got %s", gasPrice.String())
	}
}

func TestNewTxParamNilGasPriceDefaultsTo100Gwei(t *testing.T) {
	addr := ethcmn.HexToAddress("0x1234567890abcdef1234567890abcdef12345678")
	param := NewTxParam(&addr, nil, 100000, nil, nil)
	gasPrice := defaultGasPrice
	if param.gasPrice != nil {
		gasPrice = param.gasPrice
	}
	if gasPrice.Cmp(big.NewInt(100000000000)) != 0 {
		t.Fatalf("nil gasPrice should default to 100Gwei, got %s", gasPrice.String())
	}
}

func TestNewTxParamNonZeroGasPriceIsHonored(t *testing.T) {
	addr := ethcmn.HexToAddress("0x1234567890abcdef1234567890abcdef12345678")
	custom := big.NewInt(50000000000)
	param := NewTxParam(&addr, nil, 100000, custom, nil)
	gasPrice := defaultGasPrice
	if param.gasPrice != nil {
		gasPrice = param.gasPrice
	}
	if gasPrice.Cmp(custom) != 0 {
		t.Fatalf("expected gasPrice=%s, got %s", custom.String(), gasPrice.String())
	}
}

func TestMockClientSatisfiesInterface(t *testing.T) {
	mock := NewMockClient(195)
	var cli Client = mock
	_ = cli
	chainID, err := mock.ChainID(context.Background())
	if err != nil {
		t.Fatalf("ChainID failed: %v", err)
	}
	if chainID.Int64() != 195 {
		t.Fatalf("expected chain ID 195, got %d", chainID.Int64())
	}
}
