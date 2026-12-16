package check

import (
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// wlanEventCounts queries the Windows WLAN-AutoConfig log for association
// failures, roaming and disconnect events inside the run window.
func wlanEventCounts(startedAt time.Time) map[int]int {
	if runtime.GOOS != "windows" {
		return nil
	}
	minutes := int(time.Since(startedAt).Minutes()) + 2
	if minutes < 2 {
		minutes = 2
	}
	script := fmt.Sprintf(`$s=(Get-Date).AddMinutes(-%d); try { Get-WinEvent -FilterHashtable @{LogName='Microsoft-Windows-WLAN-AutoConfig/Operational'; StartTime=$s; Id=8003,8002,11010} -ErrorAction Stop | Group-Object Id | ForEach-Object { "$($_.Name)=$($_.Count)" } } catch {}`, minutes)
	out := powershellOutput(4*time.Second, script)
	counts := map[int]int{}
	for _, part := range strings.Fields(out) {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		id, _ := strconv.Atoi(k)
		n, _ := strconv.Atoi(v)
		if id > 0 && n > 0 {
			counts[id] = n
		}
	}
	return counts
}

type stabilityInput struct {
	Samples     []monitorSample
	Events      []LinkEvent
	Counters    adapterCounters
	HasCounters bool
	WLANEvents  map[int]int
	Wireless    bool
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func countEvents(events []LinkEvent, kind string) int {
	n := 0
	for _, ev := range events {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

// correlatedSpike finds the largest latency sample within five seconds of a
// transition of the given kind. It compares against the median latency so a
// single outlier does not hide the rest of the timeline.
func correlatedSpike(events []LinkEvent, samples []monitorSample, kind string) (eventMS int64, spike, baseline float64, ok bool) {
	var rtts []float64
	for _, s := range samples {
		if s.OK && s.RTT > 0 {
			rtts = append(rtts, s.RTT)
		}
	}
	if len(rtts) == 0 {
		return 0, 0, 0, false
	}
	baseline = median(rtts)
	threshold := max(40.0, baseline*1.8)
	for _, ev := range events {
		if ev.Kind != kind {
			continue
		}
		at := time.Duration(ev.AtMS) * time.Millisecond
		for _, s := range samples {
			if !s.OK || s.RTT <= threshold {
				continue
			}
			diff := s.At - at
			if diff < 0 {
				diff = -diff
			}
			if diff > 5*time.Second {
				continue
			}
			if s.RTT > spike {
				spike = s.RTT
				eventMS = ev.AtMS
				ok = true
			}
		}
	}
	return eventMS, spike, baseline, ok
}

func formatOffset(ms int64) string {
	secs := ms / 1000
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}

func sortedEventIDs(counts map[int]int) string {
	ids := make([]int, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("%d ×%d", id, counts[id]))
	}
	return strings.Join(parts, " · ")
}

func buildStabilityResult(in stabilityInput) Result {
	res := Result{ID: CheckStability, Title: "Link stability", Category: "Stability", Score: 100, Status: StatusPass}

	bandSwitches := countEvents(in.Events, "band")
	roams := countEvents(in.Events, "bssid")
	channelChanges := countEvents(in.Events, "channel")
	ssidChanges := countEvents(in.Events, "ssid")
	wlanTotal := 0
	for _, n := range in.WLANEvents {
		wlanTotal += n
	}

	okRTTs := make([]float64, 0, len(in.Samples))
	minRSSI, maxRSSI := 0, 0
	for _, s := range in.Samples {
		if s.OK && s.RTT > 0 {
			okRTTs = append(okRTTs, s.RTT)
		}
		if s.RSSI != 0 {
			if minRSSI == 0 || s.RSSI < minRSSI {
				minRSSI = s.RSSI
			}
			if maxRSSI == 0 || s.RSSI > maxRSSI {
				maxRSSI = s.RSSI
			}
		}
	}

	if len(in.Samples) == 0 && len(in.Events) == 0 && !in.HasCounters && wlanTotal == 0 {
		res.Status = StatusSkip
		res.Score = 0
		res.Message = "Skipped — no link telemetry was collected."
		return res
	}

	if len(in.Samples) > 0 {
		st := Summarize(okRTTs, len(in.Samples))
		res.Metrics = append(res.Metrics, Metric{
			Label: "Timeline",
			Value: fmt.Sprintf("%d probes · %s avg · %.0f%% lost", len(in.Samples), FormatMS(st.Avg), st.Loss),
			Hint:  fmt.Sprintf("p95 %s · max %s", FormatMS(st.P95), FormatMS(st.Max)),
		})
	}
	res.Metrics = append(res.Metrics, Metric{Label: "Band switches", Value: countLabel(bandSwitches)})
	res.Metrics = append(res.Metrics, Metric{Label: "Roaming", Value: countLabel(roams)})
	res.Metrics = append(res.Metrics, Metric{Label: "Channel changes", Value: countLabel(channelChanges)})
	if minRSSI != 0 {
		res.Metrics = append(res.Metrics, Metric{Label: "Signal range", Value: fmt.Sprintf("%d → %d dBm", maxRSSI, minRSSI)})
	}
	if in.HasCounters {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Adapter errors",
			Value: strconv.FormatUint(in.Counters.Errors, 10),
			Hint:  in.Counters.Source,
		})
		res.Metrics = append(res.Metrics, Metric{
			Label: "Adapter discards",
			Value: strconv.FormatUint(in.Counters.Discards, 10),
		})
	}
	if len(in.WLANEvents) > 0 {
		res.Metrics = append(res.Metrics, Metric{
			Label: "WLAN events",
			Value: sortedEventIDs(in.WLANEvents),
			Hint:  "8003/8002 = association failure/start, 11010 = roaming",
		})
	}

	issues := 0
	issue := func(severity Status, message, hint string) {
		issues++
		res.Issues = append(res.Issues, Issue{Check: CheckStability, Severity: severity, Message: message, Hint: hint})
	}

	if bandSwitches > 0 {
		transitions := ""
		for _, ev := range in.Events {
			if ev.Kind == "band" {
				transitions = ev.From + " → " + ev.To
				break
			}
		}
		issue(StatusWarn,
			fmt.Sprintf("The Wi-Fi band changed %d time(s) during the run (%s).", bandSwitches, transitions),
			"Band steering or a weak 5 GHz signal bounces clients between bands. Splitting the SSIDs or improving 5 GHz coverage stops the ping-pong.")
	}
	if roams > 0 {
		issue(StatusWarn,
			fmt.Sprintf("The device roamed between access points %d time(s).", roams),
			"Roaming re-associations cause a short stall. Mesh nodes and extenders should overlap coverage with the same SSID.")
	}
	if channelChanges > 1 {
		issue(StatusWarn,
			fmt.Sprintf("The access point changed channel %d times.", channelChanges),
			"Automatic channel selection or DFS radar events force re-associations. Pin a clean, non-DFS channel when possible.")
	}
	if ssidChanges > 0 && bandSwitches == 0 && roams == 0 {
		issue(StatusWarn,
			fmt.Sprintf("The wireless network changed %d time(s) during the run.", ssidChanges),
			"The device may be falling back to a secondary network or a hotspot.")
	}
	if eventMS, spike, baseline, ok := correlatedSpike(in.Events, in.Samples, "band"); ok {
		issue(StatusWarn,
			fmt.Sprintf("Latency spiked to %s within 5 s of a band switch at +%s (median %s).",
				FormatMS(spike), formatOffset(eventMS), FormatMS(baseline)),
			"The spike lines up with the band change, so the switch itself is the likely cause of the stall.")
	} else if eventMS, spike, baseline, ok := correlatedSpike(in.Events, in.Samples, "bssid"); ok {
		issue(StatusWarn,
			fmt.Sprintf("Latency spiked to %s within 5 s of a roam at +%s (median %s).",
				FormatMS(spike), formatOffset(eventMS), FormatMS(baseline)),
			"The spike lines up with the access-point change.")
	}
	if in.HasCounters && in.Counters.Dirty() {
		issue(StatusWarn,
			fmt.Sprintf("The adapter reported %d errors and %d discards during the run.", in.Counters.Errors, in.Counters.Discards),
			"On a wired link errors point at a bad cable or port; on Wi-Fi they suggest interference, a weak signal or a driver problem.")
	}
	if wlanTotal > 0 {
		issue(StatusWarn,
			fmt.Sprintf("Windows logged %d WLAN AutoConfig events during the run (%s).", wlanTotal, sortedEventIDs(in.WLANEvents)),
			"Repeated 8003/8002 events mean the driver keeps re-associating. Update the Wi-Fi driver and router firmware, then test again.")
	}

	switch {
	case issues > 0:
		res.Status = StatusWarn
		res.Score = Clamp(100-float64(issues)*15, 30, 100)
		summary := fmt.Sprintf("%d band switch(es), %d roam(s), %d WLAN event(s), %d adapter error(s)",
			bandSwitches, roams, wlanTotal, in.Counters.Errors)
		if !in.Wireless {
			summary = fmt.Sprintf("%d adapter error(s) and %d discard(s) during the run", in.Counters.Errors, in.Counters.Discards)
		}
		res.Message = "Instability observed: " + summary + "."
	default:
		if in.Wireless {
			res.Message = "No band switches, roaming or adapter errors observed during the run."
		} else {
			res.Message = fmt.Sprintf("No adapter errors observed during the run (%d discards).", in.Counters.Discards)
		}
	}
	return res
}

func countLabel(n int) string {
	if n == 0 {
		return "none"
	}
	return fmt.Sprintf("%d", n)
}

func subCounter(after, before uint64) uint64 {
	if after >= before {
		return after - before
	}
	// The counter reset (adapter re-enabled); treat the current value as the delta.
	return after
}

// counterDelta returns how much the adapter counters moved during the run.
func counterDelta(before adapterCounters, after adapterCounters, ok bool) (adapterCounters, bool) {
	if !ok {
		return adapterCounters{}, false
	}
	return adapterCounters{
		Errors:   subCounter(after.Errors, before.Errors),
		Discards: subCounter(after.Discards, before.Discards),
		Source:   after.Source + " (delta during run)",
	}, true
}

// runStability produces the post-run link stability verdict from the monitor.
func runStability(opts Options, startedAt time.Time, samples []monitorSample, events []LinkEvent, before adapterCounters, emit func(Event)) Result {
	started := time.Now()
	emit(Event{Type: EventProgress, ID: CheckStability, Progress: 0.5, Note: "Summarising link telemetry"})
	after, hasCounters := readAdapterCounters(opts.Interface)
	counters, hasCounters := counterDelta(before, after, hasCounters)
	var wlan map[int]int
	if runtime.GOOS == "windows" && opts.WiFi {
		wlan = wlanEventCounts(startedAt)
	}
	res := buildStabilityResult(stabilityInput{
		Samples:     samples,
		Events:      events,
		Counters:    counters,
		HasCounters: hasCounters,
		WLANEvents:  wlan,
		Wireless:    opts.WiFi,
	})
	res.Duration = time.Since(started)
	return res
}
