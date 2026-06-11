package bench

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcmn "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/okx/adventure/utils"
)

const (
	GaslessProxyAddr   = "0x70CA900387FCD29C2A71d511F10E5c961dc9363F"
	GaslessTestnetAddr = "0x19787404b0c70021b4752028f7e3a92313885B27"
	DefaultSpender     = "0x203B9aD06aeb929427E233587F0020661dd23B11"
	DeadAddr           = "0x000000000000000000000000000000000000dEaD"

	GaslessOwnerKey    = "a267530f49f8280200edf313ee7af6b827f2a8bce2897751d06a843f644967b1"
	GaslessRegGasLimit = uint64(1000000)
	BenchGasLimit      = uint64(100000)
	DevnetChainID      = 195
)

const GaslessWhitelistABI = `[
	{"inputs":[{"internalType":"bool","name":"enabled","type":"bool"}],"name":"setGaslessEnabled","outputs":[],"stateMutability":"nonpayable","type":"function"},
	{"inputs":[{"internalType":"address","name":"token","type":"address"},{"internalType":"bool","name":"enabled","type":"bool"},{"internalType":"uint256","name":"gasLimit","type":"uint256"}],"name":"setGaslessTransferToken","outputs":[],"stateMutability":"nonpayable","type":"function"},
	{"inputs":[{"internalType":"address","name":"token","type":"address"},{"internalType":"address","name":"spender","type":"address"},{"internalType":"bool","name":"enabled","type":"bool"},{"internalType":"uint256","name":"gasLimit","type":"uint256"}],"name":"setApproveSpender","outputs":[],"stateMutability":"nonpayable","type":"function"}
]`

func GaslessInit(configPath string) error {
	if err := loadConfig(configPath); err != nil {
		return err
	}
	rpcURL := utils.TransferCfg.Rpc[0]
	accountsFile, err := GetConfigFilePath(utils.TransferCfg.Accounts)
	if err != nil {
		return fmt.Errorf("failed to get accounts file path: %v", err)
	}
	if utils.TransferCfg.SenderPrivateKey == "" {
		return errors.New("senderPrivateKey must be set in config file")
	}
	pkHex := strings.TrimPrefix(utils.TransferCfg.SenderPrivateKey, "0x")
	privateKey, err := crypto.HexToECDSA(pkHex)
	if err != nil {
		return fmt.Errorf("failed to parse private key: %v", err)
	}
	addresses := utils.ReadDataFromFile(accountsFile)
	hexAddrs := make([]ethcmn.Address, len(addresses))
	if !strings.HasPrefix(addresses[0], "0x") {
		for i, addr := range addresses {
			addrHex := strings.TrimPrefix(addr, "0x")
			privKey, err := crypto.HexToECDSA(addrHex)
			if err != nil {
				break
			}
			hexAddrs[i] = utils.GetEthAddressFromPK(privKey)
		}
	} else {
		for i, addr := range addresses {
			hexAddrs[i] = ethcmn.HexToAddress(addr)
		}
	}
	cli := utils.NewClient(rpcURL)

	nonce, err := cli.QueryNonce(utils.GetEthAddressFromPK(privateKey).String())
	if err != nil {
		return fmt.Errorf("failed to query nonce: %v", err)
	}
	bterc20Addr, err := deployBTERC20(cli, privateKey, nonce)
	if err != nil {
		return fmt.Errorf("failed to deploy BatchTransfer for ERC20: %v", err)
	}
	time.Sleep(time.Second * 5)

	nonce, err = cli.QueryNonce(utils.GetEthAddressFromPK(privateKey).String())
	if err != nil {
		return fmt.Errorf("failed to query nonce: %v", err)
	}
	erc20Addr, err := deployERC20(cli, privateKey, nonce)
	if err != nil {
		return fmt.Errorf("failed to deploy ERC20: %v", err)
	}
	time.Sleep(time.Second * 5)

	nonce, err = cli.QueryNonce(utils.GetEthAddressFromPK(privateKey).String())
	if err != nil {
		return fmt.Errorf("failed to query nonce: %v", err)
	}
	if err = sendApprove(cli, privateKey, nonce, erc20Addr, TotalSupplyAmount, bterc20Addr); err != nil {
		return fmt.Errorf("failed to approve ERC20: %v", err)
	}
	time.Sleep(time.Second * 5)

	nonce, err = cli.QueryNonce(utils.GetEthAddressFromPK(privateKey).String())
	if err != nil {
		return fmt.Errorf("failed to query nonce: %v", err)
	}
	accBalance := TotalSupplyAmount.Int64() / int64(len(hexAddrs))
	if err := transferERC20(cli, privateKey, nonce, bterc20Addr, erc20Addr, big.NewInt(accBalance), hexAddrs); err != nil {
		return fmt.Errorf("failed to transfer ERC20: %v", err)
	}
	time.Sleep(time.Second * 5)

	chainID, err := cli.ChainID(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get chain ID: %v", err)
	}
	if chainID.Int64() == DevnetChainID {
		spender := DefaultSpender
		if utils.TransferCfg.ApproveSpender != "" {
			spender = utils.TransferCfg.ApproveSpender
		}
		if err := registerGaslessWhitelist(cli, erc20Addr, ethcmn.HexToAddress(spender)); err != nil {
			return fmt.Errorf("failed to register gasless whitelist: %v", err)
		}
	} else {
		log.Printf("Chain ID %d != %d (devnet), skipping whitelist registration\n", chainID.Int64(), DevnetChainID)
	}
	log.Printf("✅ Finish! ERC20 Address: %s\n", erc20Addr)
	return nil
}

func GaslessBench(configPath, contractAddr, scenario string) error {
	if configPath == "" {
		return errors.New("configPath must not be empty")
	}
	if contractAddr == "" {
		return errors.New("contract address must not be empty")
	}
	if err := loadConfig(configPath); err != nil {
		return err
	}
	to := ethcmn.HexToAddress(contractAddr)
	gasPrice := big.NewInt(0)
	txData := packGaslessScenario(scenario)
	eParam := utils.NewTxParam(&to, nil, BenchGasLimit, gasPrice, txData)
	utils.RunTxs(func(_ ethcmn.Address) []utils.TxParam {
		return []utils.TxParam{eParam}
	})
	return nil
}

func packGaslessScenario(scenario string) []byte {
	erc20ABI, err := abi.JSON(strings.NewReader(ERC20ABI))
	if err != nil {
		log.Printf("Failed to parse ERC20 ABI: %v\n", err)
		os.Exit(1)
	}
	switch scenario {
	case "approve":
		data, err := erc20ABI.Pack("approve", ethcmn.HexToAddress(DefaultSpender), big.NewInt(0))
		if err != nil {
			log.Printf("Failed to pack approve: %v\n", err)
			os.Exit(1)
		}
		return data
	default:
		data, err := erc20ABI.Pack("transfer", ethcmn.HexToAddress(DeadAddr), big.NewInt(0))
		if err != nil {
			log.Printf("Failed to pack transfer: %v\n", err)
			os.Exit(1)
		}
		return data
	}
}

func registerGaslessWhitelist(cli utils.Client, tokenAddr ethcmn.Address, spender ethcmn.Address) error {
	ownerKey, err := crypto.HexToECDSA(GaslessOwnerKey)
	if err != nil {
		return fmt.Errorf("failed to parse gasless owner key: %v", err)
	}
	proxyAddr := ethcmn.HexToAddress(GaslessProxyAddr)
	gasPrice := utils.ParseGasPriceToBigInt(utils.TransferCfg.GasPriceGwei, 9)
	whitelistABI, err := abi.JSON(strings.NewReader(GaslessWhitelistABI))
	if err != nil {
		return fmt.Errorf("failed to parse whitelist ABI: %v", err)
	}
	ownerAddr := utils.GetEthAddressFromPK(ownerKey)
	nonce, err := cli.QueryNonce(ownerAddr.String())
	if err != nil {
		return fmt.Errorf("failed to query owner nonce: %v", err)
	}

	data, err := whitelistABI.Pack("setGaslessEnabled", true)
	if err != nil {
		return err
	}
	txHash, err := cli.SendEthereumTx(ownerKey, nonce, proxyAddr, nil, GaslessRegGasLimit, gasPrice, data)
	if err != nil {
		return fmt.Errorf("setGaslessEnabled failed: %v", err)
	}
	log.Printf("setGaslessEnabled(true): txhash=%s\n", txHash)
	time.Sleep(time.Second * 3)

	nonce++
	data, err = whitelistABI.Pack("setGaslessTransferToken", tokenAddr, true, big.NewInt(1000000))
	if err != nil {
		return err
	}
	txHash, err = cli.SendEthereumTx(ownerKey, nonce, proxyAddr, nil, GaslessRegGasLimit, gasPrice, data)
	if err != nil {
		return fmt.Errorf("setGaslessTransferToken failed: %v", err)
	}
	log.Printf("setGaslessTransferToken(%s, true, 1000000): txhash=%s\n", tokenAddr, txHash)
	time.Sleep(time.Second * 3)

	nonce++
	data, err = whitelistABI.Pack("setApproveSpender", tokenAddr, spender, true, big.NewInt(1000000))
	if err != nil {
		return err
	}
	txHash, err = cli.SendEthereumTx(ownerKey, nonce, proxyAddr, nil, GaslessRegGasLimit, gasPrice, data)
	if err != nil {
		return fmt.Errorf("setApproveSpender failed: %v", err)
	}
	log.Printf("setApproveSpender(%s, %s, true, 1000000): txhash=%s\n", tokenAddr, spender, txHash)
	return nil
}
