// smartwallet-bench exercises the pinned OKX SmartWallet through EntryPoint v0.7.
// Deterministic keys are public devnet fixtures and must never hold real funds.
package main

import (
	"context"
	"crypto/ecdsa"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"math/rand"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"gitlab.okg.com/github/xlayer-sdk/pqc/go/mldsa"
)

var entryPoint = common.HexToAddress("0x0000000071727De22E5E9d8BAf0edAc6f37da032")

const opTuple = `{"name":"ops","type":"tuple[]","components":[{"name":"sender","type":"address"},{"name":"nonce","type":"uint256"},{"name":"initCode","type":"bytes"},{"name":"callData","type":"bytes"},{"name":"accountGasLimits","type":"bytes32"},{"name":"preVerificationGas","type":"uint256"},{"name":"gasFees","type":"bytes32"},{"name":"paymasterAndData","type":"bytes"},{"name":"signature","type":"bytes"}]}`

var epABI = mustABI(`[{"type":"function","name":"handleOps","inputs":[` + opTuple + `,{"name":"beneficiary","type":"address"}],"outputs":[]},{"type":"function","name":"getNonce","stateMutability":"view","inputs":[{"name":"sender","type":"address"},{"name":"key","type":"uint192"}],"outputs":[{"type":"uint256"}]}]`)
var envABI = mustABI(`[{"type":"function","name":"createAccounts","stateMutability":"payable","inputs":[{"name":"start","type":"uint256"},{"name":"keys","type":"bytes[]"},{"name":"stored","type":"bool"},{"name":"depositPerWallet","type":"uint256"}],"outputs":[]},{"type":"function","name":"account","stateMutability":"view","inputs":[{"name":"keyHash","type":"bytes32"},{"name":"index","type":"uint256"},{"name":"stored","type":"bool"}],"outputs":[{"type":"address"}]},{"type":"function","name":"implementation","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},{"type":"function","name":"target","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]}]`)
var callsABI = mustABI(`[{"type":"function","name":"calls","inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"value","type":"uint256"},{"name":"data","type":"bytes"}]}],"outputs":[]}]`)
var opEvent = crypto.Keccak256Hash([]byte("UserOperationEvent(bytes32,address,address,uint256,bool,uint256,uint256)"))
var mintEvent = crypto.Keccak256Hash([]byte("Minted(address,uint256)"))

type userOp struct {
	Sender                      common.Address
	Nonce                       *big.Int
	InitCode, CallData          []byte
	AccountGasLimits            [32]byte
	PreVerificationGas          *big.Int
	GasFees                     [32]byte
	PaymasterAndData, Signature []byte
}
type call struct {
	Target common.Address
	Value  *big.Int
	Data   []byte
}
type manifest struct {
	Version        string           `json:"version"`
	Mode           string           `json:"mode"`
	Accounts       int              `json:"accounts"`
	Environment    common.Address   `json:"environment"`
	Implementation common.Address   `json:"implementation"`
	Target         common.Address   `json:"target"`
	Wallets        []common.Address `json:"wallets"`
	Upstream       string           `json:"upstream"`
}
type options struct {
	rpc, config, manifest, out, artifact, mode string
	count, tps, workers                        int
	duration                                   time.Duration
	deposit                                    string
}

func mustABI(s string) abi.ABI {
	a, e := abi.JSON(strings.NewReader(s))
	if e != nil {
		panic(e)
	}
	return a
}
func check(e error) {
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func main() { check(run()) }
func run() error {
	if len(os.Args) < 2 {
		return errors.New("usage: smartwallet-bench init|run|report [flags]")
	}
	command := os.Args[1]
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	o := options{}
	f.StringVar(&o.rpc, "rpc", "http://127.0.0.1:8123", "devnet RPC")
	f.StringVar(&o.config, "config", "testdata/config.json", "existing adventure config with devnet funding key")
	f.StringVar(&o.manifest, "manifest", "testdata/smartwallet-manifest.json", "deployment manifest")
	f.StringVar(&o.out, "output", "testdata/smartwallet-results", "result directory")
	f.StringVar(&o.artifact, "artifact", "../smartwallet-bench/contracts/out/BenchEnvironment.sol/BenchEnvironment.json", "forge deployment artifact")
	f.StringVar(&o.mode, "mode", "calldata", "calldata or storage")
	f.IntVar(&o.count, "accounts", 20000, "independent wallets and public keys")
	f.IntVar(&o.tps, "tps", 100, "fixed UserOperations per second, one operation per L2 transaction")
	f.IntVar(&o.workers, "workers", 512, "maximum in-flight operations")
	f.DurationVar(&o.duration, "duration", 10*time.Minute, "load duration")
	f.StringVar(&o.deposit, "deposit-wei", "1000000000000000000", "EntryPoint deposit per wallet")
	if e := f.Parse(os.Args[2:]); e != nil {
		return e
	}
	if command == "report" {
		return report(o.out)
	}
	if o.count < 1 || o.count > 20000 || o.tps < 1 || o.workers < 1 || o.workers > 4096 || o.duration <= 0 {
		return errors.New("invalid account count, rate, duration or worker bound")
	}
	if o.mode != "calldata" && o.mode != "storage" {
		return errors.New("mode must be calldata or storage")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ec, e := ethclient.DialContext(ctx, o.rpc)
	if e != nil {
		return e
	}
	defer ec.Close()
	id, e := ec.ChainID(ctx)
	if e != nil {
		return e
	}
	if id.Cmp(big.NewInt(195)) != 0 {
		return errors.New("this benchmark only permits devnet chain 195")
	}
	if command == "entrypoint" {
		return deployEntryPoint(ctx, ec, o)
	}
	code, e := ec.CodeAt(ctx, entryPoint, nil)
	if e != nil {
		return e
	}
	if len(code) > 0 && crypto.Keccak256Hash(code) != entryPointCodeHash {
		return errors.New("unexpected code at the canonical EntryPoint address")
	}
	if len(code) == 0 {
		return errors.New("canonical EntryPoint v0.7 is absent; deploy it with scripts/deploy-entrypoint.sh first")
	}
	switch command {
	case "init":
		return initialize(ctx, ec, o)
	case "run":
		return load(ctx, ec, o)
	default:
		return errors.New("unknown command")
	}
}
func pqKey(index int) (*mldsa.SigningKey, error) {
	seed := make([]byte, 32)
	copy(seed, []byte("smartwallet-bench-v1"))
	binary.BigEndian.PutUint64(seed[24:], uint64(index))
	return mldsa.KeyFromSeed(seed)
}
func readFunding(path string) (*ecdsa.PrivateKey, error) {
	var cfg struct {
		SenderPrivateKey string `json:"senderPrivateKey"`
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(b, &cfg); e != nil {
		return nil, e
	}
	return crypto.HexToECDSA(strings.TrimPrefix(cfg.SenderPrivateKey, "0x"))
}
func query(ctx context.Context, ec *ethclient.Client, to common.Address, a abi.ABI, name string, args ...interface{}) ([]interface{}, error) {
	data, e := a.Pack(name, args...)
	if e != nil {
		return nil, e
	}
	b, e := ec.CallContract(ctx, ethereum.CallMsg{To: &to, Data: data}, nil)
	if e != nil {
		return nil, e
	}
	return a.Unpack(name, b)
}
func saveManifest(path string, m manifest) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	b, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	if e = os.WriteFile(path+".tmp", b, 0600); e != nil {
		return e
	}
	return os.Rename(path+".tmp", path)
}
func initialize(ctx context.Context, ec *ethclient.Client, o options) error {
	key, e := readFunding(o.config)
	if e != nil {
		return e
	}
	auth, e := bind.NewKeyedTransactorWithChainID(key, big.NewInt(195))
	if e != nil {
		return e
	}
	auth.Context = ctx
	var artifact struct {
		ABI      json.RawMessage `json:"abi"`
		Bytecode struct {
			Object string `json:"object"`
		} `json:"bytecode"`
	}
	b, e := os.ReadFile(o.artifact)
	if e != nil {
		return e
	}
	if e = json.Unmarshal(b, &artifact); e != nil {
		return e
	}
	a, e := abi.JSON(strings.NewReader(string(artifact.ABI)))
	if e != nil {
		return e
	}
	m := manifest{Version: "smartwallet-handleops-v1", Mode: o.mode, Accounts: o.count, Upstream: "7f37a0c8a186efeb262d69442ee6ff49f69836b7"}
	if existing, e := os.ReadFile(o.manifest); e == nil {
		if e = json.Unmarshal(existing, &m); e != nil {
			return e
		}
		if m.Version != "smartwallet-handleops-v1" || m.Mode != o.mode || m.Accounts != o.count {
			return errors.New("manifest differs from requested setup")
		}
		code, e := ec.CodeAt(ctx, m.Environment, nil)
		if e != nil || len(code) == 0 {
			return errors.New("manifest belongs to another/reset chain; choose a new manifest")
		}
	} else if !os.IsNotExist(e) {
		return e
	} else {
		addr, tx, _, e := bind.DeployContract(auth, a, common.FromHex(artifact.Bytecode.Object), ec)
		if e != nil {
			return e
		}
		r, e := bind.WaitMined(ctx, ec, tx)
		if e != nil {
			return e
		}
		if r.Status != 1 {
			return errors.New("environment deployment reverted")
		}
		m.Environment = addr
		v, e := query(ctx, ec, addr, envABI, "implementation")
		if e != nil {
			return e
		}
		m.Implementation = v[0].(common.Address)
		v, e = query(ctx, ec, addr, envABI, "target")
		if e != nil {
			return e
		}
		m.Target = v[0].(common.Address)
		if e = saveManifest(o.manifest, m); e != nil {
			return e
		}
	}
	deposit, ok := new(big.Int).SetString(o.deposit, 10)
	if !ok || deposit.Sign() <= 0 {
		return errors.New("invalid deposit")
	}
	contract := bind.NewBoundContract(m.Environment, envABI, ec, ec, ec)
	for start := len(m.Wallets); start < o.count; {
		n := min(8, o.count-start)
		keys := make([][]byte, n)
		wallets := make([]common.Address, n)
		for i := range keys {
			k, e := pqKey(start + i)
			if e != nil {
				return e
			}
			keys[i] = k.PublicKey()
			v, e := query(ctx, ec, m.Environment, envABI, "account", crypto.Keccak256Hash(keys[i]), big.NewInt(int64(start+i)), o.mode == "storage")
			if e != nil {
				return e
			}
			wallets[i] = v[0].(common.Address)
		}
		auth.Value = new(big.Int).Mul(deposit, big.NewInt(int64(n)))
		tx, e := contract.Transact(auth, "createAccounts", big.NewInt(int64(start)), keys, o.mode == "storage", deposit)
		if e != nil {
			return e
		}
		r, e := bind.WaitMined(ctx, ec, tx)
		if e != nil {
			return e
		}
		if r.Status != 1 {
			return fmt.Errorf("account initialization reverted at %d", start)
		}
		m.Wallets = append(m.Wallets, wallets...)
		if e = saveManifest(o.manifest, m); e != nil {
			return e
		}
		start += n
		fmt.Printf("initialized %d/%d wallets, tx=%s\n", start, o.count, tx.Hash())
	}
	return nil
}
func packed128(high, low uint64) (r [32]byte) {
	binary.BigEndian.PutUint64(r[8:16], high)
	binary.BigEndian.PutUint64(r[24:], low)
	return
}
func rawUserOpHash(op userOp, chain *big.Int) common.Hash {
	ty := []string{"address", "uint256", "bytes32", "bytes32", "bytes32", "uint256", "bytes32", "bytes32"}
	args := make(abi.Arguments, len(ty))
	for i, s := range ty {
		t, _ := abi.NewType(s, "", nil)
		args[i] = abi.Argument{Type: t}
	}
	data, e := args.Pack(op.Sender, op.Nonce, crypto.Keccak256Hash(op.InitCode), crypto.Keccak256Hash(op.CallData), op.AccountGasLimits, op.PreVerificationGas, op.GasFees, crypto.Keccak256Hash(op.PaymasterAndData))
	if e != nil {
		panic(e)
	}
	h := crypto.Keccak256Hash(data)
	domain := make(abi.Arguments, 3)
	for i, s := range []string{"bytes32", "address", "uint256"} {
		t, _ := abi.NewType(s, "", nil)
		domain[i] = abi.Argument{Type: t}
	}
	data, e = domain.Pack(h, entryPoint, chain)
	if e != nil {
		panic(e)
	}
	return crypto.Keccak256Hash(data)
}
func walletDigest(hash common.Hash, implementation common.Address) []byte {
	data := make([]byte, 96)
	copy(data, hash[:])
	copy(data[76:], implementation[:])
	h := crypto.Keccak256(data)
	return crypto.Keccak256([]byte("\x19Ethereum Signed Message:\n32"), h)
}
func makeOp(m manifest, index int, nonce *big.Int, k *mldsa.SigningKey) (userOp, common.Hash, error) {
	mint := append(crypto.Keccak256([]byte("mint(uint256)"))[:4], common.LeftPadBytes([]byte{1}, 32)...)
	data, e := callsABI.Pack("calls", []call{{m.Target, new(big.Int), mint}})
	if e != nil {
		return userOp{}, common.Hash{}, e
	}
	selector := crypto.Keccak256([]byte("executeUserOp((address,uint256,bytes,bytes,bytes32,uint256,bytes32,bytes,bytes),bytes32)"))[:4]
	op := userOp{Sender: m.Wallets[index], Nonce: nonce, InitCode: []byte{}, CallData: append(append([]byte{}, selector...), data[4:]...), AccountGasLimits: packed128(1000000, 300000), PreVerificationGas: big.NewInt(200000), GasFees: packed128(1000000000, 2000000000), PaymasterAndData: []byte{}}
	hash := rawUserOpHash(op, big.NewInt(195))
	sig, e := k.SignDeterministic(walletDigest(hash, m.Implementation))
	if e != nil {
		return op, hash, e
	}
	op.Signature = append(crypto.Keccak256(k.PublicKey()), make([]byte, 6)...)
	if m.Mode == "calldata" {
		op.Signature = append(op.Signature, k.PublicKey()...)
	}
	op.Signature = append(op.Signature, sig...)
	return op, hash, nil
}

type accountState struct {
	key     *ecdsa.PrivateKey
	pq      *mldsa.SigningKey
	txNonce uint64
	opNonce *big.Int
	ready   bool
}
type result struct {
	index      int
	tx         common.Hash
	op         common.Hash
	receipt    *types.Receipt
	inputBytes int
	err        error
}
type eventLog struct {
	sync.Mutex
	f   *os.File
	err error
}

func (l *eventLog) write(v interface{}) {
	l.Lock()
	defer l.Unlock()
	if l.err == nil {
		l.err = json.NewEncoder(l.f).Encode(v)
	}
}
func load(ctx context.Context, ec *ethclient.Client, o options) error {
	b, e := os.ReadFile(o.manifest)
	if e != nil {
		return e
	}
	var m manifest
	if e = json.Unmarshal(b, &m); e != nil {
		return e
	}
	if (m.Mode != "calldata" && m.Mode != "storage") || m.Upstream != "7f37a0c8a186efeb262d69442ee6ff49f69836b7" || m.Version != "smartwallet-handleops-v1" || len(m.Wallets) != m.Accounts || m.Accounts != o.count {
		return errors.New("initialize the complete requested wallet set first")
	}
	funding, e := readFunding(o.config)
	if e != nil {
		return e
	}
	beneficiary := crypto.PubkeyToAddress(funding.PublicKey)
	raw, e := os.ReadFile(fmt.Sprintf("testdata/accounts/accounts-%d.txt", o.count))
	if e != nil {
		return e
	}
	// Adventure account files are one private key per line.
	accountLock, e := os.Open(fmt.Sprintf("testdata/accounts/accounts-%d.txt", o.count))
	if e != nil {
		return e
	}
	defer accountLock.Close()
	if e = syscall.Flock(int(accountLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return errors.New("another runner holds the relayer account set")
	}
	defer syscall.Flock(int(accountLock.Fd()), syscall.LOCK_UN)
	lines := strings.Fields(string(raw))
	if len(lines) != o.count {
		return fmt.Errorf("expected %d relayer keys, got %d", o.count, len(lines))
	}
	states := make([]accountState, o.count)
	seenRelayers := map[common.Address]bool{}
	seenWallets := map[common.Address]bool{}
	seenKeys := map[common.Hash]bool{}
	for i, s := range lines {
		k, e := crypto.HexToECDSA(strings.TrimPrefix(s, "0x"))
		if e != nil {
			return fmt.Errorf("relayer %d: %w", i, e)
		}
		pk, e := pqKey(i)
		if e != nil {
			return e
		}
		address := crypto.PubkeyToAddress(k.PublicKey)
		hash := crypto.Keccak256Hash(pk.PublicKey())
		if seenRelayers[address] || seenWallets[m.Wallets[i]] || seenKeys[hash] {
			return fmt.Errorf("duplicate identity at account %d", i)
		}
		seenRelayers[address] = true
		seenWallets[m.Wallets[i]] = true
		seenKeys[hash] = true
		states[i] = accountState{key: k, pq: pk}
	}
	if e = os.MkdirAll(o.out, 0700); e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(o.out, "operations.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	log := &eventLog{f: f}

	// A single manifest may only have one runner assigning its wallet nonces.
	lf, e := os.OpenFile(o.manifest+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer lf.Close()
	if e = syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return errors.New("another runner holds this manifest")
	}
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	jobs := make(chan int, o.workers)
	done := make(chan result, o.workers)
	var wg sync.WaitGroup
	drainCtx, drainCancel := context.WithCancel(context.Background())
	defer drainCancel()
	for w := 0; w < o.workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				c, cancel := context.WithTimeout(drainCtx, 3*time.Minute)
				r := submit(c, ec, m, i, &states[i], beneficiary)
				cancel()
				done <- r
			}
		}()
	}
	start := time.Now()
	deadline := start.Add(o.duration)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	stats := time.NewTicker(time.Second)
	defer stats.Stop()
	order := rand.New(rand.NewSource(1376)).Perm(o.count)
	cursor := 0
	busy := make([]bool, o.count)
	active := 0
	submitted := 0
	success := 0
	failed := 0
	inputBytes := uint64(0)
	stop := false
	tokens := float64(0)
	last := start
	log.write(map[string]interface{}{"event": "start", "time": start.UTC(), "durationSeconds": o.duration.Seconds(), "workers": o.workers, "mode": m.Mode, "accounts": o.count, "tps": o.tps, "upstream": m.Upstream, "oneUserOpPerTransaction": true})
	signalDone := ctx.Done()
	for !stop || active > 0 {
		if log.err != nil {
			stop = true
		}
		select {
		case <-signalDone:
			stop = true
			signalDone = nil
		case now := <-tick.C:
			if now.After(deadline) {
				stop = true
			}
			if stop {
				continue
			}
			tokens += now.Sub(last).Seconds() * float64(o.tps)
			last = now
			if tokens > float64(o.tps) {
				tokens = float64(o.tps)
			}
			for tokens >= 1 && active < o.workers {
				i := order[cursor]
				if busy[i] {
					break
				}
				busy[i] = true
				active++
				submitted++
				jobs <- i
				tokens--
				cursor++
				if cursor == len(order) {
					cursor = 0
					// A full account cycle separates repeated uses of a key.
				}
			}
		case r := <-done:
			active--
			busy[r.index] = false
			if r.err != nil {
				failed++
				stop = true
				log.write(map[string]interface{}{"event": "failure", "time": time.Now().UTC(), "index": r.index, "tx": r.tx, "error": r.err.Error()})
			} else {
				success++
				inputBytes += uint64(r.inputBytes)
				log.write(map[string]interface{}{"event": "operation", "time": time.Now().UTC(), "index": r.index, "wallet": m.Wallets[r.index], "keyHash": crypto.Keccak256Hash(states[r.index].pq.PublicKey()), "tx": r.tx, "opHash": r.op, "block": r.receipt.BlockNumber.Uint64(), "blockHash": r.receipt.BlockHash, "calldataBytes": r.inputBytes, "gasUsed": r.receipt.GasUsed})
			}
		case <-stats.C:
			log.write(map[string]interface{}{"event": "progress", "time": time.Now().UTC(), "submitted": submitted, "successful": success, "failed": failed, "pending": active, "calldataBytes": inputBytes, "achievedTPS": float64(success) / time.Since(start).Seconds()})
		}
	}
	close(jobs)
	wg.Wait()
	log.write(map[string]interface{}{"event": "stop", "time": time.Now().UTC(), "submitted": submitted, "successful": success, "failed": failed, "remaining": active, "calldataBytes": inputBytes})
	if log.err != nil {
		return log.err
	}
	if failed > 0 {
		return fmt.Errorf("%d operations failed; see operations.jsonl", failed)
	}
	return nil
}
func submit(ctx context.Context, ec *ethclient.Client, m manifest, index int, s *accountState, beneficiary common.Address) result {
	r := result{index: index}
	var e error
	if !s.ready {
		s.txNonce, e = ec.PendingNonceAt(ctx, crypto.PubkeyToAddress(s.key.PublicKey))
		if e != nil {
			r.err = e
			return r
		}
		v, e := query(ctx, ec, entryPoint, epABI, "getNonce", m.Wallets[index], new(big.Int))
		if e != nil {
			r.err = e
			return r
		}
		s.opNonce = v[0].(*big.Int)
		s.ready = true
	}
	op, h, e := makeOp(m, index, s.opNonce, s.pq)
	r.op = h
	if e != nil {
		r.err = e
		return r
	}
	data, e := epABI.Pack("handleOps", []userOp{op}, beneficiary)
	if e != nil {
		r.err = e
		return r
	}
	r.inputBytes = len(data)
	tx, e := types.SignNewTx(s.key, types.NewLondonSigner(big.NewInt(195)), &types.DynamicFeeTx{ChainID: big.NewInt(195), Nonce: s.txNonce, GasTipCap: big.NewInt(1000000000), GasFeeCap: big.NewInt(2000000000), Gas: 2000000, To: &entryPoint, Data: data})
	if e != nil {
		r.err = e
		return r
	}
	r.tx = tx.Hash()
	if e = ec.SendTransaction(ctx, tx); e != nil {
		r.err = e
		return r
	}
	receipt, e := bind.WaitMined(ctx, ec, tx)
	if e != nil {
		r.err = e
		return r
	}
	r.receipt = receipt
	if e = validateReceipt(receipt, h, m.Wallets[index], m.Target); e != nil {
		r.err = e
		return r
	}
	s.txNonce++
	s.opNonce = new(big.Int).Add(s.opNonce, big.NewInt(1))
	return r
}
func validateReceipt(r *types.Receipt, h common.Hash, wallet, target common.Address) error {
	if r.Status != 1 {
		return errors.New("handleOps transaction reverted")
	}
	ops, mints := 0, 0
	for _, l := range r.Logs {
		if len(l.Topics) == 0 {
			continue
		}
		if l.Address == entryPoint && l.Topics[0] == opEvent && len(l.Topics) == 4 && l.Topics[1] == h && common.BytesToAddress(l.Topics[2].Bytes()) == wallet {
			if len(l.Data) != 128 || new(big.Int).SetBytes(l.Data[32:64]).Cmp(big.NewInt(1)) != 0 {
				return errors.New("UserOperationEvent reports failed execution")
			}
			ops++
		}
		if l.Address == target && l.Topics[0] == mintEvent && len(l.Topics) == 2 && common.BytesToAddress(l.Topics[1].Bytes()) == wallet && len(l.Data) == 32 && new(big.Int).SetBytes(l.Data).Cmp(big.NewInt(1)) == 0 {
			mints++
		}
	}
	if ops != 1 || mints != 1 {
		return fmt.Errorf("expected one matching UserOperation and mint, got %d/%d", ops, mints)
	}
	return nil
}
func report(dir string) error {
	f, e := os.Open(filepath.Join(dir, "operations.jsonl"))
	if e != nil {
		return e
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	blocks := map[uint64]map[string]int{}
	total := 0
	duplicates := 0
	for {
		var row struct {
			Event   string `json:"event"`
			Block   uint64 `json:"block"`
			KeyHash string `json:"keyHash"`
		}
		if e = dec.Decode(&row); e == io.EOF {
			break
		} else if e != nil {

			return e
		}
		if row.Event != "operation" {
			continue
		}
		total++
		if blocks[row.Block] == nil {
			blocks[row.Block] = map[string]int{}
		}
		if blocks[row.Block][row.KeyHash] > 0 {
			duplicates++
		}
		blocks[row.Block][row.KeyHash]++
	}
	numbers := make([]uint64, 0, len(blocks))
	for n := range blocks {
		numbers = append(numbers, n)
	}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] < numbers[j] })
	perBlock := make([]map[string]interface{}, 0, len(numbers))
	global := map[string]bool{}
	for _, n := range numbers {
		transactions := 0
		for key, count := range blocks[n] {
			transactions += count
			global[key] = true
		}
		perBlock = append(perBlock, map[string]interface{}{"block": n, "userOperations": transactions, "uniquePublicKeys": len(blocks[n]), "duplicates": transactions - len(blocks[n])})
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]interface{}{"successfulUserOps": total, "blocks": len(blocks), "uniquePublicKeys": len(global), "duplicateKeyOccurrencesWithinBlock": duplicates, "perBlock": perBlock})
}
