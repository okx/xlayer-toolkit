package bench

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/okx/adventure/utils"
)

const (
	stabilityERC20 = iota
	stabilityAMM
	stabilityPQ
	stabilityRefill
	stabilitySLH
	stabilityFreeTransfer
	stabilityFreeApprove
	stabilityKinds
)

var stabilityNames = [stabilityKinds]string{"erc20", "amm", "ml-dsa-65", "refill", "slh-dsa", "gasless-transfer", "gasless-approve"}

type stabilityAccount struct {
	key          *ecdsa.PrivateKey
	address      common.Address
	nonce        uint64
	busy         bool
	tokenBalance *big.Int
	balance      *big.Int
}
type stabilityTemplate struct {
	to       common.Address
	data     []byte
	value    *big.Int
	gas      uint64
	kind     int
	receiver *stabilityAccount
}
type stabilityWorkload struct {
	poolID              common.Hash
	cfg                 StabilityConfig
	accounts            []*stabilityAccount
	treasury            *stabilityAccount
	erc20ABI, routerABI abi.ABI
	pq, slh             []stabilityTemplate
	free                [2]stabilityTemplate
	rng                 *rand.Rand
	sqrtPrice           *big.Int
}

func stabilityRange(base utils.TransferConfig) (int, int, error) {
	var err error
	start, end := 0, base.Accounts
	if base.AccountOffset != "" {
		parts := strings.Split(base.AccountOffset, ":")
		if len(parts) != 2 {
			return 0, 0, fmt.Errorf("accountOffset must be start:end")
		}
		start, err = strconv.Atoi(parts[0])
		if err != nil {
			return 0, 0, fmt.Errorf("invalid accountOffset start")
		}
		end, err = strconv.Atoi(parts[1])
		if err != nil || start < 0 || end > base.Accounts || start >= end {
			return 0, 0, fmt.Errorf("invalid accountOffset range")
		}
	}

	if end-start < 2 {
		return 0, 0, fmt.Errorf("at least two benchmark accounts are required")
	}
	return start, end, nil
}

func stabilityAccounts(ctx context.Context, base utils.TransferConfig, s StabilityConfig, init bool) (*stabilityWorkload, error) {
	start, end, err := stabilityRange(base)
	if err != nil {
		return nil, err
	}
	w := &stabilityWorkload{cfg: s, rng: rand.New(rand.NewSource(s.Seed)), sqrtPrice: new(big.Int).Lsh(big.NewInt(1), 96)}
	if s.Testnet != nil && s.Testnet.AccountSource == "generated" {
		owner, e := newStabilityAccount(os.Getenv("XLAYER_DEPLOYER_KEY"))
		if e != nil {
			return nil, fmt.Errorf("set XLAYER_DEPLOYER_KEY to unlock testnet accounts")
		}
		w.accounts, e = mixedAccounts(ctx, mixedPath, owner, start, end, init)
		if e != nil {
			return nil, e
		}
		return w, nil
	}
	entries, err := stabilityEntries(base, s)
	if err != nil {
		return nil, err
	}
	if len(entries) != base.Accounts {
		return nil, fmt.Errorf("account input contains %d entries, expected %d", len(entries), base.Accounts)
	}
	return w.loadEntries(base, entries[start:end])
}

func (w *stabilityWorkload) loadEntries(base utils.TransferConfig, entries []string) (*stabilityWorkload, error) {
	seen := map[common.Address]bool{}
	for i, k := range entries {
		a, err := newStabilityAccount(k)
		if err != nil {
			return nil, fmt.Errorf("invalid signing key at account %d", i)
		}
		if seen[a.address] {
			return nil, fmt.Errorf("duplicate benchmark account")
		}
		seen[a.address] = true
		w.accounts = append(w.accounts, a)
	}
	if w.cfg.Testnet != nil {
		return w, nil
	}
	var err error
	w.treasury, err = newStabilityAccount(base.SenderPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("senderPrivateKey must be a funded refill account")
	}
	if seen[w.treasury.address] {
		return nil, fmt.Errorf("refill account must not be a benchmark sender")
	}
	return w, nil
}

func stabilityEntries(base utils.TransferConfig, s StabilityConfig) ([]string, error) {
	var entries []string
	if s.Testnet != nil {
		entries = strings.Fields(os.Getenv("XLAYER_BENCH_ACCOUNTS"))
		// Split large account sets to stay below per-variable OS limits.
		for i := 1; len(entries) < base.Accounts; i++ {
			part := strings.Fields(os.Getenv(fmt.Sprintf("XLAYER_BENCH_ACCOUNTS_%d", i)))
			if len(part) == 0 {
				break
			}
			entries = append(entries, part...)
		}
	} else {
		raw, err := os.ReadFile(fmt.Sprintf("testdata/accounts/accounts-%d.txt", base.Accounts))
		if err != nil {
			return nil, err
		}
		entries = strings.Fields(string(raw))
	}
	return entries, nil
}

func loadStabilityWorkload(ctx context.Context, ec *ethclient.Client, base utils.TransferConfig, s StabilityConfig) (*stabilityWorkload, error) {
	w, err := stabilityAccounts(ctx, base, s, false)
	if err != nil {
		return nil, err
	}
	var m mixedManifest
	if s.Testnet != nil {
		if err := m.loadForRun(w, base.PrecompileParams.Keys); err != nil {
			return nil, err
		}
		if s.Testnet.mlOnly() {
			return w, w.loadScheme(ctx, ec, m.ML, SchemeMLDSA, stabilityPQ)
		}
		s.ERC20, s.Router, s.Token, s.Manager = m.ERC20.Hex(), m.Router.Hex(), m.Token.Hex(), m.Manager.Hex()
		w.cfg = s
		if err = w.loadFree(base); err != nil {
			return nil, err
		}
		if err = w.loadScheme(ctx, ec, m.SLH, SchemeSLHDSA, stabilitySLH); err != nil {
			return nil, err
		}
	}
	return w.loadContracts(ctx, ec, m)
}

func (m *mixedManifest) loadForRun(w *stabilityWorkload, keys int) error {
	if err := m.load(w); err != nil {
		return err
	}
	if !m.Ready {
		return fmt.Errorf("run stability-init first")
	}
	if w.cfg.Testnet.mlOnly() {
		if m.ML.Keys != m.Keys || m.Keys != keys || !validMixedAddress(m.ML.PQAccount) {
			return fmt.Errorf("invalid ML-DSA deployment")
		}
		return nil
	}
	if m.MLOnly {
		return fmt.Errorf("ML-only deployment requires ml-dsa-65 as the only active weight")
	}
	if m.Keys != keys || m.ML.Keys != m.Keys || m.SLH.Keys != m.Keys || m.ERC20 == m.Token || m.ML.PQAccount == m.SLH.PQAccount {
		return fmt.Errorf("inconsistent testnet deployment manifest")
	}
	return nil
}

func (w *stabilityWorkload) loadContracts(ctx context.Context, ec *ethclient.Client, m mixedManifest) (*stabilityWorkload, error) {
	s := w.cfg
	_, managerABI, err := loadUniArtifact("PoolManager")
	if err != nil {
		return nil, err
	}
	w.poolID, err = uniPoolID(managerABI, newUniPoolKey(common.HexToAddress(s.Token)))
	if err != nil {
		return nil, err
	}
	if s.Testnet != nil && w.poolID != m.PoolID {
		return nil, fmt.Errorf("pool ID mismatch")
	}
	w.erc20ABI, err = abi.JSON(strings.NewReader(ERC20ABI))
	if err != nil {
		return nil, err
	}
	_, w.routerABI, err = loadUniArtifact("PoolSwapTest")
	if err != nil {
		return nil, err
	}
	if err := verifyPoolContracts(ctx, ec, s); err != nil {
		return nil, err
	}
	art := m.ML
	if s.Testnet == nil {
		art, err = loadPQArtifact()
		if err != nil {
			return nil, err
		}
	}
	return w, w.loadScheme(ctx, ec, art, SchemeMLDSA, stabilityPQ)
}

func (w *stabilityWorkload) loadScheme(ctx context.Context, ec *ethclient.Client, art pqArtifact, scheme string, kind int) error {
	var templates []stabilityTemplate
	if art.Format != pqCalldataFormat || art.GasLimit == 0 {
		return fmt.Errorf("invalid PQ artifact")
	}
	if art.Scheme != scheme || art.Keys < 1 || art.Keys > 256 {
		return fmt.Errorf("matching PQ calldata artifact with 1..256 keys required")
	}
	vectors, err := SignPQVectors(scheme, art.Keys)
	if err != nil {
		return err
	}
	parsed, err := abi.JSON(strings.NewReader(PQAccountABI))
	if err != nil {
		return err
	}
	pqAddress := common.HexToAddress(art.PQAccount)
	for id, v := range vectors {
		query, _ := parsed.Pack("pubkeyHashes", big.NewInt(int64(id)))
		out, err := ec.CallContract(ctx, ethereum.CallMsg{To: &pqAddress, Data: query}, nil)
		if err != nil || common.BytesToHash(out) != crypto.Keccak256Hash(v.pk) {
			return fmt.Errorf("PQ key %d does not match deployed account", id)
		}
		data, err := packExecute(parsed, scheme, id, v)
		if err != nil {
			return err
		}
		templates = append(templates, stabilityTemplate{to: pqAddress, data: data, value: new(big.Int), gas: art.GasLimit, kind: kind})
	}
	if kind == stabilityPQ {
		w.pq = templates
	} else {
		w.slh = templates
	}
	return nil
}

func newStabilityAccount(raw string) (*stabilityAccount, error) {
	k, err := crypto.HexToECDSA(strings.TrimPrefix(raw, "0x"))
	if err != nil {
		return nil, err
	}
	return &stabilityAccount{key: k, address: crypto.PubkeyToAddress(k.PublicKey), tokenBalance: new(big.Int), balance: new(big.Int)}, nil
}

func (w *stabilityWorkload) chooseKind() int {
	weights := w.cfg.Weights[:]
	if c := w.cfg.Testnet; c != nil {
		weights = c.weights[:]
	}
	total := 0
	for _, v := range weights {
		total += v
	}
	n := w.rng.Intn(total)
	for i, v := range weights {
		if n < v {
			return i
		}
		n -= v
	}
	panic("unreachable weight")
}

func (w *stabilityWorkload) template(a *stabilityAccount, index, kind int) (stabilityTemplate, error) {
	t := stabilityTemplate{value: new(big.Int), kind: kind}
	switch kind {
	case stabilityERC20:
		t.to = common.HexToAddress(w.cfg.ERC20)
		t.gas = 100000
		t.receiver = w.accounts[(index+1)%len(w.accounts)]
		var err error
		t.data, err = w.erc20ABI.Pack("transfer", t.receiver.address, big.NewInt(1))
		return t, err
	case stabilityAMM:
		t.to = common.HexToAddress(w.cfg.Router)
		t.gas = uniSwapGasLimit
		// Trade back toward the initial 1:1 price. Bound execution inside initialized liquidity.
		zeroForOne := w.sqrtPrice.Cmp(new(big.Int).Lsh(big.NewInt(1), 96)) >= 0
		limit := mustBigInt("81233731461783161732293370114") // tick +500
		if zeroForOne {
			limit = mustBigInt("77272108795590369356373805296")
			t.value = big.NewInt(uniSwapAmount)
		} // tick -500
		params := uniSwapParams{ZeroForOne: zeroForOne, AmountSpecified: big.NewInt(-uniSwapAmount), SqrtPriceLimitX96: limit}
		var err error
		t.data, err = w.routerABI.Pack("swap", newUniPoolKey(common.HexToAddress(w.cfg.Token)), params, uniTestSettings{}, []byte{})
		return t, err
	case stabilityFreeTransfer, stabilityFreeApprove:
		return w.free[kind-stabilityFreeTransfer], nil
	case stabilitySLH:
		return w.slh[w.rng.Intn(len(w.slh))], nil
	case stabilityPQ:
		return w.pq[w.rng.Intn(len(w.pq))], nil
	}
	return t, fmt.Errorf("unknown workload")
}

func verifyPoolContracts(ctx context.Context, ec *ethclient.Client, s StabilityConfig) error {
	for _, a := range []string{s.ERC20, s.Token, s.Router, s.Manager} {
		code, err := ec.CodeAt(ctx, common.HexToAddress(a), nil)
		if err != nil {
			return err
		}
		if len(code) == 0 {
			return fmt.Errorf("no contract code at %s", a)
		}
	}
	// PoolSwapTest must point to the manager whose Swap events we validate.
	managerCall := crypto.Keccak256([]byte("manager()"))[:4]
	router := common.HexToAddress(s.Router)
	managerOut, err := ec.CallContract(ctx, ethereum.CallMsg{To: &router, Data: managerCall}, nil)
	if err != nil || len(managerOut) != 32 || common.BytesToAddress(managerOut) != common.HexToAddress(s.Manager) {
		return fmt.Errorf("router manager does not match stability.manager")
	}
	return nil
}
