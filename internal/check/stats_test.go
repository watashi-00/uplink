package check

import (
	"strings"
	"testing"
)

func TestSummarize(t *testing.T) {
	st := Summarize([]float64{10, 12, 14}, 3)
	if st.Min != 10 || st.Max != 14 || st.Avg != 12 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if st.Jitter != 2 {
		t.Fatalf("jitter = %v, want 2", st.Jitter)
	}
	if st.Loss != 0 {
		t.Fatalf("loss = %v, want 0", st.Loss)
	}
	if st.P95 != 14 {
		t.Fatalf("p95 = %v, want 14", st.P95)
	}

	lossy := Summarize([]float64{10, 20}, 4)
	if lossy.Loss != 50 {
		t.Fatalf("loss = %v, want 50", lossy.Loss)
	}

	empty := Summarize(nil, 5)
	if empty.Recv != 0 || empty.Loss != 100 {
		t.Fatalf("unexpected empty stats: %+v", empty)
	}
}

func TestScoresAreBounded(t *testing.T) {
	cases := []float64{0, 3, 10, 25, 45, 80, 150, 300, 1000}
	for _, v := range cases {
		s := scoreLatency(Stats{Recv: 1, Sent: 1, Avg: v})
		if s < 0 || s > 100 {
			t.Fatalf("latency score out of range for %v: %v", v, s)
		}
		s = scoreThroughput(v)
		if s < 0 || s > 100 {
			t.Fatalf("throughput score out of range for %v: %v", v, s)
		}
		s = scoreBufferbloat(v)
		if s < 0 || s > 100 {
			t.Fatalf("bufferbloat score out of range for %v: %v", v, s)
		}
	}

	if scoreLatency(Stats{Avg: 20, Recv: 10, Sent: 10}) <= scoreLatency(Stats{Avg: 120, Recv: 10, Sent: 10}) {
		t.Fatal("lower latency should score better")
	}
	if scoreThroughput(100) <= scoreThroughput(5) {
		t.Fatal("higher throughput should score better")
	}
}

func TestGrade(t *testing.T) {
	cases := map[float64]string{100: "A+", 90: "A", 75: "B", 60: "C", 50: "D", 10: "F"}
	for score, want := range cases {
		if got := Grade(score); got != want {
			t.Fatalf("Grade(%v) = %v, want %v", score, got, want)
		}
	}
}

func TestVerdictReflectsFailuresAndWarnings(t *testing.T) {
	if got := verdict(96, 0, 0); !strings.Contains(got, "healthy end to end") {
		t.Errorf("clean verdict = %q", got)
	}
	if got := verdict(96, 1, 0); !strings.Contains(got, "minor findings") {
		t.Errorf("warning verdict = %q", got)
	}
	if got := verdict(96, 0, 1); !strings.Contains(got, "failed") {
		t.Errorf("failure verdict = %q", got)
	}
}

func TestFinalizeWeightsAndCounts(t *testing.T) {
	report := &Report{}
	for _, def := range Definitions {
		res := Result{ID: def.ID, Title: def.Title, Category: def.Category, Status: StatusSkip}
		switch def.ID {
		case CheckDNS, CheckLatency, CheckTCP, CheckTLS, CheckWeb:
			res.Status = StatusPass
			res.Score = 100
		case CheckDownload:
			res.Status = StatusPass
			res.Score = 50
		case CheckUpload:
			res.Status = StatusFail
			res.Score = 0
			res.Issues = []Issue{{Check: def.ID, Severity: StatusFail, Message: "upload broken"}}
		}
		report.Results = append(report.Results, res)
	}
	finalize(report)

	// Weights: dns 15 + latency 20 + tcp 15 + tls 10 + web 10 + download 15 + upload 10 = 95
	want := (15*100.0 + 20*100 + 15*100 + 10*100 + 10*100 + 15*50 + 10*0) / 95
	if report.Summary.Score != round1(want) {
		t.Fatalf("score = %v, want %v", report.Summary.Score, round1(want))
	}
	if report.Summary.Fail != 1 || report.Summary.Pass != 6 || report.Summary.Skip != 6 {
		t.Fatalf("unexpected counts: %+v", report.Summary)
	}
	if len(report.Summary.Issues) != 1 {
		t.Fatalf("issues = %d, want 1", len(report.Summary.Issues))
	}
	if report.Summary.Grade == "" || report.Summary.Verdict == "" {
		t.Fatal("expected grade and verdict")
	}
}
