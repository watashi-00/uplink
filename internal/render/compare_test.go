package render

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uplink/internal/check"
)

func sampleReport() *check.Report {
	return &check.Report{
		Schema:     1,
		Version:    "test",
		StartedAt:  time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
		DurationMS: 3200,
		Network: check.NetworkInfo{
			Interface: "Wi-Fi",
			LocalIP:   "192.168.1.42",
			Gateway:   "192.168.1.1",
			PublicIP:  "203.0.113.10",
			IPv6:      false,
		},
		Results: []check.Result{
			{ID: check.CheckDNS, Title: "DNS resolution", Status: check.StatusPass, Score: 100, Message: "fast",
				Metrics: []check.Metric{{Label: "System", Value: "12 ms"}}},
			{ID: check.CheckLatency, Title: "Latency & jitter", Status: check.StatusPass, Score: 96, Message: "stable",
				Metrics: []check.Metric{{Label: "Jitter", Value: "2.0 ms"}, {Label: "Loss", Value: "0%"}}},
			{ID: check.CheckTLS, Title: "TLS handshake", Status: check.StatusPass, Score: 100, Message: "ok"},
		},
		Summary: check.Summary{Score: 92.5, Grade: "A", Verdict: "healthy", Cause: check.CauseHealthy, Pass: 3},
		Gateway: &check.GatewayInfo{Address: "192.168.1.1", Source: "icmp", Stats: check.Stats{Avg: 2.1, Loss: 0, Jitter: 0.5}},
	}
}

func TestCompareDetectsRegressionsAndMetricChanges(t *testing.T) {
	before := sampleReport()
	after := sampleReport()
	after.StartedAt = before.StartedAt.Add(time.Hour)
	after.Results = append([]check.Result(nil), before.Results...)
	after.Results[1] = check.Result{
		ID: check.CheckLatency, Title: "Latency & jitter", Status: check.StatusWarn, Score: 55, Message: "jittery",
		Metrics: []check.Metric{{Label: "Jitter", Value: "32.0 ms"}, {Label: "Loss", Value: "0%"}, {Label: "Gateway", Value: "4.0 ms"}},
		Issues:  []check.Issue{{Check: check.CheckLatency, Severity: check.StatusWarn, Message: "Jitter is high"}},
	}
	after.Results = append(after.Results, check.Result{ID: check.CheckWiFi, Title: "Wi-Fi link", Status: check.StatusWarn, Score: 70})
	after.Summary.Score = 71.3
	after.Summary.Grade = "B-"
	after.Summary.Cause = check.CauseWireless

	diff := Compare(before, after)
	if diff.ScoreDelta != -21.2 {
		t.Errorf("score delta = %v, want -21.2", diff.ScoreDelta)
	}
	if !diff.HasRegression {
		t.Error("expected HasRegression")
	}
	if diff.HasImprovement {
		t.Error("unexpected HasImprovement")
	}

	var latency, wifi *CheckDiff
	for i := range diff.Checks {
		switch diff.Checks[i].ID {
		case check.CheckLatency:
			latency = &diff.Checks[i]
		case check.CheckWiFi:
			wifi = &diff.Checks[i]
		}
	}
	if latency == nil {
		t.Fatal("latency diff missing")
	}
	if latency.ScoreChange != "-41.0" {
		t.Errorf("latency score change = %q, want -41.0", latency.ScoreChange)
	}
	if !strings.Contains(latency.StatusChange, "regressed") {
		t.Errorf("latency status change = %q", latency.StatusChange)
	}
	if !latency.MessageChange {
		t.Error("expected message change on latency")
	}
	states := map[string]string{}
	for _, m := range latency.Metrics {
		states[m.Label] = m.State
		if m.Label == "Jitter" && (m.Before != "2.0 ms" || m.After != "32.0 ms (32.0 ms)") && m.After != "32.0 ms" {
			t.Errorf("jitter before/after = %q -> %q", m.Before, m.After)
		}
	}
	if states["Jitter"] != "changed" || states["Gateway"] != "added" {
		t.Errorf("metric states = %v", states)
	}
	if wifi == nil || wifi.Before != nil || wifi.After == nil {
		t.Errorf("wifi diff = %+v", wifi)
	}

	var cause *FieldDiff
	for i := range diff.Fields {
		if diff.Fields[i].Label == "Likely cause" {
			cause = &diff.Fields[i]
		}
	}
	if cause == nil || cause.Before != check.CauseHealthy || cause.After != check.CauseWireless {
		t.Errorf("cause field diff = %+v", cause)
	}

	var out bytes.Buffer
	PlainCompare(&out, diff)
	text := out.String()
	for _, want := range []string{"report comparison", "Latency & jitter", "regressed", "wireless-link"} {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Errorf("plain compare output missing %q:\n%s", want, text)
		}
	}

	var jsonBuf bytes.Buffer
	if err := CompareJSON(&jsonBuf, diff); err != nil {
		t.Fatalf("CompareJSON: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsed); err != nil {
		t.Fatalf("compare JSON invalid: %v", err)
	}
}

func TestCompareIdenticalReportsNoDiffs(t *testing.T) {
	r := sampleReport()
	diff := Compare(r, sampleReport())
	if len(diff.Checks) != 0 {
		t.Errorf("identical reports produced check diffs: %+v", diff.Checks)
	}
	if len(diff.Fields) != 0 {
		t.Errorf("identical reports produced field diffs: %+v", diff.Fields)
	}
	if diff.ScoreDelta != 0 {
		t.Errorf("score delta = %v", diff.ScoreDelta)
	}
	var out bytes.Buffer
	PlainCompare(&out, diff)
	if !strings.Contains(out.String(), "No per-check differences") {
		t.Errorf("expected no-differences message, got:\n%s", out.String())
	}
}

func TestCompareImprovement(t *testing.T) {
	before := sampleReport()
	before.Results[2].Status = check.StatusFail
	before.Results[2].Score = 0
	after := sampleReport()
	diff := Compare(before, after)
	if !diff.HasImprovement || diff.HasRegression {
		t.Errorf("improvement flags = %v/%v", diff.HasImprovement, diff.HasRegression)
	}
	found := false
	for _, c := range diff.Checks {
		if c.ID == check.CheckTLS {
			found = true
			if !strings.Contains(c.StatusChange, "improved") || c.ScoreChange != "+100.0" {
				t.Errorf("tls diff = %+v", c)
			}
		}
	}
	if !found {
		t.Error("TLS diff missing")
	}
}

func TestLoadReportRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.json")
	data, err := json.Marshal(sampleReport())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadReport(path)
	if err != nil {
		t.Fatalf("LoadReport: %v", err)
	}
	if got.Summary.Grade != "A" || len(got.Results) != len(sampleReport().Results) {
		t.Errorf("round trip lost data: %+v", got)
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReport(bad); err == nil {
		t.Error("expected error for invalid JSON")
	}

	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReport(empty); err == nil {
		t.Error("expected error for non-report JSON")
	}

	if _, err := LoadReport(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("expected error for missing file")
	}
}

func TestPlainReportShowsCauseAndSoak(t *testing.T) {
	r := sampleReport()
	r.Soak = &check.SoakInfo{Iterations: 12, IntervalMS: 5000, DurationMS: 60000, TotalLoss: 1.7, WorstAtMS: 25000, WorstLatency: 88, WorstLoss: 10, DNSChecks: 12, DNSFailures: 1, TCPChecks: 12,
		Samples: []check.SoakSample{{AtMS: 0, Latency: 20, Score: 100}, {AtMS: 5000, Latency: 30, Score: 90}, {AtMS: 10000, Latency: 90, Loss: 50, Score: 30}, {AtMS: 15000, Latency: 25, Score: 98}}}
	r.Results = append(r.Results, check.Result{ID: check.CheckStability, Title: "Link stability", Status: check.StatusWarn, Message: "Instability observed", Issues: []check.Issue{{Check: check.CheckStability, Severity: check.StatusWarn, Message: "The Wi-Fi band changed 1 time(s) during the run."}}})
	r.Stability = []check.LinkEvent{{AtMS: 4200, Kind: "band", From: "5 GHz", To: "2.4 GHz"}}
	r.Network.WiFi = &check.WiFiInfo{SSID: "HomeNet", Band: "5 GHz", Channel: 149, RSSI: -57, PHYRate: 780, BSSID: "a4:2b:8c:11:22:33"}
	r.Summary.Score = 78.4
	r.Summary.Grade = "B"
	r.Summary.Cause = check.CauseWireless
	r.Summary.Evidence = []string{"Wi-Fi: Wi-Fi signal is weak (-78 dBm, poor).", "Gateway 192.168.1.1: 0% loss, 2.1 ms avg, 0.5 ms jitter (icmp)"}

	var out bytes.Buffer
	Plain(&out, r)
	text := out.String()
	for _, want := range []string{"Likely cause", "wireless link", "FIRST HOP", "LINK TIMELINE", "5 GHz → 2.4 GHz", "SOAK", "Worst 60s window", "Health timeline", "Wi-Fi · HomeNet"} {
		if !strings.Contains(text, want) {
			t.Errorf("plain report missing %q:\n%s", want, text)
		}
	}
}
