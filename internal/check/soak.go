package check

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

// SoakOptions configures a long-running stability watch.
type SoakOptions struct {
	// Interval is the pause between probe rounds.
	Interval time.Duration
	// Duration bounds the watch. Zero or negative runs until canceled.
	Duration time.Duration
	// Timeout bounds each individual probe.
	Timeout time.Duration
	// Domains are resolved on every round, rotating through the list.
	Domains []string
	// MaxSamples caps the timeline stored in the report.
	MaxSamples int
}

var soakLatencyTargets = []string{"1.1.1.1:443", "8.8.8.8:443"}

// soakSummary derives min, median, p95, max and total loss from a sample list.
type soakAggregate struct {
	Min        float64
	Median     float64
	P95        float64
	Max        float64
	Avg        float64
	Jitter     float64
	Loss       float64
	Probes     int
	OKProbes   int
	Samples    []float64
	RoundCount int
}

func aggregateSoak(samples []SoakSample) soakAggregate {
	agg := soakAggregate{RoundCount: len(samples)}
	var rtts []float64
	for _, s := range samples {
		if s.Loss < 100 && s.Latency > 0 {
			rtts = append(rtts, s.Latency)
		}
	}
	if len(rtts) == 0 {
		return agg
	}
	agg.Samples = rtts
	agg.Min = round1(rtts[0])
	agg.Max = round1(rtts[0])
	for _, v := range rtts {
		agg.Min = min(agg.Min, round1(v))
		agg.Max = max(agg.Max, round1(v))
	}
	st := Summarize(rtts, 0)
	agg.Avg = st.Avg
	agg.Jitter = st.Jitter
	sorted := append([]float64(nil), rtts...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		agg.Median = round1(sorted[mid])
	} else {
		agg.Median = round1((sorted[mid-1] + sorted[mid]) / 2)
	}
	agg.P95 = st.P95
	return agg
}

// worstWindow finds the 60 second window with the lowest mean health score.
// Ties fall back to the window with the highest average latency.
func worstWindow(samples []SoakSample, window time.Duration) (atMS int64, latency, loss, score float64, ok bool) {
	if len(samples) == 0 {
		return 0, 0, 0, 0, false
	}
	windowMS := window.Milliseconds()
	bestScore := 1e9
	type acc struct {
		latSum float64
		latN   int
		loss   float64
		score  float64
		n      int
	}
	compute := func(from, to int) (float64, float64, float64) {
		var a acc
		for _, s := range samples[from:to] {
			a.n++
			a.loss += s.Loss
			a.score += s.Score
			if s.Loss < 100 && s.Latency > 0 {
				a.latSum += s.Latency
				a.latN++
			}
		}
		if a.n == 0 {
			return 0, 0, 0
		}
		avg := 0.0
		if a.latN > 0 {
			avg = a.latSum / float64(a.latN)
		}
		return round1(avg), round1(a.loss / float64(a.n)), round1(a.score / float64(a.n))
	}
	span := samples[len(samples)-1].AtMS - samples[0].AtMS
	full := span >= windowMS
	for i := range samples {
		startAt := samples[i].AtMS
		if i > 0 {
			// A window that runs past the end of the timeline is partial;
			// only use one when the whole watch is shorter than the window.
			if !full || startAt > samples[len(samples)-1].AtMS-windowMS {
				break
			}
		}
		j := i
		for j < len(samples) && samples[j].AtMS < startAt+windowMS {
			j++
		}
		avg, wloss, wscore := compute(i, j)
		if !ok || wscore < bestScore || (wscore == bestScore && avg > latency) {
			ok = true
			bestScore = wscore
			atMS = startAt
			latency = avg
			loss = wloss
			score = wscore
		}
	}
	return atMS, latency, loss, score, ok
}

// RunSoak watches connection stability for a period of time, probing lightly
// and aggregating loss, latency percentiles and the worst 60 second window.
func RunSoak(ctx context.Context, opts SoakOptions, emit func(Event)) *Report {
	soakStart := time.Now()
	report := &Report{
		Schema:      1,
		Version:     Version,
		StartedAt:   soakStart,
		GeneratedBy: "uplink",
	}
	if hostname, err := os.Hostname(); err == nil {
		report.Host = HostInfo{Hostname: hostname, OS: runtime.GOOS, Arch: runtime.GOARCH}
	} else {
		report.Host = HostInfo{OS: runtime.GOOS, Arch: runtime.GOARCH}
	}

	info := discoverLink()
	report.Network.Interface = info.Interface
	report.Network.LocalIP = info.LocalIP
	report.Network.Gateway = info.Gateway
	report.Network.MTU = info.MTU
	report.Network.IPv6 = len(info.IPv6) > 0
	report.Network.WiFi = info.WiFi
	probeOpts := Options{Interface: info.Interface, Gateway: info.Gateway, WiFi: info.WiFi != nil, IPv6Addrs: info.IPv6}
	monitor := startLinkMonitor(ctx, info.Interface, info.WiFi != nil, report.StartedAt)
	defer monitor.Stop()

	interval := opts.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	opts.Timeout = timeout
	maxSamples := opts.MaxSamples
	if maxSamples <= 0 {
		maxSamples = 2000
	}

	// Baseline counters for the delta shown in the stability result.
	baselineCounters := make(chan adapterCounters, 1)
	go func() {
		c, ok := readAdapterCounters(info.Interface)
		if !ok {
			c = adapterCounters{}
		}
		baselineCounters <- c
	}()

	// Total probe counters used for loss and DNS/TCP failure rates.
	dnsChecks, dnsFailures := 0, 0
	tcpChecks, tcpFailures := 0, 0
	probeSent, probeOK := 0, 0
	var probeRTTs []float64
	var samples []SoakSample

	if opts.Duration > 0 {
		emit(Event{Type: EventProgress, ID: "soak", Progress: 0.01, Note: fmt.Sprintf("Watching for %s every %s", opts.Duration, interval)})
	}

	deadline := time.Time{}
	if opts.Duration > 0 {
		deadline = report.StartedAt.Add(opts.Duration)
	}

	round := 0
	for {
		if ctx.Err() != nil {
			break
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			break
		}
		roundStart := time.Now()

		// Latency and loss.
		var roundRTTs []float64
		okProbes, sent := 0, 0
		for _, addr := range soakLatencyTargets {
			if ctx.Err() != nil {
				break
			}
			sent++
			rtt, err := tcpRTT(ctx, addr, timeout)
			if err == nil {
				okProbes++
				roundRTTs = append(roundRTTs, rtt)
				probeRTTs = append(probeRTTs, rtt)
			}
		}
		probeSent += sent
		probeOK += okProbes
		sample := SoakSample{AtMS: time.Since(report.StartedAt).Milliseconds(), Score: 100}
		if sent > 0 {
			sample.Loss = round1(float64(sent-okProbes) / float64(sent) * 100)
		}
		if len(roundRTTs) > 0 {
			st := Summarize(roundRTTs, 0)
			sample.Latency = st.Avg
			sample.Score = scoreLatency(Stats{Avg: st.Avg, Jitter: st.Jitter, Loss: sample.Loss, Recv: okProbes, Sent: sent})
		} else {
			sample.Score = 0
			if len(roundRTTs) == 0 && sent > 0 {
				sample.Latency = 0
			}
		}
		sample.Score = round1(sample.Score)

		// System DNS lookup.
		dnsChecks++
		domains := opts.Domains
		if len(domains) == 0 {
			domains = []string{"cloudflare.com", "github.com", "wikipedia.org"}
		}
		domain := domains[round%len(domains)]
		queryCtx, cancel := context.WithTimeout(ctx, timeout)
		_, dnsErr := resolverFor("system", timeout).LookupHost(queryCtx, domain)
		cancel()
		if dnsErr != nil {
			dnsFailures++
			sample.Score = round1(max(0, sample.Score-15))
		}

		// End-to-end TCP reachability.
		tcpChecks++
		tcpErr := error(nil)
		if ctx.Err() == nil {
			_, tcpErr = tcpRTT(ctx, "cloudflare.com:443", timeout)
		} else {
			tcpErr = ctx.Err()
		}
		if tcpErr != nil {
			tcpFailures++
			sample.Score = round1(max(0, sample.Score-15))
		}

		if len(samples) < maxSamples {
			samples = append(samples, sample)
		} else {
			samples[round%maxSamples] = sample
		}
		round++

		progress := 0.0
		if opts.Duration > 0 {
			progress = Clamp(float64(time.Since(report.StartedAt))/float64(opts.Duration), 0, 0.99)
		} else {
			progress = Clamp(float64(round)/100.0, 0, 0.99)
		}
		note := fmt.Sprintf("round %d · %s · loss %.0f%% · score %.0f", round, FormatMS(sample.Latency), sample.Loss, sample.Score)
		if dnsErr != nil {
			note += " · DNS failed"
		}
		if tcpErr != nil {
			note += " · TCP failed"
		}
		emit(Event{Type: EventProgress, ID: "soak", Progress: progress, Note: note})

		wait := interval - time.Since(roundStart)
		if wait < 0 {
			wait = 0
		}
		if !deadline.IsZero() {
			if remaining := time.Until(deadline); remaining < wait {
				wait = max(0, remaining)
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}

	monitor.Stop()
	monitorSamples, events := monitor.Snapshot()
	report.Stability = events
	_ = monitorSamples

	agg := aggregateSoak(samples)
	totalLoss := 0.0
	if probeSent > 0 {
		totalLoss = round1(float64(probeSent-probeOK) / float64(probeSent) * 100)
	}

	window := 60 * time.Second
	if opts.Duration > 0 && opts.Duration < window {
		window = opts.Duration
	}
	worstAt, worstLat, worstLoss, _, hasWindow := worstWindow(samples, window)
	soak := &SoakInfo{
		Iterations:  round,
		IntervalMS:  interval.Milliseconds(),
		DurationMS:  time.Since(report.StartedAt).Milliseconds(),
		WindowMS:    window.Milliseconds(),
		TotalLoss:   totalLoss,
		DNSChecks:   dnsChecks,
		DNSFailures: dnsFailures,
		TCPChecks:   tcpChecks,
		TCPFailures: tcpFailures,
		Samples:     samples,
	}
	if hasWindow {
		soak.WorstAtMS = worstAt
		soak.WorstLatency = worstLat
		soak.WorstLoss = worstLoss
	}
	report.Soak = soak

	stability := buildSoakStability(probeOpts, report.StartedAt, events, <-baselineCounters)
	report.Results = append(report.Results,
		soakLatencyResult(probeRTTs, probeSent, probeOK, agg, soak),
		soakDNSResult(dnsChecks, dnsFailures),
		soakTCPResult(tcpChecks, tcpFailures),
		stability,
	)

	finalize(report)
	if report.Soak != nil {
		report.Summary.Verdict = soakVerdict(report)
	}
	emit(Event{Type: EventDone, Report: report})
	return report
}

func soakLatencyResult(rtts []float64, sent, ok int, agg soakAggregate, info *SoakInfo) Result {
	res := Result{ID: CheckLatency, Title: Definition(CheckLatency).Title, Category: Definition(CheckLatency).Category}
	st := Summarize(rtts, sent)
	if sent == 0 || ok == 0 {
		res.Status = StatusFail
		res.Score = 0
		res.Message = "No latency probe succeeded during the watch."
		res.Issues = append(res.Issues, Issue{Check: CheckLatency, Severity: StatusFail, Message: "Every latency probe failed.", Hint: "The connection was down for the whole watch window."})
		return res
	}
	res.Samples = rtts
	res.Metrics = append(res.Metrics,
		Metric{Label: "Min / median", Value: fmt.Sprintf("%s / %s", FormatMS(agg.Min), FormatMS(agg.Median))},
		Metric{Label: "P95 / max", Value: fmt.Sprintf("%s / %s", FormatMS(agg.P95), FormatMS(agg.Max))},
		Metric{Label: "Mean / jitter", Value: fmt.Sprintf("%s / %s", FormatMS(st.Avg), FormatMS(st.Jitter))},
		Metric{Label: "Loss", Value: fmt.Sprintf("%.0f%% (%d of %d probes failed)", st.Loss, sent-ok, sent), Hint: "TCP handshake probes to Cloudflare and Google"},
	)
	if info.WorstAtMS > 0 || info.WorstLatency > 0 {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Worst 60s window",
			Value: fmt.Sprintf("+%s · %s avg · %.0f%% loss", formatOffset(info.WorstAtMS), FormatMS(info.WorstLatency), info.WorstLoss),
			Hint:  fmt.Sprintf("window starts at +%s into the watch", formatOffset(info.WorstAtMS)),
		})
	}
	res.Score = scoreLatency(st)
	res.Status = StatusPass
	switch {
	case st.Loss >= 5 || st.Avg > 150:
		res.Status = StatusFail
		res.Issues = append(res.Issues, Issue{
			Check: CheckLatency, Severity: StatusFail,
			Message: fmt.Sprintf("Unstable path: %.0f%% probe loss, %s average latency over the watch.", st.Loss, FormatMS(st.Avg)),
			Hint:    "Packet loss and high latency during a light watch usually mean a congested link, Wi-Fi interference or an ISP fault.",
		})
	case st.Loss > 0.5 || st.Jitter > 25 || st.Avg > 80:
		res.Status = StatusWarn
		res.Issues = append(res.Issues, Issue{
			Check: CheckLatency, Severity: StatusWarn,
			Message: fmt.Sprintf("Intermittent instability: %.1f%% probe loss, %s jitter, %s average latency.", st.Loss, FormatMS(st.Jitter), FormatMS(st.Avg)),
			Hint:    "Even brief loss breaks calls and gaming. Check the worst window and correlate it with link events.",
		})
	}
	res.Message = fmt.Sprintf("%s median, p95 %s, %.1f%% loss over %d rounds.", FormatMS(agg.Median), FormatMS(agg.P95), st.Loss, info.Iterations)
	return res
}

func soakDNSResult(checks, failures int) Result {
	res := Result{ID: CheckDNS, Title: Definition(CheckDNS).Title, Category: Definition(CheckDNS).Category}
	if checks == 0 {
		res.Status = StatusSkip
		res.Message = "No DNS probes were taken."
		return res
	}
	failRate := float64(failures) / float64(checks)
	res.Metrics = append(res.Metrics, Metric{
		Label: "System resolver",
		Value: fmt.Sprintf("%d/%d lookups ok", checks-failures, checks),
		Hint:  "rotating test domains resolved through the OS resolver",
	})
	res.Score = round1(Clamp(100-failRate*100, 0, 100))
	res.Status = StatusPass
	switch {
	case failRate >= 0.05:
		res.Status = StatusFail
		res.Issues = append(res.Issues, Issue{
			Check: CheckDNS, Severity: StatusFail,
			Message: fmt.Sprintf("%d of %d DNS lookups failed during the watch (%.0f%%).", failures, checks, failRate*100),
			Hint:    "Intermittent DNS failures look like random site outages. Check the router DNS forwarder or set a public resolver.",
		})
	case failures > 0:
		res.Status = StatusWarn
		res.Issues = append(res.Issues, Issue{
			Check: CheckDNS, Severity: StatusWarn,
			Message: fmt.Sprintf("%d of %d DNS lookups failed during the watch.", failures, checks),
			Hint:    "A single failure may be transient; repeated failures point at the resolver.",
		})
	}
	res.Message = fmt.Sprintf("%d of %d lookups failed.", failures, checks)
	return res
}

func soakTCPResult(checks, failures int) Result {
	res := Result{ID: CheckTCP, Title: Definition(CheckTCP).Title, Category: Definition(CheckTCP).Category}
	if checks == 0 {
		res.Status = StatusSkip
		res.Message = "No TCP probes were taken."
		return res
	}
	failRate := float64(failures) / float64(checks)
	res.Metrics = append(res.Metrics, Metric{
		Label: "cloudflare.com:443",
		Value: fmt.Sprintf("%d/%d handshakes ok", checks-failures, checks),
		Hint:  "measured after DNS resolution",
	})
	res.Score = round1(Clamp(100-failRate*100, 0, 100))
	res.Status = StatusPass
	switch {
	case failRate >= 0.05:
		res.Status = StatusFail
		res.Issues = append(res.Issues, Issue{
			Check: CheckTCP, Severity: StatusFail,
			Message: fmt.Sprintf("%d of %d TCP handshakes failed during the watch (%.0f%%).", failures, checks, failRate*100),
			Hint:    "Repeated TCP failures mean the path drops connections; compare with gateway and latency evidence.",
		})
	case failures > 0:
		res.Status = StatusWarn
		res.Issues = append(res.Issues, Issue{
			Check: CheckTCP, Severity: StatusWarn,
			Message: fmt.Sprintf("%d of %d TCP handshakes failed during the watch.", failures, checks),
			Hint:    "Transient handshake failures usually match the loss seen in the latency timeline.",
		})
	}
	res.Message = fmt.Sprintf("%d of %d handshakes failed.", failures, checks)
	return res
}

func buildSoakStability(opts Options, startedAt time.Time, events []LinkEvent, before adapterCounters) Result {
	after, hasCounters := readAdapterCounters(opts.Interface)
	counters, hasCounters := counterDelta(before, after, hasCounters)
	return buildStabilityResult(stabilityInput{
		Events:      events,
		Counters:    counters,
		HasCounters: hasCounters,
		Wireless:    opts.WiFi,
	})
}

func soakVerdict(report *Report) string {
	soak := report.Soak
	if soak == nil {
		return report.Summary.Verdict
	}
	switch {
	case report.Summary.Fail > 0:
		return fmt.Sprintf("Connection is unstable: failed %d check(s) during the watch.", report.Summary.Fail)
	case report.Summary.Warn > 0:
		return fmt.Sprintf("Mostly stable with %d warning(s) over %s.", report.Summary.Warn, formatDurationShort(time.Duration(soak.DurationMS)*time.Millisecond))
	default:
		return fmt.Sprintf("No instability observed over %s (%d rounds, %.1f%% loss).", formatDurationShort(time.Duration(soak.DurationMS)*time.Millisecond), soak.Iterations, soak.TotalLoss)
	}
}

func formatDurationShort(d time.Duration) string {
	if d >= time.Hour {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", d.Hours()), ".0") + "h"
	}
	if d >= time.Minute {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", d.Minutes()), ".0") + "m"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", d.Seconds()), ".0") + "s"
}
