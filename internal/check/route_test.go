package check

import (
	"strings"
	"testing"
)

func TestParseTracertWindowsEnglish(t *testing.T) {
	hops := parseTraceOutput(readFixture(t, "tracert_windows_en.txt"))
	if len(hops) != 9 {
		t.Fatalf("hops = %d, want 9: %+v", len(hops), hops)
	}
	if hops[0].TTL != 1 || hops[0].Host != "192.168.100.1" || len(hops[0].RTTs) != 3 {
		t.Errorf("hop 1 = %+v", hops[0])
	}
	if hops[2].TTL != 3 || hops[2].Host != "" || hops[2].Lost != 3 || len(hops[2].RTTs) != 0 {
		t.Errorf("hop 3 (timeout) = %+v", hops[2])
	}
	if hops[8].Host != "1.1.1.1" || hops[8].Lost != 0 {
		t.Errorf("hop 9 = %+v", hops[8])
	}
	a := analyzeTrace(hops, "1.1.1.1")
	if !a.reached || a.destIndex != 8 {
		t.Errorf("analysis not reached: %+v", a)
	}
	if a.destLoss != 0 || a.lossStart != -1 {
		t.Errorf("unexpected loss: %+v", a)
	}
	if a.silentHops != 1 {
		t.Errorf("silent hops = %d, want 1", a.silentHops)
	}
}

func TestParseTracertLocalizedPartialLoss(t *testing.T) {
	hops := parseTraceOutput(readFixture(t, "tracert_windows_ptbr.txt"))
	if len(hops) != 5 {
		t.Fatalf("hops = %d, want 5: %+v", len(hops), hops)
	}
	if hops[2].Lost != 3 || hops[2].Host != "" {
		t.Errorf("hop 3 = %+v, want 3 lost without host", hops[2])
	}
	if hops[4].Host != "1.1.1.1" || hops[4].Lost != 1 || len(hops[4].RTTs) != 2 {
		t.Errorf("hop 5 = %+v", hops[4])
	}
	a := analyzeTrace(hops, "1.1.1.1")
	if !a.reached || a.destIndex != 4 {
		t.Fatalf("analysis = %+v", a)
	}
	if a.lossStart != 4 {
		t.Errorf("lossStart = %d, want 4 (loss begins at the destination)", a.lossStart)
	}
	if got := hops[a.lossStart].lossPct(); got < 33 || got > 34 {
		t.Errorf("loss pct = %v, want ~33.3", got)
	}
}

func TestParseTracerouteUnix(t *testing.T) {
	hops := parseTraceOutput(readFixture(t, "traceroute_unix.txt"))
	if len(hops) != 5 {
		t.Fatalf("hops = %d, want 5: %+v", len(hops), hops)
	}
	if hops[0].Host != "192.168.1.1" || len(hops[0].RTTs) != 2 {
		t.Errorf("hop 1 = %+v", hops[0])
	}
	if hops[1].Lost != 2 || hops[1].Host != "" {
		t.Errorf("hop 2 = %+v", hops[1])
	}
	if hops[4].Host != "1.1.1.1" || hops[4].Lost != 0 {
		t.Errorf("hop 5 = %+v", hops[4])
	}
	a := analyzeTrace(hops, "1.1.1.1")
	// Isolated silent hops before a clean destination are rate limiting, not
	// end-to-end loss.
	if !a.reached || a.destLoss != 0 || a.lossStart != -1 {
		t.Errorf("analysis = %+v", a)
	}
	if a.silentHops != 2 {
		t.Errorf("silent hops = %d, want 2", a.silentHops)
	}
}

func TestAnalyzeTraceFindsFirstLossyHopInSuffix(t *testing.T) {
	hops := []routeHop{
		{TTL: 1, Host: "192.168.1.1", RTTs: []float64{2, 3, 2}},
		{TTL: 2, Lost: 3},
		{TTL: 3, Host: "10.0.0.1", RTTs: []float64{9}, Lost: 1},
		{TTL: 4, Host: "1.1.1.1", RTTs: []float64{20}, Lost: 2},
	}
	a := analyzeTrace(hops, "1.1.1.1")
	if !a.reached || a.lossStart != 1 {
		t.Fatalf("analysis = %+v, want lossStart 1", a)
	}
	if got := hopLabel(hops[a.lossStart]); got != "hop 2 (no reply)" {
		t.Errorf("loss hop label = %q", got)
	}
	if a.destLoss < 66 || a.destLoss > 67 {
		t.Errorf("dest loss = %v, want ~66.7", a.destLoss)
	}
}

func TestAnalyzeTraceUnreached(t *testing.T) {
	hops := []routeHop{
		{TTL: 1, Host: "192.168.1.1", RTTs: []float64{2, 3}},
		{TTL: 2, Lost: 3},
	}
	a := analyzeTrace(hops, "1.1.1.1")
	if a.reached || a.lastReply != 0 {
		t.Errorf("analysis = %+v", a)
	}
}

func TestBuildRouteResultHealthy(t *testing.T) {
	hops := parseTraceOutput(readFixture(t, "tracert_windows_en.txt"))
	res := buildRouteResult(hops, 1500, true, "8.8.8.8", 1500)
	if res.ID != CheckRoute {
		t.Errorf("id = %q", res.ID)
	}
	if res.Status != StatusPass {
		t.Errorf("status = %q, message = %q", res.Status, res.Message)
	}
	if !strings.Contains(res.Message, "no destination loss") || !strings.Contains(res.Message, "matches the interface MTU") {
		t.Errorf("message = %q", res.Message)
	}
	if len(res.Issues) != 0 {
		t.Errorf("unexpected issues: %+v", res.Issues)
	}
	labels := map[string]string{}
	for _, m := range res.Metrics {
		labels[m.Label] = m.Value
	}
	if labels["Path MTU"] != "1500 bytes" || labels["Hops"] != "9 hops" || labels["Target"] != "1.1.1.1" {
		t.Errorf("metrics = %v", labels)
	}
}

func TestBuildRouteResultLowPMTUWarns(t *testing.T) {
	res := buildRouteResult(nil, 1492, true, "8.8.8.8", 1500)
	if res.Status != StatusWarn {
		t.Errorf("status = %q, want warn", res.Status)
	}
	if len(res.Issues) != 1 || !strings.Contains(res.Issues[0].Message, "1492 bytes") {
		t.Errorf("issues = %+v", res.Issues)
	}
	if res.Score != 60 {
		t.Errorf("score = %v", res.Score)
	}
}

func TestBuildRouteResultDestinationLossWarns(t *testing.T) {
	hops := parseTraceOutput(readFixture(t, "tracert_windows_ptbr.txt"))
	res := buildRouteResult(hops, 1500, true, "8.8.8.8", 1500)
	if res.Status != StatusWarn {
		t.Errorf("status = %q, want warn", res.Status)
	}
	if len(res.Issues) != 1 || !strings.Contains(res.Issues[0].Message, "loss starts at hop 5 (1.1.1.1)") {
		t.Errorf("issues = %+v", res.Issues)
	}
}

func TestBuildRouteResultNoToolsSkips(t *testing.T) {
	res := buildRouteResult(nil, 0, false, "", 1500)
	if res.Status != StatusSkip {
		t.Errorf("status = %q, want skip", res.Status)
	}
	if res.Score != 0 {
		t.Errorf("score = %v, want 0", res.Score)
	}
	if len(res.Metrics) != 2 || res.Metrics[1].Label != "Path MTU" || res.Metrics[1].Value != "not measured" {
		t.Errorf("metrics = %+v", res.Metrics)
	}
	if res.Metrics[0].Label != "Trace" || res.Metrics[0].Value != "not run" {
		t.Errorf("trace metric = %+v", res.Metrics[0])
	}
}

func TestTTLReplyRegex(t *testing.T) {
	yes := []string{
		"Reply from 8.8.8.8: bytes=1472 time=18ms TTL=118",
		"64 bytes from 8.8.8.8: icmp_seq=1 ttl=118 time=14.2 ms",
		"64 bytes from 1.1.1.1: icmp_seq=0 hlim=58 time=12.3 ms",
	}
	for _, s := range yes {
		if !ttlReplyRe.MatchString(s) {
			t.Errorf("expected TTL match in %q", s)
		}
	}
	no := []string{
		"Packet needs to be fragmented but DF set.",
		"O pacote precisa ser fragmentado, mas DF definido.",
		"Request timed out.",
		"ping: local error: message too long, mtu=1492",
	}
	for _, s := range no {
		if ttlReplyRe.MatchString(s) {
			t.Errorf("unexpected TTL match in %q", s)
		}
	}
}
