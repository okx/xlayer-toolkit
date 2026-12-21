package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestConfigFlags(t *testing.T) {
	for _, cmd := range []*cobra.Command{
		uniInitCmd(), uniBenchCmd(), simulatorInitCmd(), IOBenchCmd(), FibBenchCmd(), CreateBenchCmd(),
		erc20InitCmd(), erc20BenchCmd(), gaslessInitCmd(), gaslessBenchCmd(), hybridInitCmd(),
		hybridBenchCmd(), nativeInitCmd(), nativeBenchCmd(), precompileInitCmd(), precompileBenchCmd(),
		precompileStatusCmd(), stabilityInitCmd(), stabilityBenchCmd(),
	} {
		f := cmd.Flags().Lookup(FlagConfigFile)
		if f == nil || f.Shorthand != "f" || f.Usage == "" {
			t.Errorf("%s: missing config option", cmd.Name())
		}
	}
}

func TestStabilityCLIRequiresInput(t *testing.T) {
	for _, cmd := range []*cobra.Command{stabilityInitCmd(), stabilityBenchCmd(), stabilitySummaryCmd()} {
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "required") {
			t.Errorf("%s: %v", cmd.Name(), err)
		}
	}
}

func TestSupervisorFlagFormat(t *testing.T) {
	cmd := stabilityBenchCmd()
	dir := filepath.Join(t.TempDir(), "run with spaces")
	config := filepath.Join(dir, "config.json")
	if err := cmd.ParseFlags([]string{"--config-file=" + config, "--output=" + dir}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{FlagConfigFile: config, "output": dir} {
		if got, err := cmd.Flags().GetString(name); err != nil || got != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
	if cmd.Flags().Changed("check") || cmd.Flags().NArg() != 0 {
		t.Fatal("an extra argument was parsed")
	}
}
