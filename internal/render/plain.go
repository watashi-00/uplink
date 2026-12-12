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

	if report.Network.PublicIP != "" {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render(fmt.Sprintf(
			"Public egress %s %s", report.Network.PublicIP,
			strings.TrimSpace(report.Network.Country+" "+report.Network.Colo),
		)))
	}
	fmt.Fprintln(w)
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
