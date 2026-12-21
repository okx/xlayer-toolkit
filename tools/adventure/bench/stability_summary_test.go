package bench

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSummaryCalculations(t *testing.T) {
	h := latencyHistogram{}
	for i := 1; i <= 100; i++ {
		h.record(float64(i))
	}
	a, b := h.percentiles()
	if *a != 95 || *b != 99 {
		t.Fatal(*a, *b)
	}
	start := time.Unix(100, 0)
	s := stabilitySummary{Started: start, Through: start.Add(20 * time.Second), SendDuration: 10}
	counts := []stabilityCount{{Submitted: 105, Successful: 95, Failed: 5, GasUsed: 1000, LatencySeconds: 200}, {}, {}, {Submitted: 90, Successful: 90}}
	s.calculate(counts)
	if s.SubmittedTPS != 10.5 || s.ConfirmedTPS != 4.75 || s.Pending != 5 || *s.SuccessRate != 95 || *s.AvgLatency != 2 || *s.AvgGas != 10 {
		t.Fatalf("%+v", s)
	}
	progress := stabilityProgress{at: start, counts: stabilityCount{Submitted: 5, Successful: 5}}
	var out bytes.Buffer
	progress.report(&out, start.Add(10*time.Second), counts, 10)
	if !strings.Contains(out.String(), "submittedTPS=10.00 confirmedTPS=9.00") {
		t.Fatal(out.String())
	}
}

func TestRecoverInterruptedLegacySession(t *testing.T) {
	dir := t.TempDir()
	logs := []string{
		`{"event":"start","time":"2026-12-20T07:00:00Z"}
{"event":"stop","time":"2026-12-20T07:01:00Z","counts":[{"submitted":6,"successful":6}]}
{"event":"start","time":"2026-12-21T07:33:52.512708841Z","settings":{"initialTPS":10}}
`,
		`{"event":"rpc_pause"}
{"event":"block","time":"2026-12-21T07:38:50.57323983Z","counts":[{},{},{"submitted":2931,"successful":2924,"gasUsed":681851930,"latencySecondsSum":3644.3871891469985}]}
{"event":"sto`,
	}
	for i, log := range logs {
		if e := os.WriteFile(filepath.Join(dir, []string{"metrics-01.jsonl", "metrics-02.jsonl"}[i]), []byte(log), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if err := StabilitySummary(dir); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s stabilitySummary
	if err = json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Status != "incomplete" || s.Pending != 7 || s.Target != 10 || s.RPCPauses != 1 || s.P95 != nil || s.P99 != nil || s.ConfirmedTPS < 9.81 || s.ConfirmedTPS >= 9.82 || s.ByKind["ml-dsa-65"].Submitted != 2931 {
		t.Fatal(string(raw))
	}
}
func TestSummarySnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	log, err := newStabilityLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	r := stabilityRunner{log: log, rate: 10, latencies: latencyHistogram{500: 1, 1500: 1}, summary: stabilitySummary{Started: time.Now().UTC().Add(-2 * time.Second), SendDuration: 1.0, RPCPauses: 3}}
	r.counts[stabilityPQ] = stabilityCount{Submitted: 2, Successful: 2, LatencySeconds: 2, MaxLatencySeconds: 1.5}
	if err = r.logSnapshot(map[string]interface{}{"event": "stop", "error": "", "remaining": 0}); err != nil {
		t.Fatal(err)
	}
	s, err := recoverStabilitySummary(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != "completed" || s.RPCPauses != 3 || s.SubmittedTPS != 2 || s.P95 == nil || *s.P95 != 1.5 || s.P99 == nil || *s.P99 != 1.5 {
		t.Fatalf("%+v", s)
	}
}
func TestSummaryMissingData(t *testing.T) {
	var r summaryReader
	if err := r.read(strings.NewReader("broken\n")); err == nil {
		t.Fatal("invalid record ignored")
	}
	if _, err := recoverStabilitySummary(t.TempDir()); err == nil {
		t.Fatal("empty directory accepted")
	}
	if err := r.consume(summaryEvent{Time: time.Now(), Event: "stop", Counts: []stabilityCount{{Submitted: 1}}, Remaining: 1}); err != nil {
		t.Fatal(err)
	}
	r.summary.calculate(r.counts)
	if r.summary.Status != "failed" || r.summary.SuccessRate != nil || r.summary.AvgLatency != nil {
		t.Fatal("unresolved receipt considered successful")
	}
}
