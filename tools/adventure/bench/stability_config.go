package bench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/okx/adventure/utils"
)

// StabilityConfig controls a continuous, gas-budgeted mixed workload. Weights are by tx count.
type StabilityConfig struct {
	Testnet             *mixedConfig `json:"testnet,omitempty"`
	ERC20               string       `json:"erc20"`
	Router              string       `json:"router"`
	Token               string       `json:"token"`
	Manager             string       `json:"manager"`
	TargetUtilization   float64      `json:"targetUtilization"`
	WindowBlocks        int          `json:"windowBlocks"`
	Weights             [3]int       `json:"weights"`
	Seed                int64        `json:"seed"`
	InitialTPS          float64      `json:"initialTPS"`
	MaxTPS              float64      `json:"maxTPS"`
	MaxPending          int          `json:"maxPending"`
	MinBalance          string       `json:"minBalance"`
	RefillBalance       string       `json:"refillBalance"`
	DrainTimeoutSeconds int          `json:"drainTimeoutSeconds"`
}

func readStabilityConfig(path string) (utils.TransferConfig, StabilityConfig, error) {
	var base utils.TransferConfig
	s := StabilityConfig{TargetUtilization: .5, WindowBlocks: 30, Weights: [3]int{1, 1, 1}, Seed: 1, InitialTPS: 100, MaxTPS: 3000, MaxPending: 2000, MinBalance: "0.1ETH", RefillBalance: "1ETH", DrainTimeoutSeconds: 300}
	data, err := os.ReadFile(path)
	if err != nil {
		return base, s, err
	}
	var envelope struct {
		Stability json.RawMessage `json:"stability"`
	}
	if err = json.Unmarshal(data, &base); err != nil {
		return base, s, err
	}
	if err = json.Unmarshal(data, &envelope); err != nil {
		return base, s, err
	}
	if len(envelope.Stability) == 0 {
		return base, s, fmt.Errorf("stability configuration is required")
	}
	dec := json.NewDecoder(strings.NewReader(string(envelope.Stability)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&s); err != nil {
		return base, s, err
	}
	if s.Testnet != nil {
		if err := s.Testnet.validate(&base, envelope.Stability); err != nil {
			return base, s, err
		}
	}
	if err := s.validateContracts(base); err != nil {
		return base, s, err
	}
	return base, s, s.validateControls()
}

func (s StabilityConfig) validateContracts(base utils.TransferConfig) error {
	if len(base.Rpc) != 1 || base.Accounts < 1 || base.GasPriceGwei <= 0 || base.GasPriceGwei > 1000 || math.IsNaN(base.GasPriceGwei) || math.IsInf(base.GasPriceGwei, 0) {
		return fmt.Errorf("stability-bench requires one sequencer RPC, accounts > 0 and positive gasPriceGwei")
	}
	if base.PrecompileParams.Scheme != "" && base.PrecompileParams.Scheme != SchemeMLDSA {
		return fmt.Errorf("stability-bench requires ML-DSA-65")
	}
	if base.PrecompileParams.InvalidRatio != 0 {
		return fmt.Errorf("stability-bench requires invalidRatio=0")
	}
	if s.Testnet == nil {
		for name, addr := range map[string]string{"erc20": s.ERC20, "router": s.Router, "token": s.Token, "manager": s.Manager} {
			if !common.IsHexAddress(addr) || common.HexToAddress(addr) == (common.Address{}) {
				return fmt.Errorf("stability.%s must be a nonzero address", name)
			}
		}
		if common.HexToAddress(s.ERC20) == common.HexToAddress(s.Token) {
			return fmt.Errorf("use separate ERC20-transfer and AMM tokens")
		}
	}
	return nil
}

func (s StabilityConfig) validateControls() error {
	total := int64(0)
	for _, w := range s.Weights {
		if w <= 0 || w > 1000000 {
			return fmt.Errorf("each weight must be in [1,1000000]")
		}
		total += int64(w)
	}
	if total == 0 || s.TargetUtilization <= 0 || s.TargetUtilization >= 1 || s.WindowBlocks < 2 || s.WindowBlocks > 300 || s.InitialTPS <= 0 || s.MaxTPS < s.InitialTPS || s.MaxTPS > 100000 || s.MaxPending < 1 || s.DrainTimeoutSeconds < 1 {
		return fmt.Errorf("invalid stability control settings")
	}
	balancePattern := regexp.MustCompile(`^[0-9]+(\.[0-9]{1,18})?ETH$`)
	if !balancePattern.MatchString(s.MinBalance) || !balancePattern.MatchString(s.RefillBalance) {
		return fmt.Errorf("minBalance and refillBalance must be decimal amounts ending in ETH")
	}
	low, err := parseAmountWithETH(s.MinBalance)
	if err != nil {
		return err
	}
	high, err := parseAmountWithETH(s.RefillBalance)
	if err != nil {
		return err
	}
	if high.Cmp(low) <= 0 {
		return fmt.Errorf("refillBalance must exceed minBalance")
	}
	return nil
}

// adjustStabilityTPS uses a weighted block window and caps each correction to avoid oscillation.
func adjustStabilityTPS(current, utilization, target, maximum float64, backlog int) float64 {
	if backlog > 0 {
		return math.Max(1, current*.8)
	}
	if math.Abs(utilization-target) <= .025 {
		return current
	}
	factor := target / math.Max(.01, utilization)
	factor = math.Max(.8, math.Min(1.2, factor))
	return math.Max(1, math.Min(maximum, current*factor))
}
