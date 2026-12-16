package check

import (
	"testing"
	"time"
)

func TestAggregateSoak(t *testing.T) {
	samples := []SoakSample{
		{AtMS: 1000, Latency: 20, Loss: 0, Score: 100},
		{AtMS: 6000, Latency: 30, Loss: 0, Score: 95},
		{AtMS: 11000, Latency: 40, Loss: 50, Score: 70},
		{AtMS: 16000, Latency: 100, Loss: 0, Score: 60},
		{AtMS: 21000, Latency: 25, Loss: 0, Score: 98},
	}
	agg := aggregateSoak(samples)
	if agg.Min != 20 || agg.Max != 100 {
		t.Errorf("min/max = %v/%v, want 20/100", agg.Min, agg.Max)
	}
	if agg.Median != 30 {
		t.Errorf("median = %v, want 30", agg.Median)
	}
	if agg.Avg != 43 {
		t.Errorf("avg = %v, want 43", agg.Avg)
	}
	if agg.RoundCount != 5 {
		t.Errorf("rounds = %d, want 5", agg.RoundCount)
	}
}

func TestAggregateSoakEmpty(t *testing.T) {
	agg := aggregateSoak(nil)
	if agg.RoundCount != 0 || agg.Median != 0 || agg.P95 != 0 {
		t.Errorf("empty aggregate = %+v", agg)
	}
}

func TestWorstWindow(t *testing.T) {
	samples := []SoakSample{
		{AtMS: 0, Latency: 20, Score: 100},
		{AtMS: 10000, Latency: 25, Score: 98},
		{AtMS: 20000, Latency: 20, Score: 95},
		{AtMS: 30000, Latency: 30, Score: 95},
		{AtMS: 40000, Latency: 90, Loss: 50, Score: 40},
		{AtMS: 50000, Latency: 90, Loss: 50, Score: 40},
		{AtMS: 55000, Latency: 90, Loss: 50, Score: 40},
		{AtMS: 60000, Latency: 90, Loss: 50, Score: 40},
		{AtMS: 62000, Latency: 90, Loss: 50, Score: 40},
		{AtMS: 75000, Latency: 25, Score: 100},
		{AtMS: 90000, Latency: 20, Score: 100},
	}
	at, lat, loss, score, ok := worstWindow(samples, 60*time.Second)
	if !ok {
		t.Fatal("expected a worst window")
	}
	if at != 30000 {
		t.Errorf("worst window start = %d, want 30000", at)
	}
	if score != 56.4 {
		t.Errorf("worst score = %v, want 56.4", score)
	}
	if loss != 35.7 {
		t.Errorf("worst loss = %v, want 35.7", loss)
	}
	if lat != 72.1 {
		t.Errorf("worst latency = %v, want 72.1", lat)
	}
}

func TestWorstWindowShortWatch(t *testing.T) {
	samples := []SoakSample{
		{AtMS: 0, Latency: 20, Score: 100},
		{AtMS: 5000, Latency: 80, Loss: 100, Score: 0},
	}
	_, _, loss, score, ok := worstWindow(samples, 10*time.Second)
	if !ok {
		t.Fatal("expected a window for a short watch")
	}
	if score != 50 || loss != 50 {
		t.Errorf("score=%v loss=%v, want 50/50", score, loss)
	}
}

func TestWorstWindowEmpty(t *testing.T) {
	if _, _, _, _, ok := worstWindow(nil, time.Minute); ok {
		t.Fatal("expected no window for empty samples")
	}
}

func TestSoakReportStructure(t *testing.T) {
	// A duration of 1ms should finish immediately and still produce a full,
	// finalized report with soak metadata.
	report := RunSoak(t.Context(), SoakOptions{
		Interval: 10 * time.Millisecond,
		Duration: time.Millisecond,
		Timeout:  300 * time.Millisecond,
	}, func(Event) {})
	if report == nil {
		t.Fatal("RunSoak returned nil")
	}
	if report.Soak == nil {
		t.Fatal("report.Soak is nil")
	}
	if report.Soak.DurationMS < 0 {
		t.Errorf("duration = %d", report.Soak.DurationMS)
	}
	if report.Summary.Grade == "" || report.Summary.Verdict == "" {
		t.Errorf("report was not finalized: %+v", report.Summary)
	}
	for _, id := range []string{CheckLatency, CheckDNS, CheckTCP, CheckStability} {
		found := false
		for _, res := range report.Results {
			if res.ID == id {
				found = true
			}
		}
		if !found {
			t.Errorf("soak report missing %s result", id)
		}
	}
}

func TestDiagnoseAttribution(t *testing.T) {
	t.Run("healthy", func(t *testing.T) {
		report := &Report{
			Results: []Result{
				{ID: CheckDNS, Status: StatusPass, Score: 100},
				{ID: CheckLatency, Status: StatusPass, Score: 100, Message: "good"},
				{ID: CheckWiFi, Status: StatusSkip},
			},
			Gateway: &GatewayInfo{Address: "192.168.1.1", Source: "icmp", Stats: Stats{Avg: 2, Loss: 0}},
		}
		byID := map[string]Result{}
		for _, r := range report.Results {
			byID[r.ID] = r
		}
		cause, evidence := diagnose(report, byID)
		if cause != CauseHealthy {
			t.Errorf("cause = %q, want healthy", cause)
		}
		if len(evidence) == 0 {
			t.Error("expected evidence for healthy report")
		}
	})

	t.Run("wireless", func(t *testing.T) {
		report := &Report{
			Results: []Result{
				{ID: CheckWiFi, Status: StatusWarn, Issues: []Issue{{Message: "Wi-Fi signal is weak (-78 dBm, poor)."}}},
				{ID: CheckStability, Status: StatusWarn, Issues: []Issue{{Message: "The Wi-Fi band changed 2 time(s) during the run (5 GHz → 2.4 GHz)."}}},
				{ID: CheckLatency, Status: StatusWarn, Message: "jitter"},
			},
			Gateway: &GatewayInfo{Address: "192.168.1.1", Source: "icmp", Stats: Stats{Avg: 3, Loss: 0}},
		}
		byID := map[string]Result{}
		for _, r := range report.Results {
			byID[r.ID] = r
		}
		cause, evidence := diagnose(report, byID)
		if cause != CauseWireless {
			t.Errorf("cause = %q, want wireless-link", cause)
		}
		if len(evidence) < 2 {
			t.Errorf("evidence = %v, want at least 2 items", evidence)
		}
	})

	t.Run("local gateway", func(t *testing.T) {
		report := &Report{
			Results: []Result{
				{ID: CheckLatency, Status: StatusWarn, Message: "jitter"},
			},
			Gateway: &GatewayInfo{Address: "192.168.1.1", Source: "icmp", Stats: Stats{Avg: 5, Jitter: 25, Loss: 8}},
		}
		byID := map[string]Result{"latency": report.Results[0]}
		cause, _ := diagnose(report, byID)
		if cause != CauseLocal {
			t.Errorf("cause = %q, want local-network", cause)
		}
	})

	t.Run("dns only", func(t *testing.T) {
		report := &Report{
			Results: []Result{
				{ID: CheckDNS, Status: StatusFail, Issues: []Issue{{Message: "DNS is not resolving names."}}},
			},
			Gateway: &GatewayInfo{Address: "192.168.1.1", Stats: Stats{Avg: 2, Loss: 0}},
		}
		byID := map[string]Result{"dns": report.Results[0]}
		cause, _ := diagnose(report, byID)
		if cause != CauseDNS {
			t.Errorf("cause = %q, want dns", cause)
		}
	})

	t.Run("isp path", func(t *testing.T) {
		report := &Report{
			Results: []Result{
				{ID: CheckTLS, Status: StatusFail, Message: "TLS handshake failed."},
			},
			Gateway: &GatewayInfo{Address: "192.168.1.1", Stats: Stats{Avg: 2, Loss: 0}},
		}
		byID := map[string]Result{"tls": report.Results[0]}
		cause, _ := diagnose(report, byID)
		if cause != CauseISP {
			t.Errorf("cause = %q, want isp-path", cause)
		}
	})
}

func TestFinalizeSetsCauseAndEvidence(t *testing.T) {
	report := &Report{}
	for _, def := range Definitions {
		res := Result{ID: def.ID, Status: StatusPass, Score: 100}
		if def.ID == CheckUpload {
			res.Status = StatusFail
			res.Score = 0
			res.Issues = []Issue{{Check: def.ID, Severity: StatusFail, Message: "upload broken"}}
		}
		report.Results = append(report.Results, res)
	}
	report.Gateway = &GatewayInfo{Address: "192.168.1.1", Source: "icmp", Stats: Stats{Avg: 2, Loss: 0}}
	finalize(report)
	if report.Summary.Cause != CauseISP {
		t.Errorf("cause = %q, want isp-path", report.Summary.Cause)
	}
	if len(report.Summary.Evidence) == 0 {
		t.Error("expected evidence")
	}
}
