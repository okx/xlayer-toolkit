package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/okx/adventure/utils"
)

type mixedStep struct {
	Hash       common.Hash
	Nonce, Gas uint64
	Price      *big.Int
}
type fundingBatch struct {
	Addresses []common.Address
	Amount    *big.Int
}
type mixedManifest struct {
	MLOnly                                                bool       `json:",omitempty"`
	SkippedDistributor                                    *mixedStep `json:",omitempty"`
	TopUps                                                []fundingBatch
	Chain                                                 int
	Accounts                                              common.Hash
	Owner, ERC20, Manager, Router, LiquidityRouter, Token common.Address
	PoolID                                                common.Hash
	ML, SLH                                               pqArtifact
	Funding                                               string
	Keys                                                  int
	Reserved                                              *big.Int
	Steps                                                 map[string]mixedStep
	Ready                                                 bool
}

func (m *mixedManifest) load(w *stabilityWorkload) error {
	var addresses []byte
	for _, a := range w.accounts {
		addresses = append(addresses, a.address.Bytes()...)
	}
	digest := crypto.Keccak256Hash(addresses)
	data, e := os.ReadFile(mixedPath)
	if os.IsNotExist(e) {
		*m = mixedManifest{Chain: 1952, Accounts: digest, Steps: map[string]mixedStep{}, Reserved: new(big.Int)}
		return nil
	}
	if e != nil {
		return e
	}
	if json.Unmarshal(data, m) != nil || m.Chain != 1952 || m.Accounts != digest || m.Steps == nil || m.Reserved == nil {
		return errors.New("invalid deployment manifest or account selection changed")
	}
	return nil
}
func writeMixed(path string, v any) error {
	data, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), "mixed-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

type mixedInit struct {
	ctx                   context.Context
	ec                    *ethclient.Client
	owner                 *stabilityAccount
	price, limit, reserve *big.Int
	m                     mixedManifest
}

// Journal the signed hash before submission. Resume only the exact same transaction.
func (d *mixedInit) send(name string, to *common.Address, value *big.Int, data []byte) (common.Address, error) {
	var zero common.Address
	if value == nil {
		value = new(big.Int)
	}
	step, exists := d.m.Steps[name]
	if !exists {
		// A receipt can precede the latest state on the read replica.
		var minimum, nonce uint64
		for _, prev := range d.m.Steps {
			minimum = max(minimum, prev.Nonce+1)
		}
		for attempt := 0; ; attempt++ {
			latest, err := d.ec.NonceAt(d.ctx, d.owner.address, nil)
			if err != nil {
				return zero, err
			}
			pending, err := d.ec.PendingNonceAt(d.ctx, d.owner.address)
			if err != nil {
				return zero, err
			}
			if latest == pending && latest >= minimum {
				nonce = latest
				break
			}
			if attempt >= 15 || stabilitySleep(d.ctx, time.Second) != nil {
				return zero, fmt.Errorf("deployment nonce not ready: latest %d pending %d minimum %d", latest, pending, minimum)
			}
		}
		gas, e := d.ec.EstimateGas(d.ctx, ethereum.CallMsg{From: d.owner.address, To: to, Value: value, Data: data, GasPrice: d.price})
		if e != nil {
			return zero, fmt.Errorf("estimate %s: %w", name, e)
		}
		step = mixedStep{Nonce: nonce, Gas: gas + gas/5, Price: d.price}
	}
	if step.Price == nil {
		return zero, errors.New("invalid deployment journal")
	}
	tx, e := types.SignNewTx(d.owner.key, types.NewLondonSigner(big.NewInt(1952)), &types.LegacyTx{Nonce: step.Nonce, To: to, Value: value, Gas: step.Gas, GasPrice: step.Price, Data: data})
	if e != nil {
		return zero, e
	}
	return d.confirm(name, step, tx, exists)
}
func (d *mixedInit) confirm(name string, step mixedStep, tx *types.Transaction, exists bool) (common.Address, error) {
	var zero common.Address
	to := tx.To()
	if exists && tx.Hash() != step.Hash {
		return zero, fmt.Errorf("deployment inputs changed for %s", name)
	}
	if !exists {
		d.m.Reserved.Add(d.m.Reserved, tx.Cost()).Add(d.m.Reserved, d.reserve)
		if d.m.Reserved.Cmp(d.limit) > 0 {
			return zero, fmt.Errorf("initLimit exceeded before %s", name)
		}
		fmt.Printf("Provisioning step %s\n", name)
		step.Hash = tx.Hash()
		d.m.Steps[name] = step
		if e := writeMixed(mixedPath, d.m); e != nil {
			return zero, e
		}
	}
	ctx, cancel := context.WithTimeout(d.ctx, 2*time.Minute)
	defer cancel()
	sent := false
	for {
		receipt, e := d.ec.TransactionReceipt(ctx, step.Hash)
		if e == nil {
			if receipt.Status != 1 || receipt.TxHash != step.Hash {
				return zero, fmt.Errorf("failed deployment step %s (%s)", name, step.Hash)
			}
			if to == nil {
				expected := crypto.CreateAddress(d.owner.address, step.Nonce)
				code, e := d.ec.CodeAt(ctx, expected, nil)
				if receipt.ContractAddress != expected {
					return zero, fmt.Errorf("unexpected contract address for %s", name)
				}
				if e != nil {
					return zero, e
				}
				if len(code) == 0 && stabilitySleep(ctx, time.Second) == nil {
					continue
				}
				if len(code) == 0 {
					return zero, fmt.Errorf("invalid deployment %s", name)
				}
				return expected, nil
			}
			return *to, nil
		}
		if !errors.Is(e, ethereum.NotFound) {
			return zero, e
		}
		if !sent {
			_, _, lookup := d.ec.TransactionByHash(ctx, step.Hash)
			if errors.Is(lookup, ethereum.NotFound) {
				if e = d.ec.SendTransaction(ctx, tx); e != nil {
					return zero, fmt.Errorf("submission uncertain for %s (%s)", name, step.Hash)
				}
			} else if lookup != nil {
				return zero, lookup
			}
			sent = true
		}
		if stabilitySleep(ctx, time.Second) != nil {
			return zero, fmt.Errorf("unresolved step %s (%s)", name, step.Hash)
		}
	}
}
func (d *mixedInit) call(name string, to common.Address, a abi.ABI, method string, value *big.Int, args ...any) error {
	data, e := packUniCall(a, method, args...)
	if e != nil {
		return e
	}
	_, e = d.send(name, &to, value, data)
	return e
}
func (d *mixedInit) uni(name string, arg common.Address) (common.Address, abi.ABI, error) {
	artifact, a, e := loadUniArtifact(name)
	if e != nil {
		return common.Address{}, a, e
	}
	data, e := a.Pack("", arg)
	if e != nil {
		return common.Address{}, a, e
	}
	addr, e := d.send(name, nil, nil, append(common.FromHex(artifact.Bytecode), data...))
	return addr, a, e
}
func (d *mixedInit) pool(accounts []common.Address) error {
	manager, ma, e := d.uni("PoolManager", d.owner.address)
	if e != nil {
		return e
	}
	liquidity, la, e := d.uni("PoolModifyLiquidityTest", manager)
	if e != nil {
		return e
	}
	router, _, e := d.uni("PoolSwapTest", manager)
	if e != nil {
		return e
	}
	token, ta, e := d.uni("AdventureToken", d.owner.address)
	if e != nil {
		return e
	}
	key := newUniPoolKey(token)
	if e = d.call("approve-liquidity", token, ta, "approve", nil, liquidity, uniMaxUint256); e != nil {
		return e
	}
	if e = d.call("pool", manager, ma, "initialize", nil, key, new(big.Int).Lsh(big.NewInt(1), 96)); e != nil {
		return e
	}
	params := uniModifyLiquidityParams{TickLower: big.NewInt(uniPoolTickLower), TickUpper: big.NewInt(uniPoolTickUpper), LiquidityDelta: uniLiquidityDelta}
	if e = d.call("liquidity", liquidity, la, uniModifyLiquiditySig, uniLiquidityValue, key, params, []byte{}); e != nil {
		return e
	}
	for i := 0; i < len(accounts); i += uniAccountBatchSize {
		batch := accounts[i:min(i+uniAccountBatchSize, len(accounts))]
		if e = d.call(fmt.Sprintf("amm-%d", i), token, ta, "initializeAccounts", nil, batch, router, uniTokenAmountPerAccount); e != nil {
			return e
		}
	}
	d.m.Manager, d.m.LiquidityRouter, d.m.Router, d.m.Token = manager, liquidity, router, token
	d.m.PoolID, e = uniPoolID(ma, key)
	return e
}

// Freeze the original deficits in the journal, so a resume never computes a second top-up.
func (d *mixedInit) planFunding(accounts []common.Address, target *big.Int) error {
	groups := map[string]int{}
	for i := 0; i < len(accounts); i += 100 {
		addresses := accounts[i:min(i+100, len(accounts))]
		amounts := make([]hexutil.Big, len(addresses))
		batch := make([]rpc.BatchElem, len(addresses))
		for j, a := range addresses {
			batch[j] = rpc.BatchElem{Method: "eth_getBalance", Args: []any{a, "latest"}, Result: &amounts[j]}
		}
		if e := readStabilityBatch(d.ctx, d.ec.Client(), batch, true); e != nil {
			return e
		}
		for j, b := range batch {
			if b.Error != nil {
				return b.Error
			}
			diff := new(big.Int).Sub(target, (*big.Int)(&amounts[j]))
			if diff.Sign() <= 0 {
				continue
			}
			idx, ok := groups[diff.String()]
			if !ok || len(d.m.TopUps[idx].Addresses) >= uniAccountBatchSize {
				idx = len(d.m.TopUps)
				groups[diff.String()] = idx
				d.m.TopUps = append(d.m.TopUps, fundingBatch{Amount: diff})
			}
			g := &d.m.TopUps[idx]
			g.Addresses = append(g.Addresses, addresses[j])
		}
	}
	return nil
}
func (d *mixedInit) fund(accounts []common.Address) error {
	if len(d.m.TopUps) > 0 {
		native, e := d.send("native", nil, nil, common.FromHex(BatchTransferNativeHex))
		if e != nil {
			return e
		}
		na, e := abi.JSON(strings.NewReader(BatchTransferNativeABI))
		if e != nil {
			return e
		}
		for i, g := range d.m.TopUps {
			value := new(big.Int).Mul(g.Amount, big.NewInt(int64(len(g.Addresses))))
			if e = d.call(fmt.Sprintf("fund-%d", i), native, na, "transfers", value, g.Addresses, g.Amount); e != nil {
				return e
			}
		}
	}
	if d.m.MLOnly {
		return nil
	}
	distributor, e := d.send("distributor", nil, nil, common.FromHex(BatchTransferHex))
	if e != nil {
		return e
	}
	token, e := d.send("erc20", nil, nil, common.FromHex(ERC20Hex))
	if e != nil {
		return e
	}
	d.m.ERC20 = token
	ta, e := abi.JSON(strings.NewReader(ERC20ABI))
	if e != nil {
		return e
	}
	ba, e := abi.JSON(strings.NewReader(BatchTransferABI))
	if e != nil {
		return e
	}
	if e = d.call("approve-distributor", token, ta, "approve", nil, distributor, TotalSupplyAmount); e != nil {
		return e
	}
	per := new(big.Int).Div(TotalSupplyAmount, big.NewInt(int64(len(accounts))))
	for i := 0; i < len(accounts); i += uniAccountBatchSize {
		batch := accounts[i:min(i+uniAccountBatchSize, len(accounts))]
		if e = d.call(fmt.Sprintf("erc20-%d", i), distributor, ba, "batchTransferERC20", nil, batch, token, per); e != nil {
			return e
		}
	}
	return nil
}

func (d *mixedInit) pq(scheme string, vectors []pqVector, art *pqArtifact) error {
	a, e := abi.JSON(strings.NewReader(PQAccountABI))
	if e != nil {
		return e
	}
	addr, e := d.send(scheme, nil, nil, common.FromHex(PQAccountByteCodeBinHex))
	if e != nil {
		return e
	}
	for id, v := range vectors {
		if e = d.call(fmt.Sprintf("%s-%d", scheme, id), addr, a, "register", nil, big.NewInt(int64(id)), v.pk); e != nil {
			return e
		}
	}
	data, e := packExecute(a, scheme, 0, vectors[0])
	if e != nil {
		return e
	}
	gas, e := d.ec.EstimateGas(d.ctx, ethereum.CallMsg{From: d.owner.address, To: &addr, Data: data})
	if e != nil {
		return e
	}
	*art = pqArtifact{Format: pqCalldataFormat, PQAccount: addr.Hex(), Scheme: scheme, Keys: len(vectors), GasLimit: gas * 12 / 10}
	return nil
}

func StabilityInit(ctx context.Context, path string) (err error) {
	defer func() { err = mixedError(err) }()
	b, s, e := readStabilityConfig(path)
	if e != nil {
		return e
	}
	c := s.Testnet
	if c == nil {
		return errors.New("stability-init requires stability.testnet")
	}
	lock, e := mixedLock()
	if e != nil {
		return e
	}
	defer lock.Close()
	raw, e := mixedDialWithTransport(ctx, b.Rpc[0], initTransport{})
	if e != nil {
		return e
	}
	defer raw.Close()
	w, e := stabilityAccounts(ctx, b, s, true)
	if e != nil {
		return e
	}
	if e = w.loadFree(b); e != nil {
		return e
	}
	d := mixedInit{ctx: ctx, ec: ethclient.NewClient(raw), price: utils.ParseGasPriceToBigInt(b.GasPriceGwei, 9)}
	if e = d.m.load(w); e != nil {
		return e
	}
	if e = checkFree(ctx, d.ec, w); e != nil {
		return e
	}
	if len(d.m.Steps) > 0 && (d.m.Funding != c.Funding || d.m.Keys != b.PrecompileParams.Keys) {
		return errors.New("funding or PQ count differs from journal")
	}
	if d.m.MLOnly && !c.mlOnly() {
		return errors.New("ML-only deployment cannot run a mixed profile")
	}
	if !d.m.Ready {
		d.m.MLOnly = c.mlOnly()
		d.owner, e = newStabilityAccount(os.Getenv("XLAYER_DEPLOYER_KEY"))
		if e != nil {
			return errors.New("set XLAYER_DEPLOYER_KEY")
		}
		if len(d.m.Steps) > 0 && d.m.Owner != d.owner.address {
			return errors.New("deployment owner changed")
		}
		d.m.Owner, d.m.Funding, d.m.Keys = d.owner.address, c.Funding, b.PrecompileParams.Keys
		var accounts []common.Address
		for _, a := range w.accounts {
			if a.address == d.owner.address {
				return errors.New("use a dedicated deployer")
			}
			accounts = append(accounts, a.address)
		}
		amount, _ := parseAmountWithETH(c.Funding)
		d.limit, _ = parseAmountWithETH(c.InitLimit)
		d.reserve = c.reserve
		if len(d.m.Steps) == 0 {
			if e = d.planFunding(accounts, amount); e != nil {
				return e
			}
		}
		needed := new(big.Int)
		allowed := map[common.Address]bool{}
		for _, a := range accounts {
			allowed[a] = true
		}
		for _, g := range d.m.TopUps {
			if g.Amount == nil || g.Amount.Sign() <= 0 || g.Amount.Cmp(amount) > 0 || len(g.Addresses) == 0 || len(g.Addresses) > uniAccountBatchSize {
				return errors.New("invalid funding journal")
			}
			for _, a := range g.Addresses {
				if !allowed[a] {
					return errors.New("unexpected or duplicated funding recipient")
				}
				delete(allowed, a)
			}
			needed.Add(needed, new(big.Int).Mul(g.Amount, big.NewInt(int64(len(g.Addresses)))))
		}
		if !c.mlOnly() {
			needed.Add(needed, uniLiquidityValue)
		}
		if needed.Cmp(d.limit) > 0 {
			return errors.New("funding and liquidity exceed initLimit")
		}
		balance, e := d.ec.BalanceAt(ctx, d.owner.address, nil)
		if e != nil {
			return e
		}
		if len(d.m.Steps) == 0 && balance.Cmp(needed) < 0 {
			return fmt.Errorf("insufficient deployer funds: balance %s wei, need %s wei before fees", balance, needed)
		}
		vectors := map[string][]pqVector{}
		for _, scheme := range []string{SchemeMLDSA, SchemeSLHDSA} {
			if c.mlOnly() && scheme == SchemeSLHDSA {
				continue
			}
			v, e := SignPQVectors(scheme, d.m.Keys)
			if e != nil {
				return e
			}
			if e = preflight(d.ec, scheme, v[0]); e != nil {
				return e
			}
			vectors[scheme] = v
		}
		fmt.Printf("Provisioning %d accounts\n", len(accounts))
		if e = d.fund(accounts); e != nil {
			return e
		}
		if c.mlOnly() {
			// An interrupted mixed init may have journaled a distributor before broadcast.
			// Preserve its hash but never resend it in an ML-only run.
			if e = d.skipDistributor(); e != nil {
				return e
			}
		} else {
			fmt.Println("Provisioning AMM pool")
			if e = d.pool(accounts); e != nil {
				return e
			}
		}
		fmt.Println("Provisioning ML-DSA account")
		if e = d.pq(SchemeMLDSA, vectors[SchemeMLDSA], &d.m.ML); e != nil {
			return e
		}
		if !c.mlOnly() {
			if e = d.pq(SchemeSLHDSA, vectors[SchemeSLHDSA], &d.m.SLH); e != nil {
				return e
			}
		}
		d.m.Ready = true
		if e = writeMixed(mixedPath, d.m); e != nil {
			return e
		}
	}
	w, e = loadStabilityWorkload(ctx, d.ec, b, s)
	if e != nil {
		return e
	}
	r := stabilityRunner{rpc: raw, ec: d.ec, w: w, price: d.price}
	e = r.initialize(ctx)
	if e == nil {
		fmt.Println("Verified mixed deployment:", mixedPath)
	}
	return e
}

func (d *mixedInit) skipDistributor() error {
	step, ok := d.m.Steps["distributor"]
	if !ok {
		return nil
	}
	_, pending, e := d.ec.TransactionByHash(d.ctx, step.Hash)
	if e == nil {
		if pending {
			return errors.New("previous distributor transaction is pending")
		}
		return nil
	}
	if !errors.Is(e, ethereum.NotFound) {
		return e
	}
	latest, e := d.ec.NonceAt(d.ctx, d.owner.address, nil)
	if e != nil {
		return e
	}
	pool, e := d.ec.PendingNonceAt(d.ctx, d.owner.address)
	if e != nil {
		return e
	}
	if latest != step.Nonce || pool != latest {
		return errors.New("cannot reconcile previous distributor nonce")
	}
	d.m.SkippedDistributor = &step
	delete(d.m.Steps, "distributor")
	return nil
}
