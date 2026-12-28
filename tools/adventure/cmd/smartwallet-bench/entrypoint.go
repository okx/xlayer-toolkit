package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"math/big"
	"os"
)

// Public one-time deployment transaction from Arachnid/deterministic-deployment-proxy.
const factoryTransaction = "0xf8a58085174876e800830186a08080b853604580600e600039806000f350fe7fffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffe03601600081602082378035828234f58015156039578182fd5b8082525050506014600cf31ba02222222222222222222222222222222222222222222222222222222222222222a02222222222222222222222222222222222222222222222222222222222222222"

var entryPointCodeHash = common.HexToHash("0x8db5ff695839d655407cc8490bb7a5d82337a86a6b39c3f0258aa6c3b582fc58")

var proxy = common.HexToAddress("0x4e59b44847b379578588920ca78fbf26c0b4956c")

func deployEntryPoint(ctx context.Context, ec *ethclient.Client, o options) error {
	code, e := ec.CodeAt(ctx, entryPoint, nil)
	if e != nil {
		return e
	}
	if len(code) > 0 {
		if crypto.Keccak256Hash(code) != entryPointCodeHash {
			return errors.New("unexpected EntryPoint runtime code")
		}
		fmt.Println("EntryPoint already exists", entryPoint)
		return nil
	}
	b, e := os.ReadFile("../smartwallet-bench/contracts/entrypoint-v0.7.json")
	if e != nil {
		return e
	}
	var artifact struct{ Bytecode, Salt string }
	if e = json.Unmarshal(b, &artifact); e != nil {
		return e
	}
	init := common.FromHex(artifact.Bytecode)
	salt := common.HexToHash(artifact.Salt)
	if crypto.CreateAddress2(proxy, salt, crypto.Keccak256(init)) != entryPoint {
		return errors.New("pinned artifact does not derive the canonical EntryPoint")
	}
	key, e := readFunding(o.config)
	if e != nil {
		return e
	}
	from := crypto.PubkeyToAddress(key.PublicKey)
	send := func(to common.Address, value *big.Int, data []byte, gas uint64) error {
		nonce, e := ec.PendingNonceAt(ctx, from)
		if e != nil {
			return e
		}
		price, e := ec.SuggestGasPrice(ctx)
		if e != nil {
			return e
		}
		tx, e := types.SignNewTx(key, types.NewEIP155Signer(big.NewInt(195)), &types.LegacyTx{Nonce: nonce, GasPrice: price, Gas: gas, To: &to, Value: value, Data: data})
		if e != nil {
			return e
		}
		if e = ec.SendTransaction(ctx, tx); e != nil {
			return e
		}
		r, e := bind.WaitMined(ctx, ec, tx)
		if e != nil {
			return e
		}
		if r.Status != 1 {
			return errors.New("deployment transaction reverted")
		}
		return nil
	}
	code, e = ec.CodeAt(ctx, proxy, nil)
	if e != nil {
		return e
	}
	if len(code) == 0 {
		var tx types.Transaction
		if e = tx.UnmarshalBinary(common.FromHex(factoryTransaction)); e != nil {
			return e
		}
		sender, e := types.Sender(types.HomesteadSigner{}, &tx)
		if e != nil {
			return e
		}
		if sender != common.HexToAddress("0x3fab184622dc19b6109349b94811493bf2a45362") {
			return errors.New("unexpected bootstrap sender")
		}
		balance, e := ec.BalanceAt(ctx, sender, nil)
		if e != nil {
			return e
		}
		needed := new(big.Int).Mul(tx.GasPrice(), new(big.Int).SetUint64(tx.Gas()))
		needed.Sub(needed, balance)
		if needed.Sign() > 0 {
			if e = send(sender, needed, nil, 21000); e != nil {
				return e
			}
		}
		if e = ec.SendTransaction(ctx, &tx); e != nil {
			return e
		}
		r, e := bind.WaitMined(ctx, ec, &tx)
		if e != nil {
			return e
		}
		if r.Status != 1 {
			return errors.New("factory bootstrap reverted")
		}
	}
	if e = send(proxy, new(big.Int), append(salt.Bytes(), init...), 6000000); e != nil {
		return e
	}
	code, e = ec.CodeAt(ctx, entryPoint, nil)
	if e != nil {
		return e
	}
	if len(code) == 0 || crypto.Keccak256Hash(code) != entryPointCodeHash {
		return errors.New("EntryPoint deployment runtime does not match the pinned v0.7 code")
	}
	fmt.Println("EntryPoint v0.7 deployed", entryPoint, "codeHash", crypto.Keccak256Hash(code))
	return nil
}
