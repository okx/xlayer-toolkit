package bench

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcmn "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/okx/adventure/utils"
)

// Post-quantum signature precompile benchmark.
//
// Every bench tx is an ordinary EOA tx to the PQAccount contract (simulator/src/PQAccount.sol),
// which verifies a pre-signed ML-DSA-65 / SLH-DSA-SHA2-128s signature through the XLayer precompile
// and bumps a counter. Signatures come from testdata/pq-vectors-<scheme>.json, produced by
// `adventure pq-vectors` (`make pq-vectors`, see pqvectors.go), so the bench itself only replays them.

const (
	// SchemeMLDSA selects the ML-DSA-65 precompile.
	SchemeMLDSA = "ml-dsa"
	// SchemeSLHDSA selects the SLH-DSA-SHA2-128s precompile.
	SchemeSLHDSA = "slh-dsa"

	pqAccountArtifacts = "testdata/artifacts/pqaccount.json"
	pqVectorsPattern   = "testdata/pq-vectors-%s.json"
)

var (
	mlDSAPrecompile  = ethcmn.HexToAddress("0x786c617965720000000000000000000000000100")
	slhDSAPrecompile = ethcmn.HexToAddress("0x786c617965720000000000000000000000000101")
)

// pqSizes are the exact byte lengths each precompile expects.
type pqSizes struct{ pk, sig int }

var pqSchemeSizes = map[string]pqSizes{
	SchemeMLDSA:  {pk: 1952, sig: 3309},
	SchemeSLHDSA: {pk: 32, sig: 7856},
}

type pqVectorJSON struct {
	PK     string `json:"pk"`
	Digest string `json:"digest"`
	Sig    string `json:"sig"`
}

type pqVectorFile struct {
	Scheme  string         `json:"scheme"`
	Vectors []pqVectorJSON `json:"vectors"`
}

type pqVector struct {
	pk, digest, sig []byte
}

// pqArtifact is what precompile-init leaves behind for the bench.
type pqArtifact struct {
	PQAccount string `json:"pqaccount"`
	Scheme    string `json:"scheme"`
	Keys      int    `json:"keys"`
	GasLimit  uint64 `json:"gasLimit"`
}

func resolveScheme(flagValue string) (string, error) {
	scheme := flagValue
	if scheme == "" {
		scheme = utils.TransferCfg.PrecompileParams.Scheme
	}
	if _, ok := pqSchemeSizes[scheme]; !ok {
		return "", fmt.Errorf("scheme must be %q or %q (set --scheme or precompileParams.scheme), got %q",
			SchemeMLDSA, SchemeSLHDSA, scheme)
	}
	return scheme, nil
}

func precompileAddress(scheme string) ethcmn.Address {
	if scheme == SchemeMLDSA {
		return mlDSAPrecompile
	}
	return slhDSAPrecompile
}

func executeMethod(scheme string) string {
	if scheme == SchemeMLDSA {
		return "executeMlDsa"
	}
	return "executeSlhDsa"
}

// precompileInput lays out the precompile input exactly as the chain expects it:
// ML-DSA-65 is `pk ++ sig ++ msg`, SLH-DSA-SHA2-128s is `pk ++ msg ++ sig`.
func precompileInput(scheme string, v pqVector) []byte {
	if scheme == SchemeMLDSA {
		return bytes.Join([][]byte{v.pk, v.sig, v.digest}, nil)
	}
	return bytes.Join([][]byte{v.pk, v.digest, v.sig}, nil)
}

func decodeHex(s string) ([]byte, error) {
	return hex.DecodeString(strings.TrimPrefix(s, "0x"))
}

// loadPQVectors reads and size-checks the vectors for a scheme.
func loadPQVectors(scheme string) ([]pqVector, error) {
	path := fmt.Sprintf(pqVectorsPattern, scheme)
	bs, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s (generate it with `make pq-vectors PRECOMPILE_SCHEME=%s`): %w", path, scheme, err)
	}
	var file pqVectorFile
	if err := json.Unmarshal(bs, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if file.Scheme != scheme {
		return nil, fmt.Errorf("%s holds %q vectors, expected %q", path, file.Scheme, scheme)
	}
	if len(file.Vectors) == 0 {
		return nil, fmt.Errorf("%s has no vectors", path)
	}
	sizes := pqSchemeSizes[scheme]
	vectors := make([]pqVector, len(file.Vectors))
	for i, raw := range file.Vectors {
		var v pqVector
		var errs [3]error
		v.pk, errs[0] = decodeHex(raw.PK)
		v.digest, errs[1] = decodeHex(raw.Digest)
		v.sig, errs[2] = decodeHex(raw.Sig)
		for _, e := range errs {
			if e != nil {
				return nil, fmt.Errorf("%s vector %d: %w", path, i, e)
			}
		}
		if len(v.pk) != sizes.pk || len(v.sig) != sizes.sig || len(v.digest) != 32 {
			return nil, fmt.Errorf("%s vector %d has wrong sizes: pk=%d sig=%d digest=%d (want %d/%d/32)",
				path, i, len(v.pk), len(v.sig), len(v.digest), sizes.pk, sizes.sig)
		}
		vectors[i] = v
	}
	return vectors, nil
}

// tamper returns a copy of v whose signature no longer verifies.
func tamper(v pqVector) pqVector {
	sig := append([]byte(nil), v.sig...)
	sig[len(sig)/2] ^= 0xff
	return pqVector{pk: v.pk, digest: v.digest, sig: sig}
}

func packExecute(pqABI abi.ABI, scheme string, id int, v pqVector) ([]byte, error) {
	var digest [32]byte
	copy(digest[:], v.digest)
	return pqABI.Pack(executeMethod(scheme), big.NewInt(int64(id)), digest, v.sig)
}

// preflight proves the precompile is live and behaves before any money or time is spent: a valid
// vector must return a 1 word and a tampered one a 0 word. A missing precompile returns empty data.
func preflight(ec *ethclient.Client, scheme string, v pqVector) error {
	addr := precompileAddress(scheme)
	call := func(input []byte) ([]byte, error) {
		return ec.CallContract(context.Background(), ethereum.CallMsg{To: &addr, Gas: 5_000_000, Data: input}, nil)
	}

	out, err := call(precompileInput(scheme, v))
	if err != nil {
		return fmt.Errorf("precompile call to %s failed: %w", addr, err)
	}
	if len(out) != 32 {
		chainID, _ := ec.ChainID(context.Background())
		return fmt.Errorf("no %s precompile at %s (returned %d bytes, chain id %v): the XLayer precompiles only "+
			"exist on XLayer chain ids (195 devnet) and on a node built with them", scheme, addr, len(out), chainID)
	}
	if out[31] != 1 {
		return fmt.Errorf("%s precompile rejected a valid signature (returned %x): vectors and chain disagree", scheme, out)
	}

	out, err = call(precompileInput(scheme, tamper(v)))
	if err != nil {
		return fmt.Errorf("precompile call with a tampered signature failed: %w", err)
	}
	if len(out) != 32 || out[31] != 0 {
		return fmt.Errorf("%s precompile accepted a tampered signature (returned %x)", scheme, out)
	}
	return nil
}

func senderKey() (*ecdsa.PrivateKey, error) {
	if utils.TransferCfg.SenderPrivateKey == "" {
		return nil, errors.New("senderPrivateKey must be set in config file")
	}
	key, err := crypto.HexToECDSA(strings.TrimPrefix(utils.TransferCfg.SenderPrivateKey, "0x"))
	if err != nil {
		return nil, fmt.Errorf("parse senderPrivateKey: %w", err)
	}
	return key, nil
}

func waitReceipt(ec *ethclient.Client, hash ethcmn.Hash) error {
	for i := 0; i < 60; i++ {
		receipt, err := ec.TransactionReceipt(context.Background(), hash)
		if err == nil {
			if receipt.Status != 1 {
				return fmt.Errorf("tx %s reverted", hash)
			}
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("timed out waiting for tx %s", hash)
}

// PrecompileInit checks the precompile, funds the bench accounts, deploys PQAccount and registers
// one PQ public key per vector.
func PrecompileInit(amountStr, configPath, schemeFlag string) error {
	if err := loadConfig(configPath); err != nil {
		return err
	}
	scheme, err := resolveScheme(schemeFlag)
	if err != nil {
		return err
	}
	vectors, err := loadPQVectors(scheme)
	if err != nil {
		return err
	}
	key, err := senderKey()
	if err != nil {
		return err
	}
	rpcURL := utils.TransferCfg.Rpc[0]
	ec, err := ethclient.Dial(rpcURL)
	if err != nil {
		return fmt.Errorf("dial %s: %w", rpcURL, err)
	}
	defer ec.Close()

	if err := preflight(ec, scheme, vectors[0]); err != nil {
		return err
	}
	log.Printf("✅ %s precompile at %s is live (valid signature accepted, tampered rejected)\n", scheme, precompileAddress(scheme))

	// Fund the bench accounts with native gas.
	if err := NativeInit(amountStr, configPath); err != nil {
		return fmt.Errorf("fund accounts: %w", err)
	}
	if err := loadConfig(configPath); err != nil {
		return err
	}

	cli := utils.NewClient(rpcURL)
	sender := utils.GetEthAddressFromPK(key)
	gasPrice := utils.ParseGasPriceToBigInt(utils.TransferCfg.GasPriceGwei, 9)
	pqABI, err := abi.JSON(strings.NewReader(PQAccountABI))
	if err != nil {
		return err
	}

	nonce, err := cli.QueryNonce(sender.String())
	if err != nil {
		return fmt.Errorf("query nonce: %w", err)
	}
	pq, err := deployContract(cli, key, nonce, "PQAccount", 1_000_000, PQAccountByteCodeBinHex)
	if err != nil {
		return fmt.Errorf("deploy PQAccount: %w", err)
	}

	// Register one key per vector. Sizes are identical, so one estimate covers every register tx.
	registerData := func(id int) []byte {
		data, packErr := pqABI.Pack("register", big.NewInt(int64(id)), vectors[id].pk)
		if packErr != nil {
			panic(packErr)
		}
		return data
	}
	regGas, err := ec.EstimateGas(context.Background(), ethereum.CallMsg{From: sender, To: &pq, Data: registerData(0)})
	if err != nil {
		return fmt.Errorf("estimate register gas: %w", err)
	}
	regGas = regGas * 12 / 10

	nonce, err = cli.QueryNonce(sender.String())
	if err != nil {
		return fmt.Errorf("query nonce: %w", err)
	}
	var last ethcmn.Hash
	for id := range vectors {
		last, err = cli.SendEthereumTx(key, nonce+uint64(id), pq, big.NewInt(0), regGas, gasPrice, registerData(id))
		if err != nil {
			return fmt.Errorf("register key %d: %w", id, err)
		}
	}
	if err := waitReceipt(ec, last); err != nil {
		return fmt.Errorf("register keys: %w", err)
	}
	for id := range vectors {
		stored, callErr := callPQ(ec, pqABI, pq, "pubkeys", big.NewInt(int64(id)))
		if callErr != nil {
			return callErr
		}
		if !bytes.Equal(stored[0].([]byte), vectors[id].pk) {
			return fmt.Errorf("key %d was not registered correctly", id)
		}
	}
	log.Printf("✅ registered %d %s keys on PQAccount %s\n", len(vectors), scheme, pq)

	// Dry-run one verification to measure the real per-tx gas, then leave 20% headroom.
	data, err := packExecute(pqABI, scheme, 0, vectors[0])
	if err != nil {
		return err
	}
	execGas, err := ec.EstimateGas(context.Background(), ethereum.CallMsg{From: sender, To: &pq, Data: data})
	if err != nil {
		return fmt.Errorf("estimate %s gas (a valid vector must verify): %w", executeMethod(scheme), err)
	}
	art := pqArtifact{PQAccount: pq.Hex(), Scheme: scheme, Keys: len(vectors), GasLimit: execGas * 12 / 10}
	if err := utils.WriteJSONToFile(art, pqAccountArtifacts); err != nil {
		return fmt.Errorf("write artifact: %w", err)
	}
	log.Printf("✅ precompile init done: %s tx gas ≈ %d (limit %d), calldata %d bytes\n", scheme, execGas, art.GasLimit, len(data))
	return nil
}

func loadPQArtifact() (pqArtifact, error) {
	var art pqArtifact
	bs, err := os.ReadFile(pqAccountArtifacts)
	if err != nil {
		return art, fmt.Errorf("cannot read %s (run precompile-init first): %w", pqAccountArtifacts, err)
	}
	if err := json.Unmarshal(bs, &art); err != nil {
		return art, fmt.Errorf("parse %s: %w", pqAccountArtifacts, err)
	}
	return art, nil
}

// PrecompileBench sends PQAccount verification txs from all bench accounts until interrupted.
func PrecompileBench(configPath, schemeFlag string) error {
	if err := loadConfig(configPath); err != nil {
		return err
	}
	scheme, err := resolveScheme(schemeFlag)
	if err != nil {
		return err
	}
	art, err := loadPQArtifact()
	if err != nil {
		return err
	}
	if art.Scheme != scheme {
		return fmt.Errorf("PQAccount was initialised for %q but the bench asked for %q: re-run precompile-init", art.Scheme, scheme)
	}
	vectors, err := loadPQVectors(scheme)
	if err != nil {
		return err
	}
	if len(vectors) != art.Keys {
		return fmt.Errorf("vector file has %d keys but %d were registered: re-run precompile-init", len(vectors), art.Keys)
	}
	pqABI, err := abi.JSON(strings.NewReader(PQAccountABI))
	if err != nil {
		return err
	}

	ratio := utils.TransferCfg.PrecompileParams.InvalidRatio
	if ratio < 0 || ratio > 1 {
		return fmt.Errorf("precompileParams.invalidRatio must be within [0,1], got %v", ratio)
	}
	gasPrice := utils.ParseGasPriceToBigInt(utils.TransferCfg.GasPriceGwei, 9)
	to := ethcmn.HexToAddress(art.PQAccount)

	// One template per registered key. RunTxs hands templates to accounts round-robin, so the
	// accounts spread evenly over the keys, and the invalid fraction lands evenly too.
	templates := make([]utils.TxParam, 0, len(vectors))
	invalid, calldataLen := 0, 0
	for id, v := range vectors {
		if int(float64(id+1)*ratio) > int(float64(id)*ratio) {
			v = tamper(v)
			invalid++
		}
		data, packErr := packExecute(pqABI, scheme, id, v)
		if packErr != nil {
			return packErr
		}
		calldataLen = len(data)
		templates = append(templates, utils.NewTxParam(&to, nil, art.GasLimit, gasPrice, data))
	}
	log.Printf("🚀 %s precompile bench: PQAccount=%s keys=%d (%d tampered, those txs revert) gasLimit=%d calldata≈%dB\n",
		scheme, to, len(vectors), invalid, art.GasLimit, calldataLen)

	utils.RunTxs(func(_ ethcmn.Address) []utils.TxParam { return templates })
	return nil
}

func callPQ(ec *ethclient.Client, pqABI abi.ABI, pq ethcmn.Address, method string, args ...interface{}) ([]interface{}, error) {
	data, err := pqABI.Pack(method, args...)
	if err != nil {
		return nil, err
	}
	out, err := ec.CallContract(context.Background(), ethereum.CallMsg{To: &pq, Data: data}, nil)
	if err != nil {
		return nil, fmt.Errorf("call %s: %w", method, err)
	}
	return pqABI.Unpack(method, out)
}

// PrecompileStatus prints how many signatures PQAccount has verified successfully, per key.
func PrecompileStatus(configPath string) error {
	if err := loadConfig(configPath); err != nil {
		return err
	}
	art, err := loadPQArtifact()
	if err != nil {
		return err
	}
	ec, err := ethclient.Dial(utils.TransferCfg.Rpc[0])
	if err != nil {
		return err
	}
	defer ec.Close()
	pqABI, err := abi.JSON(strings.NewReader(PQAccountABI))
	if err != nil {
		return err
	}
	pq := ethcmn.HexToAddress(art.PQAccount)

	total := new(big.Int)
	for id := 0; id < art.Keys; id++ {
		out, err := callPQ(ec, pqABI, pq, "executed", big.NewInt(int64(id)))
		if err != nil {
			return err
		}
		n := out[0].(*big.Int)
		total.Add(total, n)
		fmt.Printf("key %2d: %s verified\n", id, n)
	}
	fmt.Printf("total %s verifications succeeded on-chain (%s, PQAccount %s)\n", total, art.Scheme, pq)
	return nil
}
