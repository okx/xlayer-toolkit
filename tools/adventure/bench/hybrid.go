package bench

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/big"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcmn "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/okx/adventure/utils"
)

const HybridFixedRecipient = "0x2ECF31eCe36ccaC2d3222A303b1409233ECBB225"

func HybridInit(amountStr, configPath string) error {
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
	nativeAddr, err := deployBTNative(cli, privateKey, nonce)
	if err != nil {
		return fmt.Errorf("failed to deploy BatchTransfer for Native Token: %v", err)
	}
	time.Sleep(time.Second * 5)

	amount, err := parseAmountWithETH(amountStr)
	if err != nil {
		return fmt.Errorf("failed to parse amount: %v", err)
	}
	nonce, err = cli.QueryNonce(utils.GetEthAddressFromPK(privateKey).String())
	if err != nil {
		return fmt.Errorf("failed to query nonce: %v", err)
	}
	if err := transfersNative(cli, privateKey, nonce, nativeAddr, amount, hexAddrs); err != nil {
		return fmt.Errorf("failed to transfer Native Token: %v", err)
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
	log.Printf("✅ Hybrid init completed! ERC20 Address: %s\n", erc20Addr)
	return nil
}

func HybridBench(configPath, contractAddr string) error {
	if configPath == "" {
		return errors.New("configPath must not be empty")
	}
	if err := loadConfig(configPath); err != nil {
		return err
	}
	tokenAddress := contractAddr
	if tokenAddress == "" {
		tokenAddress = utils.TransferCfg.TokenTransfer
	}
	if tokenAddress == "" {
		return errors.New("contract address must be provided via --contract flag or tokenTransfer config field")
	}
	tokenAddr := ethcmn.HexToAddress(tokenAddress)
	normalGasPrice := utils.ParseGasPriceToBigInt(utils.TransferCfg.GasPriceGwei, 9)

	erc20ABI, err := abi.JSON(strings.NewReader(ERC20ABI))
	if err != nil {
		return fmt.Errorf("failed to parse ERC20 ABI: %v", err)
	}
	gaslessData, err := erc20ABI.Pack("transfer", ethcmn.HexToAddress(DeadAddr), big.NewInt(0))
	if err != nil {
		return fmt.Errorf("failed to pack gasless transfer: %v", err)
	}
	normalData, err := erc20ABI.Pack("transfer", ethcmn.HexToAddress(HybridFixedRecipient), big.NewInt(1))
	if err != nil {
		return fmt.Errorf("failed to pack normal transfer: %v", err)
	}

	var counter uint64
	utils.RunTxs(func(_ ethcmn.Address) []utils.TxParam {
		c := atomic.AddUint64(&counter, 1)
		if c%2 == 1 {
			return []utils.TxParam{utils.NewTxParam(&tokenAddr, nil, BenchGasLimit, big.NewInt(0), gaslessData)}
		}
		return []utils.TxParam{utils.NewTxParam(&tokenAddr, nil, BenchGasLimit, normalGasPrice, normalData)}
	})
	return nil
}
