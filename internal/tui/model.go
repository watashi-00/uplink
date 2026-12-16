// Package tui implements the interactive terminal UI.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"uplink/internal/check"
)

// Runner executes a full validation and streams events.
type Runner func(context.Context, check.Options, func(check.Event)) *check.Report

// Model is the Bubble Tea model for the live dashboard.
type Model struct {
	version string
	opts    check.Options
	run     Runner
	save    func(*check.Report) (string, error)

	width  int
	height int
	ready  bool

	runID    int
	events   chan check.Event
	cancel   context.CancelFunc
	started  time.Time
	elapsed  time.Duration
	frame    int
	lastTick time.Time

	results  map[string]check.Result
	progress map[string]float64
	notes    map[string]string
	running  string

	cursor       int
	follow       bool
	finished     bool
	report       *check.Report
	displayScore float64

	help     bool
	toast    string
	toastAt  time.Time
	quitSoon bool
}

type tickMsg time.Time

type eventMsg struct {
	runID int
	event check.Event
	ok    bool
}

type savedMsg struct {
	path string
	err  error
}

// New creates the dashboard model.
func New(version string, opts check.Options, runner Runner) *Model {
	if runner == nil {
		runner = check.Run
	}
	return &Model{
		version:  version,
		opts:     opts,
		run:      runner,
		save:     saveReport,
		results:  map[string]check.Result{},
		progress: map[string]float64{},
		notes:    map[string]string{},
		follow:   true,
		cursor:   0,
	}
}

// Init starts the engine and the animation clock.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.startRun(), tickCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(90*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func waitEvent(ch <-chan check.Event, runID int) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		return eventMsg{runID: runID, event: ev, ok: ok}
	}
}

func (m *Model) startRun() tea.Cmd {
	m.runID++
	runID := m.runID
	m.results = map[string]check.Result{}
	m.progress = map[string]float64{}
	m.notes = map[string]string{}
	m.running = ""
	m.finished = false
	m.report = nil
	m.cursor = 0
	m.follow = true
	m.displayScore = 0
	m.elapsed = 0
	m.started = time.Now()
	m.toast = ""

	ch := make(chan check.Event, 512)
	m.events = ch
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel

	runner := m.run
	opts := m.opts
	go func() {
		runner(ctx, opts, func(ev check.Event) {
			select {
			case ch <- ev:
			case <-ctx.Done():
			}
		})
		close(ch)
	}()

	return waitEvent(ch, runID)
}

func (m *Model) restart() tea.Cmd {
	if m.cancel != nil {
		m.cancel()
	}
	return m.startRun()
}

func (m *Model) setToast(text string) {
	m.toast = text
	m.toastAt = time.Now()
}

func (m *Model) saveCmd() tea.Cmd {
	if !m.finished || m.report == nil {
		m.setToast("Report will be ready when the run finishes")
		return nil
	}
	report := m.report
	save := m.save
	return func() tea.Msg {
		path, err := save(report)
		return savedMsg{path: path, err: err}
	}
}

// Update handles messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		return m, nil

	case tickMsg:
		m.frame++
		m.lastTick = time.Time(msg)
		if !m.finished && !m.started.IsZero() {
			m.elapsed = time.Since(m.started)
		}
		target := m.liveScore()
		if m.finished && m.report != nil {
			target = m.report.Summary.Score
		}
		m.displayScore += (target - m.displayScore) * 0.16
		if math.Abs(target-m.displayScore) < 0.1 {
			m.displayScore = target
		}
		if m.toast != "" && time.Since(m.toastAt) > 6*time.Second {
			m.toast = ""
		}
		return m, tickCmd()

	case eventMsg:
		if msg.runID != m.runID {
			return m, nil
		}
		if !msg.ok {
			return m, nil
		}
		return m, m.handleEvent(msg.event)

	case savedMsg:
		if msg.err != nil {
			m.setToast("Save failed: " + msg.err.Error())
		} else {
			m.setToast("Saved → " + msg.path)
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *Model) handleEvent(ev check.Event) tea.Cmd {
	switch ev.Type {
	case check.EventProgress:
		if ev.ID != "" {
			m.running = ev.ID
			m.progress[ev.ID] = ev.Progress
			if ev.Note != "" {
				m.notes[ev.ID] = ev.Note
			}
			if m.follow && !m.finished {
				m.cursor = 1 + indexOf(ev.ID)
			}
		}
	case check.EventResult:
		if ev.Result != nil {
			m.results[ev.Result.ID] = *ev.Result
			m.progress[ev.Result.ID] = 1
			if m.running == ev.Result.ID {
				m.running = ""
			}
		}
	case check.EventDone:
		if ev.Report != nil {
			m.report = ev.Report
			m.finished = true
			m.running = ""
			m.elapsed = time.Duration(ev.Report.DurationMS) * time.Millisecond
			m.selectOutcome()
		}
	}
	return waitEvent(m.events, m.runID)
}

func (m *Model) selectOutcome() {
	if m.report == nil {
		return
	}
	// Prefer the first failure, then the first warning.
	for _, want := range []check.Status{check.StatusFail, check.StatusWarn} {
		for _, res := range m.report.Results {
			if res.Status == want {
				m.cursor = 1 + indexOf(res.ID)
				m.follow = false
				return
			}
		}
	}
	m.cursor = 0
	m.follow = false
}

func indexOf(id string) int {
	for i, def := range check.Definitions {
		if def.ID == id {
			return i
		}
	}
	return 0
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.help {
		switch msg.String() {
		case "?", "esc", "q", "enter":
			m.help = false
			return m, nil
		}
		return m, nil
	}

	switch msg.String() {
	case "ctrl+c":
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case "q":
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case "?":
		m.help = true
	case "esc":
		m.help = false
	case "up", "k", "shift+tab":
		m.moveCursor(-1)
	case "down", "j", "tab":
		m.moveCursor(1)
	case "pgup", "ctrl+u":
		m.moveCursor(-4)
	case "pgdown", "ctrl+d":
		m.moveCursor(4)
	case "home", "g":
		m.cursor = 0
		m.follow = false
	case "end", "G":
		m.cursor = len(check.Definitions)
		m.follow = false
	case "r":
		if !m.finished {
			m.setToast("Wait for this run to finish (or press q)")
			return m, nil
		}
		return m, m.restart()
	case "s":
		return m, m.saveCmd()
	}
	return m, nil
}

func (m *Model) moveCursor(delta int) {
	m.follow = false
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor > len(check.Definitions) {
		m.cursor = len(check.Definitions)
	}
}

// View renders the dashboard.
func (m *Model) View() string {
	if !m.ready {
		return "\n  " + brandLine() + "  " + styleMuted.Render("starting") + " " +
			statusGlyph(check.StatusRunning, m.frame) + "\n"
	}
	if m.width < 40 || m.height < 12 {
		return m.viewTiny()
	}

	header := m.viewHeader()
	footer := m.viewFooter()
	bodyHeight := m.height - lipglossHeight(header) - lipglossHeight(footer) - 2
	if bodyHeight < 3 {
		bodyHeight = 3
	}
	body := clampLines(m.viewBody(bodyHeight), m.width, bodyHeight)
	return clampLines(header+"\n"+body+"\n"+footer, m.width, m.height)
}

func lipglossHeight(s string) int {
	return len(strings.Split(s, "\n"))
}

// clampLines caps a rendered block to maxLines and truncates any line wider
// than width. It is the last line of defence against a long URL, hostname or
// metric pushing the dashboard past the terminal bounds.
func clampLines(s string, width, maxLines int) string {
	lines := strings.Split(s, "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	if width > 0 {
		for i, line := range lines {
			if lipgloss.Width(line) > width {
				lines[i] = fit(line, width)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) viewHeader() string {
	hostBits := nonEmptyStrings(
		strings.ToUpper(m.hostName()),
		m.hostOS(),
		m.networkLabel(),
	)
	hostLine := strings.Join(hostBits, "  ·  ")
	elapsed := formatElapsed(m.elapsed)
	done := fmt.Sprintf("%d/%d", len(m.results), len(check.Definitions))
	right := styleMuted.Render(elapsed) + "   " + styleBrand.Bold(true).Render(done)

	large := m.width >= 92 && m.height >= 34
	if large {
		logo := []string{
			"██╗   ██╗██████╗ ██╗     ██╗███╗   ██╗██╗  ██╗",
			"██║   ██║██╔══██╗██║     ██║████╗  ██║██║ ██╔╝",
			"██║   ██║██████╔╝██║     ██║██╔██╗ ██║█████╔╝ ",
			"██║   ██║██╔═══╝ ██║     ██║██║╚██╗██║██╔═██╗ ",
			"╚██████╔╝██║     ███████╗██║██║ ╚████║██║  ██╗",
			" ╚═════╝ ╚═╝     ╚══════╝╚═╝╚═╝  ╚═══╝╚═╝  ╚═╝",
		}
		var lines []string
		lines = append(lines, "")
		for _, row := range logo {
			lines = append(lines, "  "+gradientText(row, m.frame))
		}
		sub := styleMuted.Render("end-to-end internet validation") + "   " +
			styleFaint.Render("link · names · latency · transport · speed · stability")
		lines = append(lines, "", "  "+sub)
		line := spread("  "+styleMuted.Render(hostLine), right+"  ", m.width)
		lines = append(lines, line)
		lines = append(lines, "  "+progressBar(m.overallProgress(), m.width-4))
		return strings.Join(lines, "\n")
	}

	line1 := spread("  "+brandLine()+"  "+styleMuted.Render("end-to-end internet validation"), right+"  ", m.width)
	line2 := spread("  "+styleMuted.Render(hostLine), styleMuted.Render(m.activity())+"  ", m.width)
	line3 := "  " + progressBar(m.overallProgress(), m.width-4)
	return strings.Join([]string{line1, line2, line3}, "\n")
}

func (m *Model) viewBody(height int) string {
	if m.help {
		return m.viewHelp(height)
	}

	if m.width < 96 || height < 16 {
		listHeight := len(check.Definitions) + 5
		if listHeight > height {
			listHeight = height
		}
		list := m.viewList(m.width, listHeight)
		remaining := height - listHeight - 1
		if remaining < 5 {
			return clipLines(list, height)
		}
		detail := m.viewDetail(m.width, remaining)
		return list + "\n" + detail
	}

	usable := m.width - 2
	leftWidth := int(float64(usable) * 0.47)
	leftWidth = clampInt(leftWidth, 46, 62)
	rightWidth := usable - leftWidth - 1
	list := m.viewList(leftWidth, height)
	detail := m.viewDetail(rightWidth, height)
	return " " + lipgloss.JoinHorizontal(lipgloss.Top, list, " ", detail)
}

func (m *Model) viewList(width, height int) string {
	inner := width - 4
	if inner < 20 {
		inner = 20
	}
	completed := len(m.results)
	title := styleMuted.Bold(true).Render("CHECKS")
	counter := styleFaint.Render(fmt.Sprintf("%d/%d", completed, len(check.Definitions)))
	lines := []string{spread(title, counter, inner), ""}

	visible := height - 4
	if visible < 3 {
		visible = 3
	}
	total := len(check.Definitions) + 1
	offset := 0
	if total > visible {
		offset = m.cursor - visible/2
		if offset < 0 {
			offset = 0
		}
		if offset > total-visible {
			offset = total - visible
		}
	}

	for i := offset; i < total && len(lines) < visible+2; i++ {
		lines = append(lines, m.listRow(i, inner))
	}

	panel := stylePanel.Width(width - 2).Height(height - 2)
	if m.cursor == 0 || m.finished {
		panel = stylePanelActive.Width(width - 2).Height(height - 2)
	}
	if m.finished {
		// Keep the panel calm once the run is over.
		panel = stylePanel.Width(width - 2).Height(height - 2)
	}
	return panel.Render(strings.Join(lines, "\n"))
}

func (m *Model) listRow(index, inner int) string {
	selected := index == m.cursor
	if index == 0 {
		rightPlain := "overview"
		rightStyled := styleFaint.Render("overview")
		if m.finished && m.report != nil {
			rightPlain = fmt.Sprintf("%s %.0f", m.report.Summary.Grade, m.report.Summary.Score)
			rightStyled = scoreColor(m.report.Summary.Score).Bold(true).Render(m.report.Summary.Grade) + " " +
				styleMuted.Render(fmt.Sprintf("%.0f", m.report.Summary.Score))
		} else if m.weightedCount() > 0 {
			rightPlain = fmt.Sprintf("%.0f", m.displayScore)
			rightStyled = styleMuted.Render(rightPlain)
		}
		if selected {
			row := spread(" ◈ Overview", rightPlain+" ", inner-1)
			return styleSelAccent.Render("▌") + styleSelected.Render(row)
		}
		row := " " + styleCyan.Render("◈") + " " + styleText.Bold(true).Render("Overview")
		return spread(row, rightStyled+" ", inner)
	}

	def := check.Definitions[index-1]
	res, hasResult := m.results[def.ID]
	status := check.StatusPending
	rightPlain := "·"
	rightStyled := styleFaint.Render("·")
	switch {
	case hasResult:
		status = res.Status
		if def.Weight > 0 && res.Status != check.StatusSkip {
			rightPlain = fmt.Sprintf("%3.0f", res.Score)
			rightStyled = scoreColor(res.Score).Render(rightPlain)
		} else if res.Status == check.StatusSkip {
			rightPlain = "skip"
			rightStyled = styleFaint.Render(rightPlain)
		}
	case m.running == def.ID:
		status = check.StatusRunning
		rightPlain = fmt.Sprintf("%.0f%%", m.progress[def.ID]*100)
		rightStyled = frameStyle(m.frame).Render(rightPlain)
	}

	if selected {
		row := spread(" "+plainGlyph(status, m.frame)+" "+def.Title, rightPlain+" ", inner-1)
		return styleSelAccent.Render("▌") + styleSelected.Render(row)
	}

	icon := statusGlyph(status, m.frame)
	title := styleText.Render(def.Title)
	if status == check.StatusSkip {
		title = styleFaint.Render(def.Title)
	}
	if status == check.StatusRunning {
		title = styleWhite.Render(def.Title)
	}
	row := " " + icon + " " + title
	return spread(row, rightStyled+" ", inner)
}

func (m *Model) viewDetail(width, height int) string {
	inner := width - 4
	if inner < 16 {
		inner = 16
	}
	panel := stylePanel.Width(width - 2).Height(height - 2)
	if m.cursor == 0 && !m.finished {
		panel = stylePanelActive.Width(width - 2).Height(height - 2)
	}
	content := ""
	if m.cursor == 0 {
		content = m.overviewContent(inner)
	} else {
		content = m.checkContent(check.Definitions[m.cursor-1], inner)
	}
	content = clampLines(content, inner, max(1, height-4))
	return panel.Render(content)
}

func (m *Model) overviewContent(width int) string {
	lines := []string{spread(styleMuted.Bold(true).Render("OVERVIEW"), m.runBadge(), width), ""}

	if m.weightedCount() == 0 && !m.finished {
		lines = append(lines,
			styleMuted.Render("Warming up the probes…"),
			"",
			statusGlyph(check.StatusRunning, m.frame)+" "+styleText.Render(m.activity()),
			"",
			progressBar(m.overallProgress(), max(10, width)),
			"",
			styleFaint.Render("The dashboard fills in as each stage completes."),
		)
		return strings.Join(lines, "\n")
	}

	score := m.displayScore
	if m.finished && m.report != nil {
		score = m.report.Summary.Score
	}
	digits := bigText(fmt.Sprintf("%.0f", math.Round(score)))
	grade := ""
	if m.finished && m.report != nil {
		grade = m.report.Summary.Grade
	}

	if width >= 36 {
		var digitLines []string
		for _, row := range digits {
			digitLines = append(digitLines, scoreColor(score).Bold(true).Render(row))
		}
		side := []string{
			styleFaint.Render("SCORE / 100"),
			"",
		}
		if grade != "" {
			side = append(side, gradeBadge(score, grade))
		} else {
			side = append(side, badge("LIVE", styleBrand))
		}
		side = append(side, "",
			styleMuted.Render(fmt.Sprintf("%d of %d checks", len(m.results), len(check.Definitions))))
		left := strings.Join(digitLines, "\n")
		right := strings.Join(side, "\n")
		lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, left, "   ", right), "")
	} else {
		lines = append(lines, scoreColor(score).Bold(true).Render(fmt.Sprintf("%.0f", score))+
			styleFaint.Render(" / 100")+"   "+m.gradeInline(), "")
	}

	if m.finished && m.report != nil {
		summary := m.report.Summary
		lines = append(lines, styleText.Render(wrapText(summary.Verdict, width)), "")
		if summary.Cause != "" && summary.Cause != check.CauseHealthy {
			lines = append(lines, styleMuted.Render("likely cause  ")+styleText.Bold(true).Render(causeTitle(summary.Cause)), "")
			for i, ev := range summary.Evidence {
				if i >= 2 {
					break
				}
				lines = append(lines, styleFaint.Render(wrapText("· "+ev, width)))
			}
			lines = append(lines, "")
		}
	} else {
		lines = append(lines, styleMuted.Render("Provisional score while the run is in progress."), "")
	}
	lines = append(lines, renderScoreBar(score, max(10, width)), "")

	counts := m.countsLine()
	lines = append(lines, counts)
	if m.report != nil && m.report.Network.PublicIP != "" {
		lines = append(lines, styleFaint.Render("egress "+m.report.Network.PublicIP+" "+
			strings.TrimSpace(m.report.Network.Country+" "+m.report.Network.Colo)))
	}

	issues := m.issueList(width, 4)
	if len(issues) > 0 {
		lines = append(lines, "", styleMuted.Bold(true).Render("ISSUES"))
		lines = append(lines, issues...)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) checkContent(def check.Def, width int) string {
	res, hasResult := m.results[def.ID]
	status := check.StatusPending
	if hasResult {
		status = res.Status
	} else if m.running == def.ID {
		status = check.StatusRunning
	}

	title := styleText.Bold(true).Render(strings.ToUpper(def.Title))
	badgeText := statusBadge(status)
	lines := []string{spread(title, badgeText, width), ""}

	if !hasResult {
		if status == check.StatusRunning {
			note := m.notes[def.ID]
			if note == "" {
				note = "Working"
			}
			lines = append(lines,
				styleText.Render(def.Detail),
				"",
				statusGlyph(check.StatusRunning, m.frame)+" "+styleText.Render(note),
				"",
				progressBar(m.progress[def.ID], max(10, width)),
				"",
				styleFaint.Render("Measurements run one stage at a time."),
			)
		} else {
			lines = append(lines,
				styleText.Render(def.Detail),
				"",
				styleFaint.Render("Waiting for earlier stages…"),
			)
		}
		return strings.Join(lines, "\n")
	}

	if res.Message != "" {
		lines = append(lines, styleText.Render(wrapText(res.Message, width)), "")
	}
	if res.Error != "" && res.Status == check.StatusFail {
		lines = append(lines, styleRed.Render(wrapText(res.Error, width)), "")
	}

	for _, metric := range res.Metrics {
		label := fmt.Sprintf("%-18s", fit(metric.Label, 18))
		valueWidth := max(8, width-20)
		line := styleMuted.Render(label) + " " + styleText.Render(fit(metric.Value, valueWidth))
		lines = append(lines, fit(line, width))
	}
	if len(res.Metrics) > 0 {
		lines = append(lines, "")
	}

	if len(res.Samples) > 0 {
		lines = append(lines,
			styleMuted.Render("samples")+"  "+styleFaint.Render(fmt.Sprintf("%d probes · last %s",
				len(res.Samples), check.FormatMS(res.Samples[len(res.Samples)-1]))),
			sparkline(res.Samples, max(10, width)),
			"",
		)
	}

	if len(res.Issues) > 0 {
		lines = append(lines, styleMuted.Bold(true).Render("FINDINGS"))
		for _, issue := range res.Issues {
			lines = append(lines, statusColor(issue.Severity).Render(issue.Severity.Icon())+" "+
				styleText.Render(wrapText(issue.Message, max(10, width-2))))
			if issue.Hint != "" {
				lines = append(lines, styleFaint.Render(wrapText("  ↳ "+issue.Hint, max(10, width))))
			}
		}
	} else if hasResult {
		lines = append(lines, styleFaint.Render("No findings for this stage."))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) viewHelp(height int) string {
	width := min(64, m.width-6)
	rows := []string{
		styleBrand.Bold(true).Render("KEYBOARD"),
		"",
		rowHelp("↑ ↓  j k", "move between checks"),
		rowHelp("tab / shift+tab", "next / previous check"),
		rowHelp("home / end", "jump to overview / last check"),
		rowHelp("s", "save the JSON report"),
		rowHelp("r", "run the validation again"),
		rowHelp("?", "toggle this help"),
		rowHelp("q", "quit"),
		"",
		styleFaint.Render("Checks run one at a time so measurements do not compete."),
	}
	panel := stylePanelActive.Width(width - 2).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, panel)
}

func (m *Model) viewFooter() string {
	keys := []string{
		keyHint("↑↓", "move"),
		keyHint("tab", "next"),
		keyHint("s", "save"),
		keyHint("r", "rerun"),
		keyHint("?", "help"),
		keyHint("q", "quit"),
	}
	if m.width < 100 {
		keys = []string{keyHint("↑↓", "move"), keyHint("tab", "next"), keyHint("s", "save"), keyHint("r", "rerun"), keyHint("q", "quit")}
	}
	left := "  " + strings.Join(keys, "  ")

	right := ""
	if m.toast != "" {
		right = styleGreen.Render("✓ " + m.toast)
	} else if m.finished && m.report != nil {
		right = styleMuted.Render("finished in "+formatElapsed(m.elapsed)) + "  " +
			badge(m.report.Summary.Grade, scoreColor(m.report.Summary.Score))
	} else {
		right = styleMuted.Render(fmt.Sprintf("%.0f%%", m.overallProgress()*100))
	}
	line1 := spread(left, right+"  ", m.width)

	activity := m.activity()
	if activity == "" {
		activity = "ready"
	}
	line2 := spread("  "+statusGlyph(m.currentStatus(), m.frame)+" "+styleMuted.Render(activity),
		styleFaint.Render("uplink v"+m.version)+"  ", m.width)

	return line1 + "\n" + line2
}

func (m *Model) viewTiny() string {
	progress := styleBrand.Bold(true).Render("UPLINK") + " " +
		styleMuted.Render(fmt.Sprintf("%d/%d", len(m.results), len(check.Definitions)))
	line := " " + progress + " " + progressBar(m.overallProgress(), max(4, m.width-16))
	note := m.activity()
	if note == "" {
		note = "starting"
	}
	return "\n" + line + "\n " + statusGlyph(check.StatusRunning, m.frame) + " " +
		styleMuted.Render(fit(note, m.width-4)) + "\n\n " +
		styleFaint.Render(fit("Resize the terminal for the full dashboard, or press q.", m.width-2)) + "\n"
}

func (m *Model) hostName() string {
	if m.report != nil && m.report.Host.Hostname != "" {
		return m.report.Host.Hostname
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "this device"
	}
	return host
}

func (m *Model) hostOS() string {
	if m.report != nil {
		return m.report.Host.OS + "/" + m.report.Host.Arch
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

func (m *Model) networkLabel() string {
	if m.report == nil {
		return ""
	}
	n := m.report.Network
	var bits []string
	if n.Interface != "" {
		bits = append(bits, n.Interface)
	}
	if n.LocalIP != "" {
		bits = append(bits, n.LocalIP)
	}
	if n.PublicIP != "" {
		bits = append(bits, "egress "+n.PublicIP)
	}
	return strings.Join(bits, " · ")
}

func (m *Model) activity() string {
	if m.finished {
		return "run complete · browse the results"
	}
	if m.running == "" {
		return "preparing probes"
	}
	if note := m.notes[m.running]; note != "" {
		return m.running + " · " + note
	}
	return m.running
}

func (m *Model) currentStatus() check.Status {
	if m.finished {
		return check.StatusPass
	}
	if m.running != "" {
		return check.StatusRunning
	}
	return check.StatusPending
}

func (m *Model) runBadge() string {
	if m.finished {
		return badge("DONE", styleGreen)
	}
	return badge("LIVE", styleBrand)
}

func (m *Model) gradeInline() string {
	if m.finished && m.report != nil {
		return badge(m.report.Summary.Grade, scoreColor(m.report.Summary.Score))
	}
	return badge("LIVE", styleBrand)
}

func causeTitle(cause string) string {
	switch cause {
	case check.CauseWireless:
		return "wireless link"
	case check.CauseLocal:
		return "local network"
	case check.CauseISP:
		return "ISP path"
	case check.CauseDNS:
		return "DNS resolver"
	case check.CauseHealthy:
		return "healthy"
	default:
		return "unknown"
	}
}

func (m *Model) countsLine() string {
	pass, warn, fail, skip := 0, 0, 0, 0
	for _, res := range m.results {
		switch res.Status {
		case check.StatusPass:
			pass++
		case check.StatusWarn:
			warn++
		case check.StatusFail:
			fail++
		default:
			skip++
		}
	}
	var parts []string
	if pass > 0 {
		parts = append(parts, styleGreen.Render(fmt.Sprintf("✓ %d", pass)))
	}
	if warn > 0 {
		parts = append(parts, styleAmber.Render(fmt.Sprintf("! %d", warn)))
	}
	if fail > 0 {
		parts = append(parts, styleRed.Render(fmt.Sprintf("✗ %d", fail)))
	}
	if skip > 0 {
		parts = append(parts, styleFaint.Render(fmt.Sprintf("– %d", skip)))
	}
	if len(parts) == 0 {
		return styleFaint.Render("no results yet")
	}
	return strings.Join(parts, "   ")
}

func (m *Model) issueList(width, limit int) []string {
	var issues []check.Issue
	if m.report != nil {
		issues = m.report.Summary.Issues
	} else {
		for _, def := range check.Definitions {
			if res, ok := m.results[def.ID]; ok {
				issues = append(issues, res.Issues...)
			}
		}
	}
	if len(issues) == 0 {
		return nil
	}
	var out []string
	for _, issue := range issues {
		if len(out) >= limit {
			break
		}
		out = append(out, statusColor(issue.Severity).Render(issue.Severity.Icon())+" "+
			styleText.Render(wrapText(issue.Message, max(8, width-2))))
	}
	if len(issues) > limit {
		out = append(out, styleFaint.Render(fmt.Sprintf("+ %d more · select a failing check", len(issues)-limit)))
	}
	return out
}

func (m *Model) liveScore() float64 {
	var weighted, weights float64
	for _, def := range check.Definitions {
		res, ok := m.results[def.ID]
		if !ok || res.Status == check.StatusSkip || def.Weight == 0 {
			continue
		}
		weighted += def.Weight * res.Score
		weights += def.Weight
	}
	if weights == 0 {
		return 0
	}
	return weighted / weights
}

func (m *Model) weightedCount() int {
	n := 0
	for _, def := range check.Definitions {
		if _, ok := m.results[def.ID]; ok && def.Weight > 0 {
			n++
		}
	}
	return n
}

func (m *Model) overallProgress() float64 {
	sum := 0.0
	for _, def := range check.Definitions {
		if _, ok := m.results[def.ID]; ok {
			sum += 1
			continue
		}
		if def.ID == m.running {
			sum += check.Clamp(m.progress[def.ID], 0, 0.99)
		}
	}
	return sum / float64(len(check.Definitions))
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return fmt.Sprintf("%02ds", secs)
	}
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func clipLines(s string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

// wrapText greedily wraps plain text to width columns. Words longer than the
// width (URLs, IPv6 addresses, hashes) are hard-broken so no line can overflow
// its panel.
func wrapText(s string, width int) string {
	if width <= 0 {
		return s
	}
	var out []string
	for _, paragraph := range strings.Split(s, "\n") {
		words := strings.Fields(paragraph)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line, lineW := "", 0
		for _, word := range words {
			for lipgloss.Width(word) > width {
				if line != "" {
					out = append(out, line)
					line, lineW = "", 0
				}
				chunk, rest := splitAtWidth(word, width)
				if chunk == "" {
					runes := []rune(word)
					chunk, rest = string(runes[:1]), string(runes[1:])
				}
				out = append(out, chunk)
				word = rest
			}
			if word == "" {
				continue
			}
			ww := lipgloss.Width(word)
			switch {
			case line == "":
				line, lineW = word, ww
			case lineW+1+ww <= width:
				line += " " + word
				lineW += 1 + ww
			default:
				out = append(out, line)
				line, lineW = word, ww
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	for i, line := range out {
		if lipgloss.Width(line) > width {
			out[i] = fit(line, width)
		}
	}
	return strings.Join(out, "\n")
}

// splitAtWidth splits s into the longest prefix that fits in width columns and
// the remainder.
func splitAtWidth(s string, width int) (head, tail string) {
	if width <= 0 {
		return "", s
	}
	w := 0
	for i, r := range s {
		rw := lipgloss.Width(string(r))
		if w+rw > width {
			return s[:i], s[i:]
		}
		w += rw
	}
	return s, ""
}

func rowHelp(key, desc string) string {
	return styleKey.Render(fmt.Sprintf("%-16s", key)) + " " + styleMuted.Render(desc)
}

func nonEmptyStrings(values ...string) []string {
	var out []string
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func saveReport(report *check.Report) (string, error) {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	name := fmt.Sprintf("uplink-report-%s.json", report.StartedAt.Format("20060102-150405"))
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		return "", err
	}
	return abs, nil
}

// Report returns the finished report, or nil while the run is in progress.
func (m *Model) Report() *check.Report {
	return m.report
}

// Compile time guard: the UI uses the check package types directly.
var _ = check.StatusPass
