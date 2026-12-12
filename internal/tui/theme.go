package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"uplink/internal/check"
)

// The palette adapts to light and dark terminals.
var (
	dark = lipgloss.HasDarkBackground()

	colBrand  = adaptive("#7C3AED", "#B49BFF")
	colCyan   = adaptive("#0891B2", "#22D3EE")
	colPink   = adaptive("#DB2777", "#F472B6")
	colGreen  = adaptive("#059669", "#34D399")
	colAmber  = adaptive("#B45309", "#FBBF24")
	colRed    = adaptive("#DC2626", "#F87171")
	colText   = adaptive("#111827", "#E8E8F2")
	colMuted  = adaptive("#4B5563", "#9090A6")
	colFaint  = adaptive("#9CA3AF", "#52526A")
	colBorder = adaptive("#D1D5DB", "#2C2C3E")
	colSel    = adaptive("#EDE9FE", "#202030")
	colWhite  = adaptive("#111827", "#FFFFFF")
)

func adaptive(light, darkHex string) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: light, Dark: darkHex}
}

var (
	styleText     = lipgloss.NewStyle().Foreground(colText)
	styleMuted    = lipgloss.NewStyle().Foreground(colMuted)
	styleFaint    = lipgloss.NewStyle().Foreground(colFaint)
	styleBrand    = lipgloss.NewStyle().Foreground(colBrand)
	styleCyan     = lipgloss.NewStyle().Foreground(colCyan)
	stylePink     = lipgloss.NewStyle().Foreground(colPink)
	styleGreen    = lipgloss.NewStyle().Foreground(colGreen)
	styleAmber    = lipgloss.NewStyle().Foreground(colAmber)
	styleRed      = lipgloss.NewStyle().Foreground(colRed)
	styleWhite    = lipgloss.NewStyle().Foreground(colWhite)
	styleSelected = lipgloss.NewStyle().Background(colSel).Foreground(colText)

	styleSelAccent = lipgloss.NewStyle().Background(colSel).Foreground(colBrand).Bold(true)

	stylePanel = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colBorder).
			Padding(0, 1)

	stylePanelActive = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colBrand).
				Padding(0, 1)

	styleKey = lipgloss.NewStyle().
			Foreground(colText).
			Background(colSel).
			Padding(0, 1)

	styleBadge = lipgloss.NewStyle().
			Foreground(colWhite).
			Background(colBrand).
			Padding(0, 1).
			Bold(true)
)

func statusColor(s check.Status) lipgloss.Style {
	switch s {
	case check.StatusPass:
		return styleGreen
	case check.StatusWarn:
		return styleAmber
	case check.StatusFail:
		return styleRed
	default:
		return styleFaint
	}
}

func scoreColor(score float64) lipgloss.Style {
	switch {
	case score >= 80:
		return styleGreen
	case score >= 60:
		return styleAmber
	default:
		return styleRed
	}
}

var gradientStops = []string{
	"#7C5CFF", "#8B5CF6", "#A855F7", "#D946EF", "#F472B6", "#22D3EE",
}

var gradientStopsLight = []string{
	"#5B21B6", "#6D28D9", "#7E22CE", "#A21CAF", "#BE185D", "#0E7490",
}

// gradientText paints each rune with a moving six-stop gradient.
func gradientText(s string, phase int) string {
	stops := gradientStops
	if !dark {
		stops = gradientStopsLight
	}
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if r == ' ' {
			b.WriteRune(r)
			continue
		}
		idx := (i/2 + phase/3) % len(stops)
		b.WriteString(lipgloss.NewStyle().
			Foreground(lipgloss.Color(stops[idx])).
			Bold(true).
			Render(string(r)))
	}
	return b.String()
}

func brandLine() string {
	return gradientText("UPLINK", 0)
}

func progressBar(frac float64, width int) string {
	if width < 1 {
		return ""
	}
	filled := int(check.Clamp(frac, 0, 1) * float64(width))
	if filled > width {
		filled = width
	}
	return lipgloss.NewStyle().Foreground(colBrand).Render(strings.Repeat("━", filled)) +
		lipgloss.NewStyle().Foreground(colBorder).Render(strings.Repeat("─", width-filled))
}

func renderScoreBar(score float64, width int) string {
	if width < 4 {
		width = 4
	}
	filled := int(check.Clamp(score/100, 0, 1) * float64(width))
	style := scoreColor(score)
	return style.Render(strings.Repeat("█", filled)) + styleFaint.Render(strings.Repeat("░", width-filled))
}

var sparkGlyphs = []rune("▁▂▃▄▅▆▇█")

// sparkline renders recent latency samples, colouring by relative height.
func sparkline(samples []float64, width int) string {
	if len(samples) == 0 || width < 2 {
		return styleFaint.Render(strings.Repeat("·", max(1, width)))
	}
	if len(samples) > width {
		samples = samples[len(samples)-width:]
	}
	lo, hi := samples[0], samples[0]
	for _, v := range samples {
		lo = min(lo, v)
		hi = max(hi, v)
	}
	span := hi - lo
	if span <= 0 {
		span = 1
	}
	var b strings.Builder
	for _, v := range samples {
		frac := (v - lo) / span
		idx := int(frac * float64(len(sparkGlyphs)-1))
		idx = int(check.Clamp(float64(idx), 0, float64(len(sparkGlyphs)-1)))
		style := styleCyan
		switch {
		case frac > 0.8:
			style = styleRed
		case frac > 0.55:
			style = styleAmber
		}
		b.WriteString(style.Render(string(sparkGlyphs[idx])))
	}
	return b.String()
}

// bigDigits renders a 5-row block font for the score.
var bigDigits = map[rune][]string{
	'0': {"█████", "█   █", "█   █", "█   █", "█████"},
	'1': {"███", "  █", "  █", "  █", "  █"},
	'2': {"█████", "    █", "█████", "█    ", "█████"},
	'3': {"█████", "    █", "█████", "    █", "█████"},
	'4': {"█   █", "█   █", "█████", "    █", "    █"},
	'5': {"█████", "█    ", "█████", "    █", "█████"},
	'6': {"█████", "█    ", "█████", "█   █", "█████"},
	'7': {"█████", "    █", "   █ ", "  █  ", " █   "},
	'8': {"█████", "█   █", "█████", "█   █", "█████"},
	'9': {"█████", "█   █", "█████", "    █", "█████"},
	'.': {"  ", "  ", "  ", "  ", "█ "},
}

func bigText(s string) []string {
	rows := make([]string, 5)
	for _, r := range s {
		glyph, ok := bigDigits[r]
		if !ok {
			continue
		}
		for i := 0; i < 5; i++ {
			rows[i] += glyph[i] + " "
		}
	}
	return rows
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func statusGlyph(s check.Status, frame int) string {
	if s == check.StatusRunning {
		return frameStyle(frame).Render(spinnerFrames[frame%len(spinnerFrames)])
	}
	return statusColor(s).Render(s.Icon())
}

func plainGlyph(s check.Status, frame int) string {
	if s == check.StatusRunning {
		return spinnerFrames[frame%len(spinnerFrames)]
	}
	return s.Icon()
}

func frameStyle(frame int) lipgloss.Style {
	if frame%2 == 0 {
		return styleBrand
	}
	return styleCyan
}

func gradeBadge(score float64, grade string) string {
	style := scoreColor(score)
	return lipgloss.NewStyle().
		Foreground(colWhite).
		Background(style.GetForeground()).
		Bold(true).
		Padding(0, 1).
		Render("GRADE " + grade)
}

func badge(label string, style lipgloss.Style) string {
	return style.Bold(true).Padding(0, 1).Render(label)
}

func keyHint(key, desc string) string {
	return styleKey.Render(key) + " " + styleMuted.Render(desc)
}

func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	return lipgloss.NewStyle().MaxWidth(width).Render(s)
}

func spread(left, right string, width int) string {
	lw := lipgloss.Width(left)
	rw := lipgloss.Width(right)
	if lw+rw+1 > width {
		return fit(left, width)
	}
	return left + strings.Repeat(" ", width-lw-rw) + right
}

func statusBadge(s check.Status) string {
	style := statusColor(s)
	return style.Bold(true).Render(s.Icon()) + " " + style.Render(s.Label())
}

func fmtCount(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}
