package check

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"sort"
	"time"
)

// Version is overridden at build time with -ldflags.
var Version = "0.1.0-dev"

func globalIPv6Addrs() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ip, _, err := net.ParseCIDR(a.String())
			if err != nil || ip.To4() != nil {
				continue
			}
			if isGlobalIPv6(ip.String()) {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

// runIPv6 checks whether advertised IPv6 connectivity actually works.
func runIPv6(ctx context.Context, opts Options, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckIPv6, Title: "IPv6", Category: "Network"}
	addrs := globalIPv6Addrs()

	if len(addrs) == 0 {
		res.Status = StatusSkip
		res.Message = "No global IPv6 address — the device is IPv4 only."
		res.Metrics = append(res.Metrics, Metric{Label: "Global address", Value: "none"})
		res.Duration = time.Since(started)
		return res
	}

	res.Metrics = append(res.Metrics, Metric{
		Label: "Global address",
		Value: addrs[0],
		Hint:  fmt.Sprintf("%d address(es) configured", len(addrs)),
	})

	target := "[2606:4700:4700::1111]:443"
	success := 0
	var samples []float64
	const attempts = 3
	for i := 0; i < attempts; i++ {
		rtt, err := tcpRTT(ctx, target, opts.Timeout)
		if err == nil {
			success++
			samples = append(samples, rtt)
		}
		emit(Event{
			Type:     EventProgress,
			ID:       CheckIPv6,
			Progress: float64(i+1) / attempts,
			Note:     fmt.Sprintf("Cloudflare IPv6 · %d/%d", i+1, attempts),
		})
		select {
		case <-ctx.Done():
		case <-time.After(80 * time.Millisecond):
		}
	}
	res.Samples = samples

	if success == 0 {
		res.Status = StatusWarn
		res.Score = 40
		res.Message = "IPv6 address present, but no IPv6 destination answered."
		res.Issues = append(res.Issues, Issue{
			Check: CheckIPv6, Severity: StatusWarn,
			Message: "IPv6 is configured but appears broken.",
			Hint:    "Happy Eyeballs hides some failures but can still cause long stalls. Disable IPv6 on the adapter or fix router advertisements.",
		})
	} else {
		res.Status = StatusPass
		res.Score = 100
		res.Message = fmt.Sprintf("IPv6 works — %d/%d probes answered.", success, attempts)
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Reachability", Value: fmt.Sprintf("%d/%d probes", success, attempts)},
	)
	if len(samples) > 0 {
		st := Summarize(samples, attempts)
		res.Metrics = append(res.Metrics, Metric{Label: "Latency", Value: FormatMS(st.Avg)})
	}

	res.Duration = time.Since(started)
	return res
}

// Run executes every check in order and streams events to emit.
func Run(ctx context.Context, opts Options, emit func(Event)) *Report {
	report := &Report{
		Schema:      1,
		Version:     Version,
		StartedAt:   time.Now(),
		GeneratedBy: "uplink",
	}
	if hostname, err := os.Hostname(); err == nil {
		report.Host = HostInfo{Hostname: hostname, OS: runtime.GOOS, Arch: runtime.GOARCH}
	} else {
		report.Host = HostInfo{OS: runtime.GOOS, Arch: runtime.GOARCH}
	}

	start := func(id string) {
		select {
		case <-ctx.Done():
			return
		default:
		}
		emit(Event{Type: EventProgress, ID: id, Progress: 0, Note: "Starting"})
	}
	finish := func(res Result) {
		res.Title = Definition(res.ID).Title
		if res.Category == "" {
			res.Category = Definition(res.ID).Category
		}
		report.Results = append(report.Results, res)
		copy := res
		emit(Event{Type: EventResult, ID: res.ID, Result: &copy, Progress: 1})
	}
	skipped := func(id string) {
		finish(Result{
			ID: id, Title: Definition(id).Title, Category: Definition(id).Category,
			Status: StatusSkip, Message: "Skipped — the run was interrupted.",
		})
	}
	complete := func() *Report {
		finalize(report)
		emit(Event{Type: EventDone, Report: report})
		return report
	}

	start(CheckLink)
	linkRes, info := runLink(ctx, opts, emit)
	report.Network.Interface = info.Interface
	report.Network.LocalIP = info.LocalIP
	report.Network.Gateway = info.Gateway
	report.Network.MTU = info.MTU
	report.Network.IPv6 = len(info.IPv6) > 0
	finish(linkRes)

	if ctx.Err() != nil {
		for _, d := range Definitions[1:] {
			skipped(d.ID)
		}
		return complete()
	}

	start(CheckDNS)
	finish(runDNS(ctx, opts, emit))

	var idle Stats
	if ctx.Err() == nil {
		start(CheckLatency)
		lat := runLatency(ctx, opts, emit)
		finish(lat)
		idle = Summarize(lat.Samples, 0)
		if lat.Status == StatusFail {
			idle = Stats{}
		}
	} else {
		skipped(CheckLatency)
	}

	if ctx.Err() == nil {
		start(CheckTCP)
		finish(runTCP(ctx, opts, emit))
	} else {
		skipped(CheckTCP)
	}

	if ctx.Err() == nil {
		start(CheckTLS)
		finish(runTLS(ctx, opts, emit))
	} else {
		skipped(CheckTLS)
	}

	if ctx.Err() == nil {
		start(CheckWeb)
		webRes, meta := runWeb(ctx, opts, emit)
		report.Network.PublicIP = meta.PublicIP
		report.Network.Country = meta.Country
		report.Network.Colo = meta.Colo
		finish(webRes)
	} else {
		skipped(CheckWeb)
	}

	if ctx.Err() == nil {
		start(CheckIPv6)
		finish(runIPv6(ctx, opts, emit))
	} else {
		skipped(CheckIPv6)
	}

	var download downloadMeta
	if ctx.Err() == nil {
		start(CheckDownload)
		dlRes, meta := runDownload(ctx, opts, emit)
		download = meta
		finish(dlRes)
	} else {
		skipped(CheckDownload)
	}

	if ctx.Err() == nil {
		start(CheckUpload)
		finish(runUpload(ctx, opts, emit))
	} else {
		skipped(CheckUpload)
	}

	if ctx.Err() == nil {
		start(CheckBufferbloat)
		finish(runBufferbloat(ctx, opts, idle, download, emit))
	} else {
		skipped(CheckBufferbloat)
	}

	return complete()
}

// finalize computes scores, grade, counts and the verdict.
func finalize(report *Report) *Report {
	report.FinishedAt = time.Now()
	report.DurationMS = report.FinishedAt.Sub(report.StartedAt).Milliseconds()

	var weighted, weights float64
	var issues []Issue
	for _, res := range report.Results {
		switch res.Status {
		case StatusPass:
			report.Summary.Pass++
		case StatusWarn:
			report.Summary.Warn++
		case StatusFail:
			report.Summary.Fail++
		default:
			report.Summary.Skip++
		}
		issues = append(issues, res.Issues...)
		weight := Definition(res.ID).Weight
		if res.Status == StatusSkip || weight == 0 {
			continue
		}
		weighted += weight * res.Score
		weights += weight
	}
	if weights > 0 {
		report.Summary.Score = round1(weighted / weights)
	}
	report.Summary.Grade = Grade(report.Summary.Score)
	report.Summary.Verdict = verdict(report.Summary.Score)

	sort.SliceStable(issues, func(i, j int) bool {
		return issues[i].Severity.Severity() < issues[j].Severity.Severity()
	})
	if len(issues) > 12 {
		issues = issues[:12]
	}
	report.Summary.Issues = issues
	return report
}

// Grade maps a score to a letter grade.
func Grade(score float64) string {
	switch {
	case score >= 95:
		return "A+"
	case score >= 90:
		return "A"
	case score >= 85:
		return "A-"
	case score >= 80:
		return "B+"
	case score >= 75:
		return "B"
	case score >= 70:
		return "B-"
	case score >= 65:
		return "C+"
	case score >= 60:
		return "C"
	case score >= 50:
		return "D"
	default:
		return "F"
	}
}

func verdict(score float64) string {
	switch {
	case score >= 90:
		return "Your internet connection is healthy end to end."
	case score >= 80:
		return "The connection works well, with a few rough edges."
	case score >= 65:
		return "The connection works but shows noticeable quality issues."
	case score >= 45:
		return "The connection is degraded and may be unreliable."
	default:
		return "The connection is failing essential end-to-end checks."
	}
}
