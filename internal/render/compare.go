package render

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"uplink/internal/check"
)

// LoadReport reads a JSON report written by --save or --json.
func LoadReport(path string) (*check.Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var report check.Report
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if report.Schema == 0 && len(report.Results) == 0 {
		return nil, fmt.Errorf("%s is not an uplink report", path)
	}
	return &report, nil
}

// MetricDiff is a changed metric between two runs.
type MetricDiff struct {
	Label  string `json:"label"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	State  string `json:"state"` // "changed", "added", "removed"
}

// CheckDiff is the per-check delta.
type CheckDiff struct {
	ID            string        `json:"id"`
	Title         string        `json:"title"`
	Before        *check.Result `json:"before,omitempty"`
	After         *check.Result `json:"after,omitempty"`
	StatusChange  string        `json:"status_change,omitempty"`
	ScoreChange   string        `json:"score_change,omitempty"`
	MessageChange bool          `json:"message_change,omitempty"`
	Metrics       []MetricDiff  `json:"metrics,omitempty"`
}

// FieldDiff is a before/after pair for a top-level value.
type FieldDiff struct {
	Label  string `json:"label"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// Diff is the comparison of two reports.
type Diff struct {
	Before         *check.Report `json:"before"`
	After          *check.Report `json:"after"`
	Checks         []CheckDiff   `json:"checks"`
	Fields         []FieldDiff   `json:"fields"`
	ScoreDelta     float64       `json:"score_delta"`
	HasRegression  bool          `json:"has_regression"`
	HasImprovement bool          `json:"has_improvement"`
}

func formatMetricValue(m check.Metric) string {
	if m.Hint != "" {
		return m.Value + " (" + m.Hint + ")"
	}
	return m.Value
}

func diffMetrics(before, after []check.Metric) []MetricDiff {
	beforeByLabel := map[string]check.Metric{}
	for _, m := range before {
		beforeByLabel[m.Label] = m
	}
	afterByLabel := map[string]check.Metric{}
	for _, m := range after {
		afterByLabel[m.Label] = m
	}
	var out []MetricDiff
	seen := map[string]bool{}
	for _, m := range after {
		seen[m.Label] = true
		old, ok := beforeByLabel[m.Label]
		if !ok {
			out = append(out, MetricDiff{Label: m.Label, After: formatMetricValue(m), State: "added"})
			continue
		}
		if formatMetricValue(old) != formatMetricValue(m) {
			out = append(out, MetricDiff{Label: m.Label, Before: formatMetricValue(old), After: formatMetricValue(m), State: "changed"})
		}
	}
	for _, m := range before {
		if seen[m.Label] {
			continue
		}
		out = append(out, MetricDiff{Label: m.Label, Before: formatMetricValue(m), State: "removed"})
	}
	return out
}

func statusRank(s check.Status) int {
	switch s {
	case check.StatusFail:
		return 3
	case check.StatusWarn:
		return 2
	case check.StatusPass:
		return 1
	default:
		return 0
	}
}

// Compare diffs two reports check by check, including score, status and metrics.
func Compare(before, after *check.Report) Diff {
	d := Diff{Before: before, After: after}

	beforeByID := map[string]check.Result{}
	for _, r := range before.Results {
		beforeByID[r.ID] = r
	}
	afterByID := map[string]check.Result{}
	for _, r := range after.Results {
		afterByID[r.ID] = r
	}

	seen := map[string]bool{}
	add := func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		b, hasB := beforeByID[id]
		a, hasA := afterByID[id]
		cd := CheckDiff{ID: id, Title: check.Definition(id).Title}
		if hasB {
			copyB := b
			cd.Before = &copyB
		}
		if hasA {
			copyA := a
			cd.After = &copyA
		}
		if cd.Title == "" || cd.Title == id {
			if hasA {
				cd.Title = a.Title
			} else if hasB {
				cd.Title = b.Title
			}
		}
		switch {
		case hasB && hasA && b.Status != a.Status:
			improved := statusRank(a.Status) < statusRank(b.Status)
			arrow := "↓"
			word := "(regressed)"
			if improved {
				arrow = "↑"
				word = "(improved)"
			}
			cd.StatusChange = fmt.Sprintf("%s %s %s %s", b.Status.Label(), arrow, a.Status.Label(), word)
			weighted := check.Definition(id).Weight > 0
			if !improved && statusRank(a.Status) >= 2 && weighted {
				d.HasRegression = true
			}
			if improved && statusRank(b.Status) >= 2 && weighted {
				d.HasImprovement = true
			}
		case !hasB && hasA:
			cd.StatusChange = "added in the newer report (" + a.Status.Label() + ")"
			if statusRank(a.Status) >= 2 && check.Definition(id).Weight > 0 {
				d.HasRegression = true
			}
		case hasB && !hasA:
			cd.StatusChange = "missing from the newer report (" + b.Status.Label() + " before)"
		}
		if hasB && hasA {
			delta := a.Score - b.Score
			if delta != 0 && (check.Definition(id).Weight > 0 || b.Score != 0 || a.Score != 0) {
				cd.ScoreChange = fmt.Sprintf("%+.1f", delta)
			}
			cd.MessageChange = b.Message != a.Message
			cd.Metrics = diffMetrics(b.Metrics, a.Metrics)
		}
		if cd.StatusChange != "" || cd.ScoreChange != "" || cd.MessageChange || len(cd.Metrics) > 0 || !hasA || !hasB {
			d.Checks = append(d.Checks, cd)
		}
	}

	for _, r := range before.Results {
		add(r.ID)
	}
	for _, r := range after.Results {
		add(r.ID)
	}

	field := func(label, b, a string) {
		if b != a {
			d.Fields = append(d.Fields, FieldDiff{Label: label, Before: b, After: a})
		}
	}
	bs, as := before.Summary, after.Summary
	d.ScoreDelta = math.Round((as.Score-bs.Score)*10) / 10
	field("Score", fmt.Sprintf("%.1f (%s)", bs.Score, bs.Grade), fmt.Sprintf("%.1f (%s)", as.Score, as.Grade))
	field("Verdict", bs.Verdict, as.Verdict)
	field("Likely cause", fallbackText(bs.Cause, "n/a"), fallbackText(as.Cause, "n/a"))
	field("Pass / warn / fail / skip",
		fmt.Sprintf("%d / %d / %d / %d", bs.Pass, bs.Warn, bs.Fail, bs.Skip),
		fmt.Sprintf("%d / %d / %d / %d", as.Pass, as.Warn, as.Fail, as.Skip))
	field("Network interface", before.Network.Interface, after.Network.Interface)
	field("Local IP", before.Network.LocalIP, after.Network.LocalIP)
	field("Gateway", before.Network.Gateway, after.Network.Gateway)
	field("Public IP", before.Network.PublicIP, after.Network.PublicIP)
	field("Egress", strings.TrimSpace(before.Network.Country+" "+before.Network.Colo), strings.TrimSpace(after.Network.Country+" "+after.Network.Colo))
	field("IPv6", fmt.Sprintf("%v", before.Network.IPv6), fmt.Sprintf("%v", after.Network.IPv6))
	field("Wi-Fi", wifiLine(before.Network.WiFi), wifiLine(after.Network.WiFi))
	field("Gateway probe", gatewayLine(before.Gateway), gatewayLine(after.Gateway))
	field("Link events", fmt.Sprintf("%d", len(before.Stability)), fmt.Sprintf("%d", len(after.Stability)))
	field("Duration", fmt.Sprintf("%.1fs", float64(before.DurationMS)/1000), fmt.Sprintf("%.1fs", float64(after.DurationMS)/1000))
	if before.Soak != nil || after.Soak != nil {
		field("Soak loss", soakLossLine(before.Soak), soakLossLine(after.Soak))
		field("Soak worst 60s", soakWorstLine(before.Soak), soakWorstLine(after.Soak))
	}
	return d
}

func fallbackText(v, alt string) string {
	if v == "" {
		return alt
	}
	return v
}

func wifiLine(w *check.WiFiInfo) string {
	if w == nil {
		return "not wireless"
	}
	parts := []string{}
	if w.SSID != "" {
		parts = append(parts, w.SSID)
	}
	if w.Band != "" {
		parts = append(parts, w.Band)
	}
	if w.Channel > 0 {
		parts = append(parts, fmt.Sprintf("ch %d", w.Channel))
	}
	if w.RSSI != 0 {
		parts = append(parts, fmt.Sprintf("%d dBm", w.RSSI))
	}
	if w.BSSID != "" {
		parts = append(parts, w.BSSID)
	}
	if len(parts) == 0 {
		return "wireless"
	}
	return strings.Join(parts, " · ")
}

func gatewayLine(g *check.GatewayInfo) string {
	if g == nil {
		return "not probed"
	}
	return fmt.Sprintf("%s via %s · %s avg · %.0f%% loss · %s jitter",
		g.Address, g.Source, check.FormatMS(g.Stats.Avg), g.Stats.Loss, check.FormatMS(g.Stats.Jitter))
}

func soakLossLine(s *check.SoakInfo) string {
	if s == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f%% over %d rounds", s.TotalLoss, s.Iterations)
}

func soakWorstLine(s *check.SoakInfo) string {
	if s == nil {
		return "—"
	}
	if s.WorstAtMS == 0 && s.WorstLatency == 0 {
		return "no data"
	}
	return fmt.Sprintf("+%.0fs · %s avg · %.0f%% loss", float64(s.WorstAtMS)/1000, check.FormatMS(s.WorstLatency), s.WorstLoss)
}

// PlainCompare writes a human-readable diff of two reports.
func PlainCompare(w io.Writer, d Diff) {
	styleGood := lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399")).Bold(true)
	styleBad := lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171")).Bold(true)
	styleWarn2 := lipgloss.NewStyle().Foreground(lipgloss.Color("#FBBF24")).Bold(true)

	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s  %s\n", styleBrand.Render("UPLINK"), styleDim.Render("report comparison"))
	fmt.Fprintf(w, "  %s\n", styleDim.Render(fmt.Sprintf(
		"before %s (v%s)  →  after %s (v%s)",
		d.Before.StartedAt.Format("2006-01-02 15:04:05"), fallbackText(d.Before.Version, "?"),
		d.After.StartedAt.Format("2006-01-02 15:04:05"), fallbackText(d.After.Version, "?"),
	)))

	delta := d.ScoreDelta
	deltaText := fmt.Sprintf("%+.1f", delta)
	deltaStyle := styleDim
	switch {
	case delta > 0.05:
		deltaStyle = styleGood
	case delta < -0.05:
		deltaStyle = styleBad
	}
	fmt.Fprintf(w, "\n  %s %s   %s %s   %s %s\n",
		styleTitle.Render("Score"),
		styleBrand.Render(fmt.Sprintf("%.1f → %.1f", d.Before.Summary.Score, d.After.Summary.Score)),
		styleDim.Render("delta"), deltaStyle.Render(deltaText),
		styleDim.Render("grade"),
		styleDim.Render(fmt.Sprintf("%s → %s (cause %s → %s)",
			d.Before.Summary.Grade, d.After.Summary.Grade,
			fallbackText(d.Before.Summary.Cause, "n/a"), fallbackText(d.After.Summary.Cause, "n/a"))),
	)

	if len(d.Fields) > 0 {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("CONTEXT"))
		for _, f := range d.Fields {
			fmt.Fprintf(w, "  %-24s %s  →  %s\n", styleDim.Render(f.Label), f.Before, f.After)
		}
	}

	if len(d.Checks) == 0 {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("No per-check differences."))
	} else {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("CHECKS"))
		for _, c := range d.Checks {
			title := c.Title
			if title == "" {
				title = c.ID
			}
			line := fmt.Sprintf("  %-20s", title)
			statusLine := ""
			if c.Before != nil && c.After != nil {
				beforeStyle := statusStyle(c.Before.Status)
				afterStyle := statusStyle(c.After.Status)
				statusLine = beforeStyle.Render(c.Before.Status.Label()) + " → " + afterStyle.Render(c.After.Status.Label())
				if c.ScoreChange != "" {
					statusLine += styleDim.Render("  score " + c.ScoreChange)
				}
			} else if c.After != nil {
				statusLine = styleDim.Render("added: ") + statusStyle(c.After.Status).Render(c.After.Status.Label())
			} else if c.Before != nil {
				statusLine = styleDim.Render("removed: ") + statusStyle(c.Before.Status).Render(c.Before.Status.Label())
			}
			fmt.Fprintf(w, "%s %s", line, statusLine)
			if c.StatusChange != "" && c.Before != nil && c.After != nil {
				if strings.Contains(c.StatusChange, "regressed") {
					fmt.Fprint(w, "  "+styleBad.Render(c.StatusChange))
				} else if strings.Contains(c.StatusChange, "improved") {
					fmt.Fprint(w, "  "+styleGood.Render(c.StatusChange))
				} else {
					fmt.Fprint(w, "  "+styleDim.Render(c.StatusChange))
				}
			}
			fmt.Fprintln(w)
			if c.MessageChange && c.Before != nil && c.After != nil {
				fmt.Fprintf(w, "    %s %s\n", styleDim.Render("message"), c.After.Message)
			}
			for _, m := range c.Metrics {
				switch m.State {
				case "added":
					fmt.Fprintf(w, "    %s %s %s\n", styleGood.Render("+"), styleDim.Render(fmt.Sprintf("%-20s", m.Label)), m.After)
				case "removed":
					fmt.Fprintf(w, "    %s %s %s\n", styleBad.Render("-"), styleDim.Render(fmt.Sprintf("%-20s", m.Label)), m.Before)
				default:
					fmt.Fprintf(w, "    %s %s %s  →  %s\n", styleWarn2.Render("~"), styleDim.Render(fmt.Sprintf("%-20s", m.Label)), m.Before, m.After)
				}
			}
		}
	}

	fmt.Fprintln(w)
}

// CompareJSON writes the structured diff.
func CompareJSON(w io.Writer, d Diff) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(d)
}
