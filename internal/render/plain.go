// Package render prints reports for non-interactive use.
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"uplink/internal/check"
)

var (
	styleBrand = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7C5CFF"))
	styleTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#E5E7EB"))
	styleDim   = lipgloss.NewStyle().Foreground(lipgloss.Color("#8B8B9E"))
	stylePass  = lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399")).Bold(true)
	styleWarn  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FBBF24")).Bold(true)
	styleFail  = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171")).Bold(true)
	styleSkip  = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
	styleCyan  = lipgloss.NewStyle().Foreground(lipgloss.Color("#22D3EE"))
	styleRed   = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171")).Bold(true)
)

func statusStyle(s check.Status) lipgloss.Style {
	switch s {
	case check.StatusPass:
		return stylePass
	case check.StatusWarn:
		return styleWarn
	case check.StatusFail:
		return styleFail
	default:
		return styleSkip
	}
}

// JSON writes the report as indented JSON.
func JSON(w io.Writer, report *check.Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

// Plain writes a readable, copy-friendly report.
func Plain(w io.Writer, report *check.Report) {
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s  %s\n", styleBrand.Render("UPLINK"), styleDim.Render("end-to-end internet validation"))
	host := report.Host.Hostname
	if host == "" {
		host = "unknown host"
	}
	fmt.Fprintf(w, "  %s\n", styleDim.Render(fmt.Sprintf(
		"v%s · %s · %s/%s · %s",
		report.Version, host, report.Host.OS, report.Host.Arch,
		report.StartedAt.Format("2006-01-02 15:04:05"),
	)))
	if report.Network.Interface != "" || report.Network.LocalIP != "" {
		line := strings.TrimSpace(strings.Join(nonEmpty(
			report.Network.Interface, report.Network.LocalIP,
			prefix("gateway ", report.Network.Gateway),
		), " · "))
		fmt.Fprintf(w, "  %s\n", styleDim.Render(line))
	}
	if wifi := report.Network.WiFi; wifi != nil {
		bits := nonEmpty(wifi.SSID, wifi.Band)
		if wifi.Channel > 0 {
			bits = append(bits, fmt.Sprintf("ch %d", wifi.Channel))
		}
		if wifi.RSSI != 0 {
			bits = append(bits, fmt.Sprintf("%d dBm (%s)", wifi.RSSI, wifi.Quality()))
		}
		if wifi.PHYRate > 0 {
			bits = append(bits, check.FormatMbps(wifi.PHYRate)+" PHY")
		}
		if wifi.BSSID != "" {
			bits = append(bits, wifi.BSSID)
		}
		if len(bits) > 0 {
			fmt.Fprintf(w, "  %s\n", styleDim.Render("Wi-Fi · "+strings.Join(bits, " · ")))
		}
	}

	lastCategory := ""
	for _, res := range report.Results {
		if res.Category != lastCategory {
			lastCategory = res.Category
			fmt.Fprintf(w, "\n  %s\n", styleDim.Render(strings.ToUpper(res.Category)))
		}
		icon := statusStyle(res.Status).Render(res.Status.Icon())
		status := statusStyle(res.Status).Render(fmt.Sprintf("%-4s", res.Status.Label()))
		score := ""
		if res.Status != check.StatusSkip && check.Definition(res.ID).Weight > 0 {
			score = styleDim.Render(fmt.Sprintf("%3.0f", res.Score))
		}
		fmt.Fprintf(w, "  %s %-22s %s %s\n", icon, styleTitle.Render(res.Title), status, score)
		if res.Message != "" {
			fmt.Fprintf(w, "    %s\n", styleDim.Render(res.Message))
		}
		if res.Error != "" {
			fmt.Fprintf(w, "    %s\n", styleRed.Render(res.Error))
		}
		for _, metric := range res.Metrics {
			label := fmt.Sprintf("%-21s", metric.Label)
			line := fmt.Sprintf("    %s %s", styleDim.Render(label), metric.Value)
			if metric.Hint != "" {
				line += styleDim.Render("  · " + metric.Hint)
			}
			fmt.Fprintln(w, line)
		}
		fmt.Fprintln(w)
	}

	s := report.Summary
	fmt.Fprintf(w, "  %s\n", styleDim.Render("SUMMARY"))
	fmt.Fprintf(w, "  %s %s   %s   %s\n",
		styleTitle.Render("Score"),
		styleBrand.Render(fmt.Sprintf("%.0f/100", s.Score)),
		scoreBar(s.Score, 24),
		statusStyle(gradeStatus(s.Score)).Render("Grade "+s.Grade),
	)
	fmt.Fprintf(w, "  %s\n", s.Verdict)
	if s.Cause != "" {
		fmt.Fprintf(w, "  %s %s\n", styleDim.Render("Likely cause"), causeLabel(s.Cause))
		for _, ev := range s.Evidence {
			fmt.Fprintf(w, "    %s\n", styleDim.Render("· "+ev))
		}
	}
	fmt.Fprintf(w, "  %s\n", styleDim.Render(fmt.Sprintf(
		"%d passed · %d warnings · %d failed · %d skipped · %.1fs",
		s.Pass, s.Warn, s.Fail, s.Skip, float64(report.DurationMS)/1000,
	)))

	if len(s.Issues) > 0 {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("ISSUES"))
		for _, issue := range s.Issues {
			fmt.Fprintf(w, "  %s %s\n", statusStyle(issue.Severity).Render(issue.Severity.Icon()), issue.Message)
			if issue.Hint != "" {
				fmt.Fprintf(w, "    %s\n", styleDim.Render("↳ "+issue.Hint))
			}
		}
	}

	if gw := report.Gateway; gw != nil {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("FIRST HOP"))
		fmt.Fprintf(w, "  %-16s %s\n", styleDim.Render("Gateway"), gw.Address)
		fmt.Fprintf(w, "  %-16s %s avg · %s jitter · %s max · %.0f%% loss (%s)\n",
			styleDim.Render("Probe"), check.FormatMS(gw.Stats.Avg), check.FormatMS(gw.Stats.Jitter),
			check.FormatMS(gw.Stats.Max), gw.Stats.Loss, gw.Source)
	}

	if len(report.Stability) > 0 {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("LINK TIMELINE"))
		for i, ev := range report.Stability {
			if i >= 10 {
				fmt.Fprintf(w, "  %s\n", styleDim.Render(fmt.Sprintf("… and %d more events", len(report.Stability)-i)))
				break
			}
			fmt.Fprintf(w, "  +%-6s %s\n", check.FormatDurationMS(ev.AtMS), describeLinkEvent(ev))
		}
	}

	if soak := report.Soak; soak != nil {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("SOAK"))
		fmt.Fprintf(w, "  %-22s %d rounds every %s over %s\n",
			styleDim.Render("Watch"), soak.Iterations, check.FormatMS(float64(soak.IntervalMS)), check.FormatDurationMS(soak.DurationMS))
		if soak.WorstAtMS > 0 || soak.WorstLatency > 0 || soak.WorstLoss > 0 {
			fmt.Fprintf(w, "  %-22s +%s · %s avg · %.0f%% loss\n",
				styleDim.Render("Worst 60s window"), check.FormatDurationMS(soak.WorstAtMS),
				check.FormatMS(soak.WorstLatency), soak.WorstLoss)
		}
		fmt.Fprintf(w, "  %-22s %.1f%% total probe loss\n", styleDim.Render("Loss"), soak.TotalLoss)
		if soak.DNSChecks > 0 {
			fmt.Fprintf(w, "  %-22s %d/%d failed\n", styleDim.Render("DNS lookups"), soak.DNSFailures, soak.DNSChecks)
		}
		if soak.TCPChecks > 0 {
			fmt.Fprintf(w, "  %-22s %d/%d failed\n", styleDim.Render("TCP handshakes"), soak.TCPFailures, soak.TCPChecks)
		}
		writeSparkline(w, soak.Samples)
	}

	if report.Network.PublicIP != "" {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render(fmt.Sprintf(
			"Public egress %s %s", report.Network.PublicIP,
			strings.TrimSpace(report.Network.Country+" "+report.Network.Colo),
		)))
	}
	fmt.Fprintln(w)
}

func causeLabel(cause string) string {
	switch cause {
	case check.CauseWireless:
		return styleWarn.Render("wireless link") + styleDim.Render(" — fix Wi-Fi signal, band steering or roaming first")
	case check.CauseLocal:
		return styleWarn.Render("local network") + styleDim.Render(" — the first hop drops or jitters probes")
	case check.CauseISP:
		return styleFail.Render("ISP path") + styleDim.Render(" — the first hop is clean but wider connectivity fails")
	case check.CauseDNS:
		return styleWarn.Render("DNS") + styleDim.Render(" — names fail to resolve while transport works")
	case check.CauseHealthy:
		return stylePass.Render("healthy") + styleDim.Render(" — nothing points at a broken layer")
	default:
		return styleDim.Render(cause)
	}
}

func describeLinkEvent(ev check.LinkEvent) string {
	kind := ev.Kind
	if kind == "" {
		kind = "change"
	}
	switch kind {
	case "band":
		return fmt.Sprintf("%s switched %s → %s", styleWarn.Render("band"), ev.From, ev.To)
	case "bssid":
		return fmt.Sprintf("%s roamed %s → %s", styleWarn.Render("access point"), ev.From, ev.To)
	case "channel":
		return fmt.Sprintf("%s changed %s → %s", styleWarn.Render("channel"), ev.From, ev.To)
	case "ssid":
		return fmt.Sprintf("%s changed %s → %s", styleWarn.Render("network"), ev.From, ev.To)
	default:
		return fmt.Sprintf("%s %s → %s", kind, ev.From, ev.To)
	}
}

// writeSparkline renders the soak score timeline as a compact text sparkline.
func writeSparkline(w io.Writer, samples []check.SoakSample) {
	if len(samples) < 2 {
		return
	}
	const bars = 40
	if len(samples) > bars {
		// Bucket the timeline down to 40 points by averaging groups.
		buckets := make([]check.SoakSample, 0, bars)
		for i := 0; i < bars; i++ {
			from := i * len(samples) / bars
			to := (i + 1) * len(samples) / bars
			if to <= from {
				to = from + 1
			}
			var sum check.SoakSample
			n := 0
			for _, s := range samples[from:to] {
				sum.Latency += s.Latency
				sum.Score += s.Score
				sum.Loss += s.Loss
				n++
			}
			if n > 0 {
				sum.Latency /= float64(n)
				sum.Score /= float64(n)
				sum.Loss /= float64(n)
			}
			buckets = append(buckets, sum)
		}
		samples = buckets
	}
	glyphs := []rune("▁▂▃▄▅▆▇█")
	var b strings.Builder
	for _, s := range samples {
		score := check.Clamp(s.Score, 0, 100)
		idx := int(score / 100 * float64(len(glyphs)-1))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(glyphs) {
			idx = len(glyphs) - 1
		}
		style := stylePass
		switch {
		case score < 40:
			style = styleFail
		case score < 75:
			style = styleWarn
		}
		b.WriteString(style.Render(string(glyphs[idx])))
	}
	fmt.Fprintf(w, "  %-22s %s\n", styleDim.Render("Health timeline"), b.String())
}

func scoreBar(score float64, width int) string {
	filled := int(check.Clamp(score/100*float64(width), 0, float64(width)))
	style := stylePass
	switch {
	case score < 60:
		style = styleFail
	case score < 80:
		style = styleWarn
	}
	return style.Render(strings.Repeat("█", filled)) + styleSkip.Render(strings.Repeat("░", width-filled))
}

func gradeStatus(score float64) check.Status {
	switch {
	case score >= 80:
		return check.StatusPass
	case score >= 60:
		return check.StatusWarn
	default:
		return check.StatusFail
	}
}

func prefix(p, v string) string {
	if v == "" {
		return ""
	}
	return p + v
}

func nonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
