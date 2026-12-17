package check

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"sort"
	"strings"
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

// runIPv6 checks whether advertised IPv6 connectivity actually works. It uses
// the global addresses on the interface that carries the IPv4 default route,
// so virtual adapters (WSL, Hyper-V, VPN) cannot fake IPv6 connectivity.
func runIPv6(ctx context.Context, opts Options, v4Avg float64, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckIPv6, Title: "IPv6", Category: "Network"}
	addrs := opts.IPv6Addrs
	if len(addrs) == 0 && opts.Interface == "" {
		// Callers that did not run link discovery get the best-effort global
		// list. When discovery ran and found no IPv6 on the default-route
		// interface, the result must be a skip: scanning every interface here
		// would let WSL, Hyper-V or VPN adapters fake IPv6 connectivity.
		addrs = globalIPv6Addrs()
	}

	if len(addrs) == 0 {
		res.Status = StatusSkip
		res.Message = "No global IPv6 address on the default route — the device is IPv4 only."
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
		if ctx.Err() != nil {
			break
		}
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
			Message: "IPv6 is configured on the default route but appears broken.",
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
		v6Avg := st.Avg
		res.Metrics = append(res.Metrics, Metric{
			Label: "TCP RTT",
			Value: FormatMS(v6Avg),
			Hint:  "TCP handshake to Cloudflare over IPv6",
		})
		if v4Avg > 0 {
			diff := round1(v6Avg - v4Avg)
			hint := fmt.Sprintf("IPv4 TCP RTT %s", FormatMS(v4Avg))
			value := "about the same as IPv4"
			switch {
			case diff > 5:
				value = fmt.Sprintf("+%s slower than IPv4", FormatMS(diff))
				res.Issues = append(res.Issues, Issue{
					Check: CheckIPv6, Severity: StatusWarn,
					Message: fmt.Sprintf("IPv6 is %s slower than IPv4 (%s vs %s TCP RTT).", FormatMS(diff), FormatMS(v6Avg), FormatMS(v4Avg)),
					Hint:    "A slow IPv6 path can add stalls when browsers prefer IPv6. Compare paths to the same target; TCP RTT is slightly higher than ping on both families.",
				})
				if res.Status == StatusPass {
					res.Status = StatusWarn
				}
			case diff < -5:
				value = fmt.Sprintf("%s faster than IPv4", FormatMS(-diff))
			}
			res.Metrics = append(res.Metrics, Metric{Label: "vs IPv4", Value: value, Hint: hint})
		}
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
	report.Network.WiFi = info.WiFi
	opts.Interface = info.Interface
	opts.Gateway = info.Gateway
	opts.WiFi = info.WiFi != nil
	opts.IPv6Addrs = info.IPv6
	opts.MTU = info.MTU
	finish(linkRes)

	if ctx.Err() != nil {
		for _, d := range Definitions[1:] {
			skipped(d.ID)
		}
		return complete()
	}

	// Baseline adapter counters are read in the background so the delta
	// reflects errors that happened during this run, not since boot.
	baselineCounters := make(chan adapterCounters, 1)
	go func() {
		c, ok := readAdapterCounters(info.Interface)
		if !ok {
			c = adapterCounters{}
		}
		baselineCounters <- c
	}()

	start(CheckWiFi)
	finish(runWiFi(ctx, opts, emit))

	// The link monitor runs for the whole session so speed-test stalls and
	// latency spikes can be correlated with wireless transitions.
	monitor := startLinkMonitor(ctx, info.Interface, info.WiFi != nil, report.StartedAt)
	defer monitor.Stop()

	start(CheckDNS)
	finish(runDNS(ctx, opts, emit))

	var idle Stats
	if ctx.Err() == nil {
		start(CheckLatency)
		lat, gateway := runLatency(ctx, opts, emit)
		report.Gateway = gateway
		finish(lat)
		idle = Summarize(lat.Samples, 0)
		if lat.Status == StatusFail && idle.Recv < 4 {
			// A failing latency check with almost no replies cannot anchor a
			// bufferbloat comparison, but a degraded link with enough samples
			// still benefits from the relative loaded-latency measurement.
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
		finish(runIPv6(ctx, opts, idle.Avg, emit))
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

	var upload uploadMeta
	if ctx.Err() == nil {
		start(CheckUpload)
		upRes, meta := runUpload(ctx, opts, emit)
		upload = meta
		finish(upRes)
	} else {
		skipped(CheckUpload)
	}

	if ctx.Err() == nil {
		start(CheckBufferbloat)
		finish(runBufferbloat(ctx, opts, idle, download, upload, emit))
	} else {
		skipped(CheckBufferbloat)
	}

	monitor.Stop()
	samples, events := monitor.Snapshot()
	report.Stability = events
	if ctx.Err() == nil {
		start(CheckStability)
		finish(runStability(opts, report.StartedAt, samples, events, <-baselineCounters, emit))
	} else {
		skipped(CheckStability)
	}

	if ctx.Err() == nil {
		start(CheckRoute)
		finish(runRoute(ctx, opts, emit))
	} else {
		skipped(CheckRoute)
	}

	return complete()
}

// finalize computes scores, grade, counts, cause and the verdict.
func finalize(report *Report) *Report {
	report.FinishedAt = time.Now()
	report.DurationMS = report.FinishedAt.Sub(report.StartedAt).Milliseconds()

	var weighted, weights float64
	var issues []Issue
	byID := map[string]Result{}
	for _, res := range report.Results {
		byID[res.ID] = res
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
	report.Summary.Verdict = verdict(report.Summary.Score, report.Summary.Warn, report.Summary.Fail)
	report.Summary.Cause, report.Summary.Evidence = diagnose(report, byID)

	sort.SliceStable(issues, func(i, j int) bool {
		return issues[i].Severity.Severity() < issues[j].Severity.Severity()
	})
	if len(issues) > 12 {
		issues = issues[:12]
	}
	report.Summary.Issues = issues
	return report
}

// diagnose attributes an unhealthy result to the most likely layer using the
// evidence collected by the checks. It never overrides the verdict; it only
// explains where to look first.
func diagnose(report *Report, byID map[string]Result) (string, []string) {
	var evidence []string
	add := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		for _, existing := range evidence {
			if existing == msg {
				return
			}
		}
		if len(evidence) < 4 {
			evidence = append(evidence, msg)
		}
	}

	weightedProblem := false
	for _, res := range report.Results {
		w := Definition(res.ID).Weight
		if w > 0 && (res.Status == StatusWarn || res.Status == StatusFail) {
			weightedProblem = true
		}
	}

	// Wireless evidence: weak signal, band steering, roaming or channel churn.
	wirelessBad := false
	if wifi, ok := byID[CheckWiFi]; ok && wifi.Status == StatusWarn {
		wirelessBad = true
		for _, issue := range wifi.Issues {
			add("Wi-Fi: %s", issue.Message)
		}
		if len(wifi.Issues) == 0 && wifi.Message != "" {
			add("Wi-Fi: %s", wifi.Message)
		}
	}
	if stab, ok := byID[CheckStability]; ok && stab.Status == StatusWarn {
		for _, issue := range stab.Issues {
			msg := issue.Message
			low := strings.ToLower(msg)
			if strings.Contains(low, "band") || strings.Contains(low, "roam") ||
				strings.Contains(low, "channel") || strings.Contains(low, "wireless") ||
				strings.Contains(low, "latency spiked") {
				wirelessBad = true
				add("Stability: %s", msg)
			}
		}
	}

	// First-hop evidence.
	localBad := false
	if gw := report.Gateway; gw != nil {
		st := gw.Stats
		if st.Loss >= 2 || st.Jitter > 10 {
			localBad = true
			add("Gateway %s: %.0f%% loss, %s avg, %s jitter (%s)", gw.Address, st.Loss, FormatMS(st.Avg), FormatMS(st.Jitter), gw.Source)
		} else if !wirelessBad {
			add("Gateway %s: %.0f%% loss, %s avg, %s jitter (%s)", gw.Address, st.Loss, FormatMS(st.Avg), FormatMS(st.Jitter), gw.Source)
		}
	}

	// Operator path evidence.
	lat, hasLat := byID[CheckLatency]
	ispBad := false
	if hasLat {
		if lat.Status == StatusFail || (lat.Status == StatusWarn && !localBad) {
			ispBad = true
		}
		for _, issue := range lat.Issues {
			low := strings.ToLower(issue.Message)
			if strings.Contains(low, "gateway") {
				localBad = true
			}
		}
		_ = lat
	}

	// DNS evidence.
	dnsBad := false
	if dns, ok := byID[CheckDNS]; ok && (dns.Status == StatusWarn || dns.Status == StatusFail) {
		dnsBad = true
		for _, issue := range dns.Issues {
			add("DNS: %s", issue.Message)
			if len(evidence) >= 4 {
				break
			}
		}
		if len(dns.Issues) == 0 {
			add("DNS: %s", dns.Message)
		}
	}

	// Transport / web evidence.
	transportBad := false
	for _, id := range []string{CheckTCP, CheckTLS, CheckWeb} {
		if res, ok := byID[id]; ok && (res.Status == StatusWarn || res.Status == StatusFail) {
			transportBad = true
			add("%s: %s", res.Title, res.Message)
		}
	}

	// Speed and bufferbloat evidence (helps confirm an ISP capacity problem).
	speedBad := false
	for _, id := range []string{CheckDownload, CheckUpload, CheckBufferbloat} {
		if res, ok := byID[id]; ok && (res.Status == StatusWarn || res.Status == StatusFail) {
			speedBad = true
		}
	}

	if !weightedProblem && !localBad && !wirelessBad {
		if len(report.Stability) > 0 {
			add("Link monitor observed %d wireless transition(s) with no scored impact.", len(report.Stability))
		}
		if gw := report.Gateway; gw != nil {
			// Already added if gateway was healthy.
		}
		if len(evidence) == 0 {
			add("All scored checks passed.")
		}
		return CauseHealthy, evidence
	}

	// Attribution priority: the most specific layer that shows a problem.
	switch {
	case wirelessBad:
		return CauseWireless, evidence
	case localBad:
		if hasLat {
			add("Latency: %s", lat.Message)
		}
		return CauseLocal, evidence
	case dnsBad && !transportBad && !ispBad && !speedBad:
		return CauseDNS, evidence
	case dnsBad && (ispBad || transportBad || speedBad):
		return CauseISP, evidence
	case ispBad || transportBad || speedBad:
		if dnsBad {
			add("DNS also degraded, but other layers failed independently.")
		}
		return CauseISP, evidence
	case dnsBad:
		return CauseDNS, evidence
	default:
		return CauseUnknown, evidence
	}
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

func verdict(score float64, warn, fail int) string {
	switch {
	case fail > 0 && score >= 80:
		return "The connection mostly works, but at least one check failed."
	case fail > 0 && score >= 65:
		return "The connection works but shows noticeable quality issues and at least one failure."
	case score >= 90 && warn > 0:
		return "The connection is healthy, with minor findings worth a look."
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
