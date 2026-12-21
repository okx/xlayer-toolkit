package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/okx/adventure/bench"
)

func init() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags)
}

const (
	FlagConfigFile = "config-file"
	FlagContract   = "contract"
	FlagScenario   = "scenario"
	FlagRouter     = "router"
	FlagToken      = "token"
)

var (
	configPath      string
	contractAddr    string
	gaslessScenario string
	routerAddr      string
	tokenAddr       string
	schemeFlag      string
	pqCount         int
	pqKeys          int
	pqOut           string
)

func main() {
	rootCmd := &cobra.Command{
		Use:   "adventure",
		Short: "X Layer stress testing tool for ERC20 and Native Token",
		Long:  `A command-line tool for stress testing X Layer with ERC20 token and Native token transfers.`,
	}

	rootCmd.AddCommand(
		stabilityInitCmd(),
		stabilityBenchCmd(),
		stabilitySummaryCmd(),
		erc20InitCmd(),
		erc20BenchCmd(),
		uniInitCmd(),
		uniBenchCmd(),
		gaslessInitCmd(),
		gaslessBenchCmd(),
		hybridInitCmd(),
		hybridBenchCmd(),
		nativeInitCmd(),
		nativeBenchCmd(),
		simulatorInitCmd(),
		IOBenchCmd(),
		FibBenchCmd(),
		CreateBenchCmd(),
		pqVectorsCmd(),
		precompileInitCmd(),
		precompileBenchCmd(),
		precompileStatusCmd(),
	)

	if err := rootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func uniInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "uni-init <amount>",
		Short: "Deploy Uniswap v4, create an ETH/ERC20 pool, and provision benchmark accounts",
		Long: `Deploy a Uniswap v4 PoolManager, settlement routers, and an ERC20; initialize an
ETH/ERC20 pool with liquidity; then fund every benchmark account with native gas and a large token
balance plus swap-router allowance.

Amount is the native-token funding per benchmark account and must end with ETH.

Example:
  adventure uni-init 10ETH -f ./testdata/config.json`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}
			if err := bench.UniInit(args[0], configPath); err != nil {
				fmt.Printf("Uniswap v4 initialization failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	return cmd
}

func uniBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "uni-bench",
		Short: "Run a Uniswap v4 swap TPS benchmark",
		Long: `Continuously submit exact-input ERC20-to-ETH swaps through the v4 swap router using
the configured benchmark accounts. Run uni-init first and pass its SwapRouter and ERC20 addresses.

Example:
  adventure uni-bench -f ./testdata/config.json --router 0xRouter --token 0xToken`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}
			if routerAddr == "" {
				fmt.Println("Error: Swap router address (--router) is required")
				os.Exit(1)
			}
			if tokenAddr == "" {
				fmt.Println("Error: ERC20 address (--token) is required")
				os.Exit(1)
			}
			if err := bench.UniBench(configPath, routerAddr, tokenAddr); err != nil {
				fmt.Printf("Uniswap v4 benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	cmd.Flags().StringVar(&routerAddr, FlagRouter, "", "Uniswap v4 swap router address from uni-init")
	cmd.Flags().StringVar(&tokenAddr, FlagToken, "", "ERC20 address from uni-init")
	return cmd
}

func simulatorInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "simulator-init",
		Short: "Initialize accounts for IO benchmark",
		Long: `Initialize accounts for IO benchmark.
Example:
  adventure simulator-init 100ETH -f ./testdata/config.json`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.SimulatorInit(args[0], configPath); err != nil {
				fmt.Printf("ERC20 initialization failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")

	return cmd
}

func IOBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "io-bench",
		Short: "Run io benchmark",
		Long: `Run io benchmark.

Example:
  adventure io-bench -f ./testdata/config.json.`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.IOBench(configPath); err != nil {
				fmt.Printf("ERC20 benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	return cmd
}

func FibBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fib-bench",
		Short: "Run io benchmark",
		Long: `Run io benchmark.

Example:
  adventure fib-bench -f ./testdata/config.json.`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.FibBench(configPath); err != nil {
				fmt.Printf("fib benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	return cmd
}

// CreateBench
func CreateBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create-bench",
		Short: "Run io benchmark",
		Long: `Run io benchmark.

Example:
  adventure create-bench -f ./testdata/config.json.`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.CreateBench(configPath); err != nil {
				fmt.Printf("fib benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	return cmd
}

func erc20InitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "erc20-init <amount>",
		Short: "Deploy ERC20 and BatchTransfer contracts, distribute tokens",
		Long: `Deploy ERC20 contract, BatchTransfer contract, and distribute tokens to accounts.

Amount format: Must end with 'ETH' suffix, e.g., '1ETH', '0.01ETH', '100ETH'

Example:
  adventure erc20-init 100ETH -f ./testdata/config.json`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.Erc20Init(args[0], configPath); err != nil {
				fmt.Printf("ERC20 initialization failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")

	return cmd
}

func erc20BenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "erc20-bench",
		Short: "Run ERC20 transfer benchmark",
		Long: `Run ERC20 token transfer stress test using configuration file.

Example:
  adventure erc20-bench -f ./testdata/config.json --contract 0x1234...`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}
			if contractAddr == "" {
				fmt.Println("Error: Contract address (--contract) is required")
				os.Exit(1)
			}

			if err := bench.Erc20Bench(configPath, contractAddr); err != nil {
				fmt.Printf("ERC20 benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	cmd.Flags().StringVar(&contractAddr, FlagContract, "", "ERC20 contract address")

	return cmd
}

func gaslessInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gasless-init",
		Short: "Deploy an ERC20, distribute it, and register its transfer as gasless",
		Long: `Deploy an ERC20 and distribute tokens to the benchmark accounts. On the local devnet (chain id
195) it also registers that ERC20 as a gasless transfer token on the whitelist predeploy (enabling
gasless globally), using the built-in devnet owner key. On 1952 / 196 registration is skipped — the
benchmark token must already be whitelisted on-chain.

Requires senderPrivateKey (funded deployer) in the config file.

Example:
  adventure gasless-init -f ./testdata/config.json`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.GaslessInit(configPath); err != nil {
				fmt.Printf("Gasless initialization failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")

	return cmd
}

func gaslessBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gasless-bench",
		Short: "Run zero-gas-price (gasless) ERC20 transfer benchmark",
		Long: `Run a gasless (zero-gas-price) ERC20 stress test for one scenario (approve | transfer), as legacy
txs. The token must already be a gasless-whitelisted token (via gasless-init on devnet, or
pre-registered on 1952 / 196), or the node rejects the zero-priced txs.

Token addresses come from the config file (tokenApprove / tokenTransfer / approveSpender). Passing
--contract overrides both token addresses (the devnet path, used by the Makefile).

Example:
  adventure gasless-bench -f ./testdata/config.json --scenario transfer --contract 0x1234...`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.GaslessBench(configPath, contractAddr, gaslessScenario); err != nil {
				fmt.Printf("Gasless benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	cmd.Flags().StringVar(&contractAddr, FlagContract, "", "ERC20 address override for both approve/transfer tokens (devnet)")
	cmd.Flags().StringVar(&gaslessScenario, FlagScenario, "transfer", "Gasless scenario: approve | transfer")

	return cmd
}

func hybridInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hybrid-init <amount>",
		Short: "Provision accounts for the hybrid (gasless + normal ERC20) benchmark",
		Long: `Deploy an ERC20, distribute native gas AND the ERC20 to every benchmark account, and (on the local
devnet, chain id 195) register the ERC20 as a gasless transfer token. Accounts end up able to send
both a zero-gas-price gasless transfer and a normal, gas-paying ERC20 transfer of that token.

Amount format: Must end with 'ETH' suffix, e.g., '1ETH', '100ETH' (native gas per account).

Example:
  adventure hybrid-init 10000ETH -f ./testdata/config.json`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.HybridInit(args[0], configPath); err != nil {
				fmt.Printf("Hybrid initialization failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")

	return cmd
}

func hybridBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hybrid-bench",
		Short: "Run the alternating gasless + normal ERC20 transfer benchmark",
		Long: `Run a hybrid stress test that interleaves, across the benchmark accounts, one zero-gas-price
(gasless) ERC20 transfer and one normal, gas-paying ERC20 transfer of the same token. The token must
already be gasless-whitelisted (via hybrid-init on devnet, or pre-registered on 1952 / 196).

The token comes from the config file (tokenTransfer); passing --contract overrides it (the devnet
path). On 1952 / 196 set tokenTransfer in config and omit --contract.

Example:
  adventure hybrid-bench -f ./testdata/config.json --contract 0x1234...`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.HybridBench(configPath, contractAddr); err != nil {
				fmt.Printf("Hybrid benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	cmd.Flags().StringVar(&contractAddr, FlagContract, "", "ERC20 token override (devnet); defaults to config tokenTransfer")

	return cmd
}

func nativeInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "native-init <amount>",
		Short: "Deploy BatchTransfer contract and distribute native tokens",
		Long: `Deploy BatchTransfer contract and distribute native tokens to accounts.

Amount format: Must end with 'ETH' suffix, e.g., '1ETH', '0.01ETH', '100ETH'

Example:
  adventure native-init 100ETH -f ./testdata/config.json`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.NativeInit(args[0], configPath); err != nil {
				fmt.Printf("Native token initialization failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")

	return cmd
}

func nativeBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "native-bench",
		Short: "Run native token transfer benchmark",
		Long: `Run native token transfer stress test using configuration file.

Example:
  adventure native-bench -f ./testdata/config.json`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}

			if err := bench.NativeBench(configPath); err != nil {
				fmt.Printf("Native token benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}

	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")

	return cmd
}

func pqVectorsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pq-vectors",
		Short: "Generate signed ML-DSA-65 / SLH-DSA vectors for the precompile benchmark",
		Long: `Sign deterministic test vectors with the xlayer-sdk Go PQC SDK and write them to
testdata/pq-vectors-<scheme>.json (or --out). Every vector is verified before it is written.

Example:
  adventure pq-vectors --scheme slh-dsa --count 16`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if err := bench.GeneratePQVectors(schemeFlag, pqCount, pqOut); err != nil {
				fmt.Printf("pq-vectors failed: %v\n", err)
				os.Exit(1)
			}
		},
	}
	cmd.Flags().StringVar(&schemeFlag, "scheme", "ml-dsa", "Signature scheme: ml-dsa or slh-dsa")
	cmd.Flags().IntVar(&pqCount, "count", 16, "Number of keys/vectors to generate")
	cmd.Flags().StringVar(&pqOut, "out", "", "Output file (default testdata/pq-vectors-<scheme>.json)")
	return cmd
}

func precompileInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "precompile-init <amount>",
		Short: "Prepare the ML-DSA / SLH-DSA precompile benchmark",
		Long: `Check the PQ precompile is live, fund the bench accounts, deploy PQAccount and register keys.
Signs the vectors itself with the xlayer-sdk Go PQC SDK; no vector file is needed.

Example:
  adventure precompile-init 10ETH --scheme ml-dsa -f ./testdata/config.json`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}
			if err := bench.PrecompileInit(args[0], configPath, schemeFlag, pqKeys); err != nil {
				fmt.Printf("precompile initialization failed: %v\n", err)
				os.Exit(1)
			}
		},
	}
	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	cmd.Flags().StringVar(&schemeFlag, "scheme", "", "Signature scheme: ml-dsa or slh-dsa (default: precompileParams.scheme)")
	cmd.Flags().IntVar(&pqKeys, "keys", 0, "Number of PQ keys to register (default: precompileParams.keys, else 16)")
	return cmd
}

func precompileBenchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "precompile-bench",
		Short: "Stress test the ML-DSA / SLH-DSA precompile through the PQAccount contract",
		Long: `Send PQAccount verification txs, each verifying a post-quantum signature via the precompile.

Example:
  adventure precompile-bench --scheme slh-dsa -f ./testdata/config.json`,
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}
			if err := bench.PrecompileBench(configPath, schemeFlag); err != nil {
				fmt.Printf("precompile benchmark failed: %v\n", err)
				os.Exit(1)
			}
		},
	}
	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	cmd.Flags().StringVar(&schemeFlag, "scheme", "", "Signature scheme: ml-dsa or slh-dsa (default: precompileParams.scheme)")
	return cmd
}

func precompileStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "precompile-status",
		Short: "Show how many PQ signatures PQAccount has verified on-chain",
		Run: func(cmd *cobra.Command, args []string) {
			if configPath == "" {
				fmt.Println("Error: Config file (-f) is required")
				os.Exit(1)
			}
			if err := bench.PrecompileStatus(configPath); err != nil {
				fmt.Printf("precompile status failed: %v\n", err)
				os.Exit(1)
			}
		},
	}
	cmd.Flags().StringVarP(&configPath, FlagConfigFile, "f", "", "Path to the benchmark configuration file")
	return cmd
}

func stabilityInitCmd() *cobra.Command {
	var config string
	cmd := &cobra.Command{Use: "stability-init", Short: "Provision the mixed testnet workload and resume its deployment journal", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return bench.StabilityInit(ctx, config)
	}}
	cmd.Flags().StringVarP(&config, "config-file", "f", "", "Mixed testnet JSON")
	_ = cmd.MarkFlagRequired("config-file")
	return cmd
}
func stabilitySummaryCmd() *cobra.Command {
	var dir string
	cmd := &cobra.Command{Use: "stability-summary", Short: "Rebuild summary.json from the latest stability metrics session (offline)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error { return bench.StabilitySummary(dir) }}
	cmd.Flags().StringVar(&dir, "output", "", "Directory containing metrics-*.jsonl")
	_ = cmd.MarkFlagRequired("output")
	return cmd
}

func stabilityBenchCmd() *cobra.Command {
	var check bool
	var config, output string
	cmd := &cobra.Command{
		Use:   "stability-bench",
		Short: "Run mixed stability traffic on devnet or a bounded testnet session",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if check {
				return bench.StabilityCheck(ctx, config)
			}
			return bench.StabilityBench(ctx, config, output)
		},
	}
	cmd.Flags().StringVarP(&config, "config-file", "f", "", "Benchmark JSON including stability settings")
	cmd.Flags().BoolVar(&check, "check", false, "Read-only testnet preflight")
	cmd.Flags().StringVar(&output, "output", "testdata/artifacts/metrics", "Directory for rotated JSONL metrics")
	_ = cmd.MarkFlagRequired("config-file")
	return cmd
}
