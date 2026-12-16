package check

import (
	"context"
	"fmt"
	"net"
	"time"
)

type latencyTarget struct {
	Label      string
	Addr       string
	Stats      Stats
	RawSamples []float64
}

// tcpRTT measures a full TCP handshake round trip, which works unprivileged on
// every OS and closely tracks ICMP latency.
func tcpRTT(ctx context.Context, addr string, timeout time.Duration) (float64, error) {
	dialer := net.Dialer{Timeout: timeout}
	start := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	elapsed := float64(time.Since(start).Microseconds()) / 1000
	_ = conn.Close()
	return round1(elapsed), nil
}

func combineLatency(targets []latencyTarget) Stats {
	var all []float64
	combined := Stats{}
	jitterSum := 0.0
	withSamples := 0
	for _, t := range targets {
		all = append(all, t.RawSamples...)
		combined.Recv += t.Stats.Recv
		combined.Sent += t.Stats.Sent
		if t.Stats.Recv > 0 {
			if withSamples == 0 {
				combined.Min = t.Stats.Min
				combined.Max = t.Stats.Max
				combined.P95 = t.Stats.P95
			} else {
				combined.Min = min(combined.Min, t.Stats.Min)
				combined.Max = max(combined.Max, t.Stats.Max)
				combined.P95 = max(combined.P95, t.Stats.P95)
			}
			jitterSum += t.Stats.Jitter
			withSamples++
		}
	}
	if len(all) > 0 {
		combined.Avg = Summarize(all, 0).Avg
	}
	if withSamples > 0 {
		combined.Jitter = round1(jitterSum / float64(withSamples))
	}
	if combined.Sent > 0 {
		combined.Loss = round1(float64(combined.Sent-combined.Recv) / float64(combined.Sent) * 100)
	}
	return combined
}

// probeGateway measures the first hop. ICMP is preferred because routers answer
// it directly; a TCP handshake to a closed port is the unprivileged fallback.
func probeGateway(ctx context.Context, gw string, timeout time.Duration, samples int) *GatewayInfo {
	if !isIPv4(gw) {
		return nil
	}
	if samples < 3 {
		samples = 3
	}
	if timeout > 900*time.Millisecond {
		timeout = 900 * time.Millisecond
	}
	if timeout < 200*time.Millisecond {
		timeout = 200 * time.Millisecond
	}

	times := pingHost(ctx, gw, samples, timeout)
	source := "icmp"
	if len(times) == 0 {
		for _, port := range []string{"1", "9", "80", "443", "53"} {
			var got []float64
			for i := 0; i < samples && ctx.Err() == nil; i++ {
				rtt, ok := tcpProbe(ctx, net.JoinHostPort(gw, port), timeout)
				if ok {
					got = append(got, rtt)
				}
			}
			if len(got) > 0 {
				times = got
				source = "tcp/" + port
				break
			}
		}
	}
	if len(times) == 0 {
		return nil
	}
	return &GatewayInfo{Address: gw, Source: source, Stats: Summarize(times, samples)}
}

// runLatency samples TCP handshakes against three independent anycast networks.
func runLatency(ctx context.Context, opts Options, emit func(Event)) (Result, *GatewayInfo) {
	started := time.Now()
	res := Result{ID: CheckLatency, Title: "Latency & jitter", Category: "Quality"}

	targets := []latencyTarget{
		{Label: "Cloudflare", Addr: "1.1.1.1:443"},
		{Label: "Google", Addr: "8.8.8.8:443"},
		{Label: "Quad9", Addr: "9.9.9.9:443"},
	}
	samples := opts.Samples
	if samples < 4 {
		samples = 4
	}

	var gateway *GatewayInfo
	if opts.Gateway != "" {
		emit(Event{Type: EventProgress, ID: CheckLatency, Progress: 0.01, Note: "Probing gateway " + opts.Gateway})
		// First-hop probes are informational and ping spacing is 1 s on several
		// platforms, so cap them at three samples to keep the run fast.
		gateway = probeGateway(ctx, opts.Gateway, opts.Timeout, min(samples, 3))
	}

	total := samples * len(targets)
	done := 0
	var timeline []float64

	for i := range targets {
		var samplesForTarget []float64
		for n := 0; n < samples; n++ {
			if ctx.Err() != nil {
				break
			}
			rtt, err := tcpRTT(ctx, targets[i].Addr, opts.Timeout)
			if err == nil {
				samplesForTarget = append(samplesForTarget, rtt)
				timeline = append(timeline, rtt)
			}
			done++
			note := targets[i].Label
			if err == nil {
				note = fmt.Sprintf("%s · %s", note, FormatMS(rtt))
			}
			emit(Event{
				Type:     EventProgress,
				ID:       CheckLatency,
				Progress: float64(done) / float64(total),
				Note:     note,
			})
			select {
			case <-ctx.Done():
			case <-time.After(30 * time.Millisecond):
			}
		}
		targets[i].Stats = Summarize(samplesForTarget, samples)
		targets[i].RawSamples = samplesForTarget
	}

	combined := combineLatency(targets)
	res.Samples = timeline
	res.Score = scoreLatency(combined)

	for _, t := range targets {
		res.Metrics = append(res.Metrics, Metric{
			Label: t.Label,
			Value: fmt.Sprintf("%s avg · %s max · %.0f%% loss", FormatMS(t.Stats.Avg), FormatMS(t.Stats.Max), t.Stats.Loss),
			Hint:  fmt.Sprintf("jitter %s · p95 %s", FormatMS(t.Stats.Jitter), FormatMS(t.Stats.P95)),
		})
	}
	if gateway != nil {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Gateway",
			Value: fmt.Sprintf("%s · %s avg · %.0f%% loss", gateway.Address, FormatMS(gateway.Stats.Avg), gateway.Stats.Loss),
			Hint:  fmt.Sprintf("%s · jitter %s · p95 %s", gateway.Source, FormatMS(gateway.Stats.Jitter), FormatMS(gateway.Stats.P95)),
		})
	} else if opts.Gateway == "" {
		res.Metrics = append(res.Metrics, Metric{Label: "Gateway", Value: "not detected", Hint: "first hop was not probed"})
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Samples", Value: fmt.Sprintf("%d successful of %d", combined.Recv, combined.Sent)},
		Metric{Label: "Jitter", Value: FormatMS(combined.Jitter), Hint: "mean absolute change between probes"},
		Metric{Label: "Loss", Value: fmt.Sprintf("%.0f%%", combined.Loss)},
		Metric{Label: "Method", Value: "TCP handshake", Hint: "no ICMP — RTT is slightly higher than ping"},
	)

	switch {
	case combined.Recv == 0:
		res.Status = StatusFail
		res.Message = "No TCP handshake succeeded — the internet path is unreachable."
		res.Issues = append(res.Issues, Issue{
			Check: CheckLatency, Severity: StatusFail,
			Message: "Every latency probe failed.",
			Hint:    "Check the local link, firewall rules and whether port 443 is blocked.",
		})
	case res.Score < 50:
		res.Status = StatusFail
		res.Message = fmt.Sprintf("Poor responsiveness: %s average, %.0f%% loss.", FormatMS(combined.Avg), combined.Loss)
	default:
		if res.Score < 80 {
			res.Status = StatusWarn
		} else {
			res.Status = StatusPass
		}
		res.Message = fmt.Sprintf("%s avg · %s jitter · %.0f%% loss.", FormatMS(combined.Avg), FormatMS(combined.Jitter), combined.Loss)
	}

	if combined.Loss >= 10 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckLatency, Severity: StatusFail,
			Message: fmt.Sprintf("%.0f%% of probes were lost.", combined.Loss),
			Hint:    "Heavy loss usually means weak Wi-Fi, a bad cable or an ISP problem.",
		})
	} else if combined.Loss >= 2 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckLatency, Severity: StatusWarn,
			Message: fmt.Sprintf("%.0f%% probe loss detected.", combined.Loss),
			Hint:    "Even small loss causes stalls in calls, games and page loads.",
		})
	}
	if combined.Avg > 150 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckLatency, Severity: StatusWarn,
			Message: fmt.Sprintf("Average round trip is high (%s).", FormatMS(combined.Avg)),
			Hint:    "Compare with a wired connection to isolate Wi-Fi from the ISP.",
		})
	}
	if combined.Jitter > 30 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckLatency, Severity: StatusWarn,
			Message: fmt.Sprintf("Jitter is high (%s).", FormatMS(combined.Jitter)),
			Hint:    "Unstable latency hurts real-time audio and video more than raw speed.",
		})
	}

	if gateway != nil {
		switch {
		case gateway.Stats.Loss >= 2:
			res.Issues = append(res.Issues, Issue{
				Check: CheckLatency, Severity: StatusWarn,
				Message: fmt.Sprintf("The gateway %s drops %.0f%% of probes.", gateway.Address, gateway.Stats.Loss),
				Hint:    "Loss on the first hop points at the local link, not the ISP. Check Wi-Fi signal, cabling and the router.",
			})
			if res.Status == StatusPass {
				res.Status = StatusWarn
			}
		case gateway.Stats.Jitter > 10:
			res.Issues = append(res.Issues, Issue{
				Check: CheckLatency, Severity: StatusWarn,
				Message: fmt.Sprintf("The gateway %s answers with %.1f ms of jitter.", gateway.Address, gateway.Stats.Jitter),
				Hint:    "A noisy first hop is usually Wi-Fi contention, a busy router or a bad cable.",
			})
			if res.Status == StatusPass {
				res.Status = StatusWarn
			}
		}
	}

	res.Duration = time.Since(started)
	return res, gateway
}
