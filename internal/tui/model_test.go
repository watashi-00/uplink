package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"uplink/internal/check"
)

func demoReport() *check.Report {
	rep := &check.Report{
		Schema:     1,
		Version:    "test",
		StartedAt:  time.Now().Add(-12 * time.Second),
		FinishedAt: time.Now(),
		DurationMS: 12000,
		Host:       check.HostInfo{Hostname: "demo-host", OS: "windows", Arch: "amd64"},
		Network: check.NetworkInfo{
			Interface: "Wi-Fi", LocalIP: "192.168.1.10", Gateway: "192.168.1.1",
			PublicIP: "203.0.113.9", Country: "BR", Colo: "GRU", IPv6: true,
		},
	}
	for _, def := range check.Definitions {
		res := check.Result{
			ID: def.ID, Title: def.Title, Category: def.Category,
			Status: check.StatusPass, Score: 92,
			Message: "Everything looks good on this stage.",
			Metrics: []check.Metric{
				{Label: "Throughput", Value: "123.4 Mbps"},
				{Label: "Latency", Value: "18.2 ms", Hint: "p95 24 ms"},
			},
			Samples:  []float64{12, 14, 13, 18, 16, 21, 17, 15, 19, 14},
			Duration: time.Second,
		}
		if def.ID == check.CheckUpload {
			res.Status = check.StatusWarn
			res.Score = 55
			res.Message = "Upload speed is below the expected range."
			res.Issues = []check.Issue{{
				Check: def.ID, Severity: check.StatusWarn,
				Message: "Upload speed is low (3.2 Mbps).",
				Hint:    "Slow upload hurts video calls and cloud backups.",
			}}
		}
		rep.Results = append(rep.Results, res)
	}
	rep.Summary = check.Summary{
		Score: 88, Grade: "A-", Verdict: "The connection works well, with a few rough edges.",
		Pass: 9, Warn: 1,
		Issues: []check.Issue{{
			Check: check.CheckUpload, Severity: check.StatusWarn,
			Message: "Upload speed is low (3.2 Mbps).",
			Hint:    "Slow upload hurts video calls and cloud backups.",
		}},
	}
	return rep
}

func TestViewFitsTerminal(t *testing.T) {
	sizes := [][2]int{{120, 40}, {100, 30}, {90, 24}, {70, 20}, {50, 16}, {30, 10}, {100, 16}, {96, 16}}
	for _, size := range sizes {
		m := New("test", check.Options{}, nil)
		m.width, m.height, m.ready = size[0], size[1], true
		m.report = demoReport()
		m.finished = true
		m.results = map[string]check.Result{}
		for _, res := range m.report.Results {
			m.results[res.ID] = res
		}
		m.elapsed = 12 * time.Second
		m.displayScore = 88

		for cursor := 0; cursor <= len(check.Definitions); cursor++ {
			m.cursor = cursor
			view := m.View()
			if strings.TrimSpace(view) == "" {
				t.Fatalf("%dx%d: empty view", size[0], size[1])
			}
			if lines := strings.Split(view, "\n"); len(lines) > size[1] {
				t.Fatalf("%dx%d cursor %d: view has %d lines, terminal has %d",
					size[0], size[1], cursor, len(lines), size[1])
			}
			for _, line := range strings.Split(view, "\n") {
				if w := lipgloss.Width(line); w > size[0] {
					t.Fatalf("%dx%d cursor %d: line width %d exceeds terminal: %q",
						size[0], size[1], cursor, w, line)
				}
			}
		}
	}
}

func denseReport() *check.Report {
	rep := demoReport()
	rep.Host.Hostname = "a-very-long-workstation-hostname.internal.example"
	rep.Network.Interface = "Wi-Fi 6E (MediaTek MT7921 Wireless LAN Card)"
	rep.Network.WiFi = &check.WiFiInfo{SSID: "A Rather Long Network Name", Band: "5 GHz", Channel: 149, RSSI: -71, PHYRate: 1201}
	rep.Summary.Score = 47
	rep.Summary.Grade = "D"
	rep.Summary.Verdict = "The connection works, but several stages are struggling. Start with the wireless link and the DNS resolver, then re-run the validation to confirm whether the operator path recovers."
	rep.Summary.Cause = check.CauseWireless
	rep.Summary.Evidence = []string{
		"Wi-Fi: Wi-Fi signal is weak (-78 dBm, poor). The adapter reported frequent retries and the PHY rate collapsed from 1201 Mbps to 54 Mbps during the run.",
		"The Wi-Fi band changed 2 time(s) during the run (5 GHz → 2.4 GHz) and the largest latency spike within 5 s was 412.7 ms.",
		"Gateway 192.168.1.1: 0% loss, 2.1 ms avg, 0.5 ms jitter (icmp)",
	}
	longHint := "Slow upload hurts video calls and cloud backups. Check whether another device on the same link is saturating the uplink, move closer to the access point, or ask your provider about the plan's upload rate."
	issue := check.Issue{
		Check: check.CheckUpload, Severity: check.StatusFail,
		Message: "Upload speed is low (3.2 Mbps) and the sustained transfer stalled for 12 seconds after an unbroken https://speed.cloudflare.com/__down?bytes=250000000000000000000000000000 request.",
		Hint:    longHint,
	}
	rep.Summary.Issues = append(rep.Summary.Issues, issue)
	for i := range rep.Results {
		res := &rep.Results[i]
		res.Message = res.Message + " Sustained transfer stalled after an unbroken https://speed.cloudflare.com/__down?bytes=250000000000000000000000000000 measurement and never recovered within the configured timeout."
		res.Metrics = append(res.Metrics,
			check.Metric{Label: "Cloudflare (1.1.1.1)", Value: "1234.5 ms avg · 4/4 ok · max 1500.0 ms · score 42", Hint: longHint},
			check.Metric{Label: "A very long metric label that overflows", Value: "https://speed.cloudflare.com/__down?bytes=250000000000000000000000000000"},
			check.Metric{Label: "Note", Value: ""},
		)
		res.Issues = append(res.Issues, issue, issue, issue, issue)
		if res.ID == check.CheckUpload {
			res.Status = check.StatusFail
			res.Score = 0
		}
	}
	return rep
}

func TestViewFitsTerminalWithDenseContent(t *testing.T) {
	sizes := [][2]int{{120, 40}, {100, 30}, {90, 24}, {70, 20}, {50, 16}, {30, 10}, {100, 16}, {96, 16}, {97, 17}, {40, 12}, {39, 11}}
	for _, size := range sizes {
		for _, state := range []string{"finished", "running", "help"} {
			m := New("test", check.Options{}, nil)
			m.width, m.height, m.ready = size[0], size[1], true
			rep := denseReport()
			m.elapsed = 12 * time.Second
			m.displayScore = 47
			if state == "running" {
				m.report = nil
				m.results = map[string]check.Result{}
				m.running = check.CheckUpload
				m.progress[check.CheckUpload] = 0.62
				m.notes[check.CheckUpload] = "Uploading to speed.cloudflare.com through a long note that should be clipped cleanly"
			} else {
				m.report = rep
				m.finished = true
				m.results = map[string]check.Result{}
				for _, res := range rep.Results {
					m.results[res.ID] = res
				}
				m.help = state == "help"
			}
			maxCursor := len(check.Definitions)
			if state == "help" {
				maxCursor = 0
			}
			for cursor := 0; cursor <= maxCursor; cursor++ {
				m.cursor = cursor
				view := m.View()
				if strings.TrimSpace(view) == "" {
					t.Fatalf("%s %dx%d cursor %d: empty view", state, size[0], size[1], cursor)
				}
				lines := strings.Split(view, "\n")
				if len(lines) > size[1] {
					t.Fatalf("%s %dx%d cursor %d: view has %d lines, terminal has %d",
						state, size[0], size[1], cursor, len(lines), size[1])
				}
				for _, line := range lines {
					if w := lipgloss.Width(line); w > size[0] {
						t.Fatalf("%s %dx%d cursor %d: line width %d exceeds terminal: %q",
							state, size[0], size[1], cursor, w, line)
					}
				}
			}
		}
	}
}

func TestHelpAndNarrow(t *testing.T) {
	m := New("test", check.Options{}, nil)
	m.width, m.height, m.ready = 72, 22, true
	m.report = demoReport()
	m.finished = true
	m.help = true
	view := m.View()
	if !strings.Contains(view, "KEYBOARD") {
		t.Fatalf("help overlay not rendered: %q", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(line) > m.width {
			t.Fatalf("help line too wide: %q", line)
		}
	}
}

func TestLiveModelFlow(t *testing.T) {
	m := New("test", check.Options{}, nil)
	m.width, m.height, m.ready = 110, 32, true

	progress := check.Event{Type: check.EventProgress, ID: check.CheckDNS, Progress: 0.4, Note: "1.1.1.1 · github.com"}
	m.handleEvent(progress)
	if m.running != check.CheckDNS || m.progress[check.CheckDNS] != 0.4 {
		t.Fatalf("progress was not applied: %+v", m)
	}
	if m.cursor != 1+indexOf(check.CheckDNS) {
		t.Fatalf("follow mode did not move the cursor: %d", m.cursor)
	}

	res := check.Result{ID: check.CheckDNS, Title: "DNS resolution", Category: "Names", Status: check.StatusPass, Score: 90}
	done := check.Event{Type: check.EventResult, ID: check.CheckDNS, Result: &res}
	m.handleEvent(done)
	if m.results[check.CheckDNS].Status != check.StatusPass {
		t.Fatal("result was not stored")
	}

	report := demoReport()
	m.handleEvent(check.Event{Type: check.EventDone, Report: report})
	if !m.finished || m.report == nil {
		t.Fatal("done event did not finish the model")
	}
	if m.cursor != 1+indexOf(check.CheckUpload) {
		t.Fatalf("expected first warning to be selected, cursor=%d", m.cursor)
	}
}
