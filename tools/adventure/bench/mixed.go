package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/okx/adventure/utils"
)

const mixedPath = "testdata/artifacts/mixed-1952.json"

type mixedConfig struct {
	AccountSource string `json:"accountSource,omitempty"`
	L1Reserve     string `json:"l1ReservePerTx"`
	reserve       *big.Int
	Mix           map[string]int `json:"mix"`
	Duration      int            `json:"durationSeconds"`
	MaxTx         int            `json:"maxTransactions"`
	Funding       string         `json:"fundingPerAccount"`
	InitLimit     string         `json:"initLimit"`
	RunLimit      string         `json:"runLimit"`
	weights       [stabilityKinds]int
	batch         int
}

func (c *mixedConfig) validate(b *utils.TransferConfig, raw []byte) error {
	if err := c.validateInputs(b, raw); err != nil {
		return err
	}
	if err := c.validateMix(); err != nil {
		return err
	}
	if b.Concurrency < 0 || b.Concurrency > 64 {
		return errors.New("testnet concurrency must be between 1 and 64 when set")
	}
	if b.Concurrency == 0 {
		b.Concurrency = 1
	}
	c.batch = min(b.MaxBatchSize, testnetBatchLimit)
	b.Rpc = []string{os.Getenv("XLAYER_TESTNET_RPC")}
	u, e := url.Parse(b.Rpc[0])
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" {
		return errors.New("set XLAYER_TESTNET_RPC to an HTTP(S) endpoint without credentials or query")
	}
	return nil
}

func (c *mixedConfig) validateInputs(b *utils.TransferConfig, raw []byte) error {
	if c.AccountSource == "" {
		c.AccountSource = "generated"
	}
	if c.AccountSource != "generated" && c.AccountSource != "environment" {
		return errors.New("accountSource must be generated or environment")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields["weights"] != nil || fields["initialTPS"] == nil || string(fields["initialTPS"]) == "null" || len(b.Rpc) != 0 || b.SenderPrivateKey != "" || len(b.BenchmarkAccounts) != 0 || b.TargetTPS != 0 {
		return errors.New("testnet requires initialTPS, testnet.mix and environment-only RPC and signing inputs; omit targetTPS and weights")
	}
	if c.Duration < 1 || c.Duration > 86400 || c.MaxTx < 1 || b.MaxBatchSize < 1 || b.MaxBatchSize > 100 || b.PrecompileParams.Keys < 1 || b.PrecompileParams.Keys > 256 || b.PrecompileParams.Scheme != "" {
		return errors.New("invalid testnet duration, count, batch size or PQ key count")
	}
	for _, v := range []string{c.Funding, c.InitLimit, c.RunLimit, c.L1Reserve} {
		a, e := parseAmountWithETH(v)
		if e != nil || a == nil || a.Sign() <= 0 {
			return errors.New("positive ETH funding and limits required")
		}
	}
	c.reserve, _ = parseAmountWithETH(c.L1Reserve)
	return nil
}

func (c *mixedConfig) validateMix() error {
	total := 0
	for name, n := range c.Mix {
		found := false
		for k, label := range stabilityNames {
			if name == label && k != stabilityRefill && n >= 0 && n <= 1000000 {
				c.weights[k] = n
				total += n
				found = true
			}
		}
		if !found {
			return errors.New("invalid testnet mix")
		}
	}
	if total == 0 {
		return errors.New("empty testnet mix")
	}
	return nil
}

func mixedLock() (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(mixedPath), 0700); err != nil {
		return nil, err
	}
	f, e := os.OpenFile(mixedPath+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("another mixed command is running")
	}
	return f, nil
}

func mixedDial(ctx context.Context, endpoint string) (*rpc.Client, error) {
	return mixedDialWithTransport(ctx, endpoint, nil)
}

type initTransport struct{}

func (initTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Init sends only reads and journaled, byte-identical signed transactions.
	for attempt := 0; ; attempt++ {
		delay := 250 * time.Millisecond
		if attempt > 0 {
			delay = time.Second << uint(attempt-1)
		}
		if err := stabilitySleep(req.Context(), delay); err != nil {
			req.Body.Close()
			return nil, err
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if attempt >= 4 || req.GetBody == nil || req.Context().Err() != nil {
			return resp, err
		}
		if err == nil {
			switch resp.StatusCode {
			case 429, 502, 503, 504:
			default:
				return resp, nil
			}
			resp.Body.Close()
		}
		retry := req.Clone(req.Context())
		retry.Body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
		req = retry
	}
}

func mixedDialWithTransport(ctx context.Context, endpoint string, transport http.RoundTripper) (*rpc.Client, error) {
	client := &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	raw, e := rpc.DialOptions(ctx, endpoint, rpc.WithHTTPClient(client))
	if e != nil {
		return nil, errors.New("testnet connection failed")
	}
	id, e := ethclient.NewClient(raw).ChainID(ctx)
	if e != nil || id.Cmp(big.NewInt(1952)) != 0 {
		raw.Close()
		return nil, errors.New("expected testnet chain 1952")
	}
	return raw, nil
}

// Drop transport and remote error text at the output boundary, including nested URL errors.
func mixedError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	var re rpc.Error
	var he rpc.HTTPError
	if errors.As(err, &re) {
		return fmt.Errorf("testnet RPC error code %d", re.ErrorCode())
	}
	if errors.As(err, &he) {
		return fmt.Errorf("testnet HTTP status %d", he.StatusCode)
	}
	if errors.As(err, &ue) {
		return errors.New("testnet RPC request failed")
	}
	return err
}

func (w *stabilityWorkload) loadFree(b utils.TransferConfig) error {
	for i, scenario := range []string{"transfer", "approve"} {
		k := stabilityFreeTransfer + i
		if w.cfg.Testnet.weights[k] == 0 {
			continue
		}
		token := b.TokenTransfer
		if i == 1 {
			token = b.TokenApprove
			if !validMixedAddress(b.ApproveSpender) {
				return errors.New("invalid approveSpender")
			}
		}
		if !validMixedAddress(token) {
			return fmt.Errorf("invalid gasless %s token", scenario)
		}
		to, data, e := buildGaslessTxData(scenario, b.TokenApprove, b.ApproveSpender, b.TokenTransfer)
		if e != nil {
			return e
		}
		w.free[i] = stabilityTemplate{kind: k, to: to, data: data, value: new(big.Int), gas: GaslessBenchTxGasLimit}
	}
	return nil
}

func validMixedAddress(s string) bool {
	return common.IsHexAddress(s) && common.HexToAddress(s) != (common.Address{})
}

func (r *stabilityRunner) priceFor(k int) *big.Int {
	if k == stabilityFreeTransfer || k == stabilityFreeApprove {
		return new(big.Int)
	}
	return r.price
}

func checkFree(ctx context.Context, ec *ethclient.Client, w *stabilityWorkload) error {
	// XlayerGaslessWhitelist.getGaslessAllowance checks the global switch,
	// the selector, and the spender for approve.
	whitelist := common.HexToAddress(gaslessWhitelistAddr(1952))
	contract, e := abi.JSON(strings.NewReader(`[{"type":"function","name":"getGaslessAllowance","inputs":[{"type":"address"},{"type":"bytes"}],"outputs":[{"type":"bool"},{"type":"uint64"}]}]`))
	if e != nil {
		return e
	}
	for _, t := range w.free {
		if t.data == nil {
			continue
		}
		if err := checkFreeCall(ctx, ec, w.accounts[0].address, whitelist, contract, t); err != nil {
			return err
		}
	}
	return nil
}

func checkFreeCall(ctx context.Context, ec *ethclient.Client, sender, whitelist common.Address, contract abi.ABI, t stabilityTemplate) error {
	query, e := contract.Pack("getGaslessAllowance", t.to, t.data[:36])
	if e != nil {
		return e
	}
	result, e := ec.CallContract(ctx, ethereum.CallMsg{To: &whitelist, Data: query}, nil)
	if e != nil {
		return fmt.Errorf("cannot query whitelist for %s", stabilityNames[t.kind])
	}
	values, e := contract.Unpack("getGaslessAllowance", result)
	if e != nil || len(values) != 2 || !values[0].(bool) || values[1].(uint64) < t.gas {
		return fmt.Errorf("whitelist does not permit %s at gas %d", stabilityNames[t.kind], t.gas)
	}
	code, e := ec.CodeAt(ctx, t.to, nil)
	if e != nil || len(code) == 0 {
		return errors.New("gasless token unavailable")
	}
	out, e := ec.CallContract(ctx, ethereum.CallMsg{From: sender, To: &t.to, Data: t.data, Gas: t.gas, GasPrice: new(big.Int)}, nil)
	if e != nil || len(out) != 32 || new(big.Int).SetBytes(out).Cmp(big.NewInt(1)) != 0 {
		return fmt.Errorf("%s simulation failed", stabilityNames[t.kind])
	}
	return nil
}

func (r *stabilityRunner) checkFreeReceipt(p *stabilityPending, receipt *types.Receipt) error {
	t := p.template
	if receipt.EffectiveGasPrice == nil || receipt.EffectiveGasPrice.Sign() != 0 || len(t.data) != 68 {
		return invariant("gasless effective price or calldata invalid")
	}
	name := "Transfer"
	if t.kind == stabilityFreeApprove {
		name = "Approval"
	}
	topic := crypto.Keccak256Hash([]byte(name + "(address,address,uint256)"))
	for _, l := range receipt.Logs {
		if l.Address == t.to && len(l.Topics) == 3 && l.Topics[0] == topic && l.Topics[1] == common.BytesToHash(p.account.address.Bytes()) && l.Topics[2] == common.BytesToHash(t.data[4:36]) && len(l.Data) == 32 && common.BytesToHash(l.Data) == (common.Hash{}) {
			return nil
		}
	}
	return invariant("missing gasless %s event", name)
}

func (r *stabilityRunner) kindCount() int {
	if r.w != nil && r.w.cfg.Testnet != nil {
		return stabilityKinds
	}
	return stabilityRefill + 1
}

const pendingPath = mixedPath + ".pending"

type mixedPending struct {
	Hash   common.Hash
	Sender common.Address
	Nonce  uint64
}

func (r *stabilityRunner) saveMixedPending() error {
	pending := make([]mixedPending, 0, len(r.pending))
	for h, p := range r.pending {
		pending = append(pending, mixedPending{h, p.account.address, p.tx.Nonce()})
	}
	path := r.pendingFile
	if path == "" {
		path = pendingPath
	}
	return writeMixed(path, pending)
}

func (r *stabilityRunner) checkMixedPending(ctx context.Context) error {
	data, e := os.ReadFile(pendingPath)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var pending []mixedPending
	if e = json.Unmarshal(data, &pending); e != nil {
		return e
	}
	for _, p := range pending {
		receipt, e := r.ec.TransactionReceipt(ctx, p.Hash)
		if e != nil || receipt.Status != 1 || receipt.TxHash != p.Hash {
			return fmt.Errorf("reconcile previous testnet transaction %s before restart", p.Hash)
		}
	}
	return nil
}

// The testnet gateway rejects oversized JSON-RPC arrays before dispatch.
// Split only reads here. The sender caps fresh batches before journaling.
const testnetBatchLimit = 10

func readStabilityBatch(ctx context.Context, client *rpc.Client, batch []rpc.BatchElem, testnet bool) error {
	if !testnet {
		return client.BatchCallContext(ctx, batch)
	}
	for len(batch) > 0 {
		n := min(len(batch), testnetBatchLimit)
		if err := client.BatchCallContext(ctx, batch[:n]); err != nil {
			return err
		}
		batch = batch[n:]
	}
	return nil
}

func (c *mixedConfig) mlOnly() bool {
	if c == nil || c.weights[stabilityPQ] == 0 {
		return false
	}
	for k, n := range c.weights {
		if k != stabilityPQ && n != 0 {
			return false
		}
	}
	return true
}
