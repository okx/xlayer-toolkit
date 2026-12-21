package bench

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Bucket by millisecond rather than retaining every receipt during long soaks.
type latencyHistogram map[int64]uint64

func (h latencyHistogram) record(seconds float64) {
	h[int64(math.Ceil(seconds*1000))]++
}

func (h latencyHistogram) percentiles() (*float64, *float64) {
	if len(h) == 0 {
		return nil, nil
	}
	keys := make([]int64, 0, len(h))
	var total uint64
	for ms, n := range h {
		keys = append(keys, ms)
		total += n
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var p95 *float64
	var seen uint64
	for _, ms := range keys {
		seen += h[ms]
		seconds := float64(ms) / 1000
		if p95 == nil && seen*100 >= total*95 {
			p95 = &seconds
		}
		if seen*100 >= total*99 {
			return p95, &seconds
		}
	}
	return nil, nil
}

type stabilitySummary struct {
	Status       string    `json:"status"`
	Started      time.Time `json:"startedAt"`
	Through      time.Time `json:"observedThrough"`
	Duration     float64   `json:"durationSeconds"`
	SendDuration float64   `json:"sendDurationSeconds"`
	Target       float64   `json:"targetTPS"`
	SubmittedTPS float64   `json:"submittedTPS"`
	ConfirmedTPS float64   `json:"confirmedTPS"`
	stabilityCount
	Pending     uint64                    `json:"pending"`
	SuccessRate *float64                  `json:"successRatePercent"`
	AvgLatency  *float64                  `json:"avgLatencySeconds"`
	P95         *float64                  `json:"p95LatencySeconds"`
	P99         *float64                  `json:"p99LatencySeconds"`
	AvgGas      *float64                  `json:"avgGasUsed"`
	RPCPauses   uint64                    `json:"rpcPauses"`
	ByKind      map[string]stabilityCount `json:"byKind"`
}

func businessCounts(counts []stabilityCount) stabilityCount {
	var sum stabilityCount
	for i, c := range counts {
		if i == stabilityRefill {
			continue
		}
		sum.Submitted += c.Submitted
		sum.Successful += c.Successful
		sum.Failed += c.Failed
		sum.GasUsed += c.GasUsed
		sum.CalldataBytes += c.CalldataBytes
		sum.LatencySeconds += c.LatencySeconds
		sum.MaxLatencySeconds = math.Max(sum.MaxLatencySeconds, c.MaxLatencySeconds)
	}
	return sum
}

func ratio(n, d float64) *float64 {
	if d == 0 {
		return nil
	}
	x := n / d
	return &x
}

func (s *stabilitySummary) calculate(counts []stabilityCount) {
	s.stabilityCount = businessCounts(counts)
	s.ByKind = make(map[string]stabilityCount)
	for k, c := range counts {
		if c.Submitted > 0 {
			s.ByKind[stabilityNames[k]] = c
		}
	}
	resolved := s.Successful + s.Failed
	s.Pending = s.Submitted - resolved
	s.Duration = s.Through.Sub(s.Started).Seconds()
	if s.SendDuration <= 0 {
		s.SendDuration = s.Duration
	}
	if s.SendDuration > 0 {
		s.SubmittedTPS = float64(s.Submitted) / s.SendDuration
	}
	if s.Duration > 0 {
		s.ConfirmedTPS = float64(s.Successful) / s.Duration
	}
	s.SuccessRate = ratio(float64(s.Successful)*100, float64(resolved))
	s.AvgLatency = ratio(s.LatencySeconds, float64(resolved))
	s.AvgGas = ratio(float64(s.GasUsed), float64(resolved))
}

func metric(v *float64, unit string) string {
	if v == nil {
		return "N/A"
	}
	return fmt.Sprintf("%.3f%s", *v, unit)
}

func (s stabilitySummary) printTo(w io.Writer) {
	var kinds []string
	for k := range s.ByKind {
		if k != "refill" {
			kinds = append(kinds, k)
		}
	}
	sort.Strings(kinds)
	fmt.Fprintf(w, "\n========== Benchmark Summary ==========\nStatus          %s\nWorkload        %s\nDuration        %.2fs (sending %.2fs)\nTarget TPS      %.2f\nSubmitted TPS   %.2f\nConfirmed TPS   %.2f\nSubmitted       %d\nSuccessful      %d\nFailed          %d\nPending         %d\nSuccess rate    %s (resolved)\nAvg latency     %s\nP95 latency     %s\nP99 latency     %s\nMax latency     %.3fs\nAvg gas used    %s\nTotal gas used  %d\nRPC pauses      %d\n=======================================\n",
		s.Status, strings.Join(kinds, ", "), s.Duration, s.SendDuration, s.Target, s.SubmittedTPS, s.ConfirmedTPS, s.Submitted, s.Successful, s.Failed, s.Pending, metric(s.SuccessRate, "%"), metric(s.AvgLatency, "s"), metric(s.P95, "s"), metric(s.P99, "s"), s.MaxLatencySeconds, metric(s.AvgGas, ""), s.GasUsed, s.RPCPauses)
}

func (s stabilitySummary) publish(dir string) error {
	s.printTo(os.Stdout)
	return writeMixed(filepath.Join(dir, "summary.json"), s)
}

type stabilityProgress struct {
	at     time.Time
	counts stabilityCount
}

func (p *stabilityProgress) report(w io.Writer, now time.Time, counts []stabilityCount, target float64) {
	seconds := now.Sub(p.at).Seconds()
	if seconds <= 0 {
		return
	}
	c := businessCounts(counts)
	fmt.Fprintf(w, "[%.1fs] target=%.2f submittedTPS=%.2f confirmedTPS=%.2f successful=%d failed=%d pending=%d\n",
		seconds, target, float64(c.Submitted-p.counts.Submitted)/seconds, float64(c.Successful-p.counts.Successful)/seconds, c.Successful, c.Failed, c.Submitted-c.Successful-c.Failed)
	p.at, p.counts = now, c
}

// Read only aggregate fields. Older files have neither percentiles nor send duration.
type summaryEvent struct {
	Event    string    `json:"event"`
	Time     time.Time `json:"time"`
	Started  time.Time `json:"startedAt"`
	Target   float64   `json:"targetTPS"`
	Settings struct {
		Initial float64 `json:"initialTPS"`
	} `json:"settings"`
	Counts       []stabilityCount `json:"counts"`
	Error        string           `json:"error"`
	Remaining    int              `json:"remaining"`
	Pauses       *uint64          `json:"rpcPauses"`
	SendDuration float64          `json:"sendDurationSeconds"`
	P95          *float64         `json:"p95LatencySeconds"`
	P99          *float64         `json:"p99LatencySeconds"`
}
type summaryReader struct {
	summary stabilitySummary
	counts  []stabilityCount
}

func (r *summaryReader) consume(e summaryEvent) error {
	if e.Event == "start" {
		*r = summaryReader{summary: stabilitySummary{Status: "incomplete", Started: e.Time, Target: e.Settings.Initial}}
		return nil
	}
	if e.Event == "rpc_pause" {
		r.summary.RPCPauses++
		return nil
	}
	if e.Event != "block" && e.Event != "stop" && e.Event != "progress" {
		return nil
	}
	if len(e.Counts) == 0 || len(e.Counts) > stabilityKinds || e.Time.IsZero() {
		return errors.New("invalid metrics snapshot")
	}
	for _, c := range e.Counts {
		if c.Successful > c.Submitted || c.Failed > c.Submitted-c.Successful {
			return errors.New("inconsistent metrics counters")
		}
	}
	r.applySnapshot(e)
	return nil
}

func (r *summaryReader) applySnapshot(e summaryEvent) {
	s := &r.summary
	if !e.Started.IsZero() {
		s.Started = e.Started
	}
	if e.Target > 0 {
		s.Target = e.Target
	}
	if e.Pauses != nil {
		s.RPCPauses = *e.Pauses
	}
	s.Through = e.Time
	s.SendDuration = e.SendDuration
	s.P95, s.P99 = e.P95, e.P99
	r.counts = e.Counts
	s.Status = "incomplete"
	if e.Event == "stop" {
		s.Status = "completed"
		if e.Error != "" || e.Remaining != 0 {
			s.Status = "failed"
		}
		for _, c := range e.Counts {
			if c.Failed != 0 || c.Submitted != c.Successful {
				s.Status = "failed"
			}
		}
	}
}

func (r *summaryReader) read(in io.Reader) error {
	b := bufio.NewReader(in)
	for {
		line, err := b.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if len(line) > 0 {
			if e := r.consumeLine(line, err == io.EOF); e != nil {
				return e
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}

func recoverStabilitySummary(dir string) (stabilitySummary, error) {
	var reader summaryReader
	files, err := filepath.Glob(filepath.Join(dir, "metrics-*.jsonl"))
	if err != nil {
		return stabilitySummary{}, err
	}
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return stabilitySummary{}, err
		}
		err = reader.read(f)
		f.Close()
		if err != nil {
			return stabilitySummary{}, fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
	}
	s := reader.summary
	if len(reader.counts) == 0 || s.Started.IsZero() || !s.Through.After(s.Started) {
		return stabilitySummary{}, errors.New("no timed metrics snapshot for latest run")
	}
	s.calculate(reader.counts)
	return s, nil
}

// StabilitySummary reconstructs the latest session without RPC access or signing inputs.
func StabilitySummary(dir string) error {
	s, err := recoverStabilitySummary(dir)
	if err != nil {
		return err
	}
	return s.publish(dir)
}

func (r *stabilityRunner) logSnapshot(event map[string]interface{}) error {
	s := &r.summary
	s.Through = time.Now().UTC()
	s.Target = r.rate
	s.P95, s.P99 = r.latencies.percentiles()
	event["time"] = s.Through
	event["startedAt"] = s.Started
	event["sendDurationSeconds"] = s.SendDuration
	event["counts"] = r.counts[:r.kindCount()]
	event["targetTPS"] = s.Target
	event["rpcPauses"] = s.RPCPauses
	event["p95LatencySeconds"] = s.P95
	event["p99LatencySeconds"] = s.P99
	return r.log.Write(event)
}

func (r *summaryReader) consumeLine(line []byte, last bool) error {
	var event summaryEvent
	if json.Unmarshal(line, &event) != nil {
		if last {
			return nil
		} // Interrupted final write.
		return errors.New("malformed metrics record")
	}
	return r.consume(event)
}
