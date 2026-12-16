package check

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	routeTarget  = "1.1.1.1"
	routeMaxHops = 14
	pmtuTimeout  = 5 * time.Second
	traceTimeout = 12 * time.Second
)

// routeHop is one TTL step observed by the system traceroute tool.
type routeHop struct {
	TTL  int
	Host string
	RTTs []float64
	Lost int
}

func (h routeHop) probes() int { return len(h.RTTs) + h.Lost }

func (h routeHop) lossPct() float64 {
	if n := h.probes(); n > 0 {
		return float64(h.Lost) / float64(n) * 100
	}
	return 0
}

// traceAnalysis is the interpretation of a parsed trace.
type traceAnalysis struct {
	reached    bool
	destIndex  int
	destLoss   float64
	lossStart  int // -1 when no loss was seen at the destination
	silentHops int
	lastReply  int
}

func analyzeTrace(hops []routeHop, target string) traceAnalysis {
	a := traceAnalysis{destIndex: -1, lossStart: -1, lastReply: -1}
	for i, h := range hops {
		if len(h.RTTs) == 0 {
			a.silentHops++
		} else {
			a.lastReply = i
		}
		if h.Host == target {
			a.reached = true
			a.destIndex = i
		}
	}
	if !a.reached || a.destIndex < 0 {
		return a
	}
	dest := hops[a.destIndex]
	a.destLoss = dest.lossPct()
	if a.destLoss <= 0 {
		return a
	}
	// Walk back from the destination through a contiguous run of lossy hops.
	// Isolated timeouts earlier in the trace are usually routers that rate-limit
	// probes; loss that continues to the target is what actually matters.
	start := a.destIndex
	for start > 0 && hops[start-1].lossPct() > 0 {
		start--
	}
	a.lossStart = start
	return a
}

var (
	hopLineRe  = regexp.MustCompile(`^\s*(\d+)\s+(.*)$`)
	traceNumRe = regexp.MustCompile(`^(<)?(\d+(?:[.,]\d+)?)$`)
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$`)
	ttlReplyRe = regexp.MustCompile(`(?i)\b(?:ttl|hlim)[=:]\s*\d+`)
)

// parseTraceOutput parses Windows `tracert` and Unix `traceroute` output into
// hops. Header lines, localized timeout text and MPLS annotations are ignored.
func parseTraceOutput(text string) []routeHop {
	var hops []routeHop
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		m := hopLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ttl, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		h := routeHop{TTL: ttl}
		probes := 0
		toks := strings.Fields(m[2])
		for i := 0; i < len(toks); i++ {
			tok := toks[i]
			if tok == "*" {
				h.Lost++
				probes++
				continue
			}
			if nm := traceNumRe.FindStringSubmatch(tok); nm != nil && i+1 < len(toks) && strings.EqualFold(toks[i+1], "ms") {
				v, _ := strconv.ParseFloat(strings.ReplaceAll(nm[2], ",", "."), 64)
				if nm[1] == "<" {
					v = math.Max(v/2, 0.5)
				}
				h.RTTs = append(h.RTTs, v)
				probes++
				i++
				continue
			}
			if h.Host == "" {
				cand := strings.Trim(tok, "()[]")
				if net.ParseIP(cand) != nil || hostnameRe.MatchString(cand) {
					h.Host = cand
				}
			}
		}
		if probes == 0 {
			continue
		}
		hops = append(hops, h)
	}
	return hops
}

func traceCommand(target string) (string, []string, bool) {
	if runtime.GOOS == "windows" {
		if _, err := exec.LookPath("tracert"); err != nil {
			return "", nil, false
		}
		return "tracert", []string{"-d", "-w", "350", "-h", strconv.Itoa(routeMaxHops), target}, true
	}
	if _, err := exec.LookPath("traceroute"); err != nil {
		return "", nil, false
	}
	args := []string{"-n", "-q", "2", "-m", strconv.Itoa(routeMaxHops)}
	if runtime.GOOS == "darwin" {
		args = append(args, "-w", "800") // milliseconds on macOS
	} else {
		args = append(args, "-w", "1") // seconds on Linux
	}
	return "traceroute", append(args, target), true
}

// traceRoute runs the system traceroute tool and parses whatever it managed to
// print. It never uses raw sockets and returns nil when no tool is installed.
func traceRoute(ctx context.Context, target string) []routeHop {
	name, args, ok := traceCommand(target)
	if !ok {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, traceTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = io.Discard
	_ = cmd.Run()
	return parseTraceOutput(buf.String())
}

// pingDF sends a single don't-fragment ping with the given payload size using
// the system ping utility. It returns true only when a reply with a TTL came
// back.
func pingDF(ctx context.Context, host string, payload int) bool {
	var name string
	var args []string
	timeout := 600
	switch runtime.GOOS {
	case "windows":
		name = "ping"
		args = []string{"-n", "1", "-f", "-l", strconv.Itoa(payload), "-w", strconv.Itoa(timeout), host}
	case "darwin":
		name = "ping"
		args = []string{"-n", "-c", "1", "-D", "-s", strconv.Itoa(payload), "-W", strconv.Itoa(timeout), host}
	default:
		name = "ping"
		args = []string{"-n", "-c", "1", "-M", "do", "-s", strconv.Itoa(payload), "-W", "1", host}
	}
	if _, err := exec.LookPath(name); err != nil {
		return false
	}
	out, _ := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return ttlReplyRe.Match(out)
}

// discoverPMTU binary-searches the largest IPv4 packet that crosses the path
// without fragmentation, using DF pings and no raw sockets.
func discoverPMTU(ctx context.Context, mtu int) (pmtu int, ok bool, target string) {
	if mtu < 576 {
		mtu = 1500
	}
	ctx, cancel := context.WithTimeout(ctx, pmtuTimeout)
	defer cancel()

	probe := func(host string, payload int, attempts int) bool {
		for i := 0; i < attempts; i++ {
			if ctx.Err() != nil {
				return false
			}
			if pingDF(ctx, host, payload) {
				return true
			}
		}
		return false
	}

	const headerOverhead = 28
	capPayload := mtu - headerOverhead
	var host string
	for _, candidate := range []string{"8.8.8.8", routeTarget} {
		if probe(candidate, 32, 2) {
			host = candidate
			break
		}
	}
	if host == "" {
		return 0, false, ""
	}
	if probe(host, capPayload, 2) {
		return mtu, true, host
	}
	low, high := 32, capPayload // low works, high does not
	for high-low > 1 {
		if ctx.Err() != nil {
			return 0, false, host
		}
		mid := (low + high) / 2
		if probe(host, mid, 2) {
			low = mid
		} else {
			high = mid
		}
	}
	return low + headerOverhead, true, host
}

func hopLabel(h routeHop) string {
	if h.Host != "" {
		return fmt.Sprintf("hop %d (%s)", h.TTL, h.Host)
	}
	return fmt.Sprintf("hop %d (no reply)", h.TTL)
}

// runRoute reports hop-by-hop reachability and the path MTU. It is
// informational and has no weight. traceCh delivers the background trace
// result; it may be nil or deliver nil when no traceroute tool is available.
func runRoute(ctx context.Context, opts Options, traceCh <-chan []routeHop, emit func(Event)) Result {
	started := time.Now()
	emit(Event{Type: EventProgress, ID: CheckRoute, Progress: 0.15, Note: "Measuring path MTU with DF pings"})

	mtu := opts.MTU
	if mtu < 576 {
		mtu = 1500
	}
	pmtu, pmtuOK, pmtuHost := discoverPMTU(ctx, mtu)

	var hops []routeHop
	if traceCh != nil {
		emit(Event{Type: EventProgress, ID: CheckRoute, Progress: 0.55, Note: "Collecting route trace"})
		select {
		case hops = <-traceCh:
		case <-ctx.Done():
		}
	} else if opts.Trace && ctx.Err() == nil {
		// Run the hop trace after every measurement check, never concurrently:
		// TTL probes and ICMP replies can disturb DNS and latency samples.
		emit(Event{Type: EventProgress, ID: CheckRoute, Progress: 0.55, Note: "Tracing route to " + routeTarget})
		hops = traceRoute(ctx, routeTarget)
	}

	res := buildRouteResult(hops, pmtu, pmtuOK, pmtuHost, mtu)
	res.Duration = time.Since(started)
	return res
}

func buildRouteResult(hops []routeHop, pmtu int, pmtuOK bool, pmtuHost string, mtu int) Result {
	res := Result{ID: CheckRoute, Title: "Route & path", Category: "Network", Score: 100}
	traced := len(hops) > 0
	var parts []string

	if traced {
		a := analyzeTrace(hops, routeTarget)
		silentNote := "3 probes per hop"
		silent := 0
		for _, h := range hops {
			if len(h.RTTs) == 0 {
				silent++
			}
		}
		if silent > 0 {
			silentNote = fmt.Sprintf("%d hop(s) did not answer probes; routers often rate-limit them", silent)
		}
		res.Metrics = append(res.Metrics,
			Metric{Label: "Target", Value: routeTarget},
			Metric{Label: "Hops", Value: fmt.Sprintf("%d hops", len(hops)), Hint: silentNote},
		)
		if a.reached {
			dest := hops[a.destIndex]
			res.Metrics = append(res.Metrics, Metric{
				Label: "Destination",
				Value: fmt.Sprintf("%s · %.0f%% probe loss", dest.Host, a.destLoss),
			})
			if a.destLoss > 0 {
				start := hops[a.lossStart]
				res.Metrics = append(res.Metrics, Metric{
					Label: "Loss starts",
					Value: hopLabel(start),
					Hint:  fmt.Sprintf("%.0f%% of probes to %s were lost; the loss continues to the destination", start.lossPct(), start.Host),
				})
				res.Issues = append(res.Issues, Issue{
					Check: CheckRoute, Severity: StatusWarn,
					Message: fmt.Sprintf("Probe loss starts at %s and continues to %s (%.0f%% lost at the destination).", hopLabel(start), routeTarget, a.destLoss),
					Hint:    "Isolated timeouts at intermediate routers are usually rate limiting, but loss that reaches the destination points at congestion or filtering from that hop onward.",
				})
				parts = append(parts, fmt.Sprintf("probe loss starts at %s and reaches %s", hopLabel(start), routeTarget))
			} else {
				extra := ""
				if a.silentHops > 0 {
					extra = fmt.Sprintf(" (%d silent intermediate hop(s), normal for ICMP rate limiting)", a.silentHops)
				}
				parts = append(parts, fmt.Sprintf("%d hops to %s with no destination loss%s", len(hops), routeTarget, extra))
			}
		} else {
			last := "none"
			if a.lastReply >= 0 {
				last = hopLabel(hops[a.lastReply])
			}
			res.Metrics = append(res.Metrics, Metric{
				Label: "Destination",
				Value: fmt.Sprintf("%s not reached", routeTarget),
				Hint:  "last responding " + last,
			})
			parts = append(parts, fmt.Sprintf("trace did not reach %s within %d hops (last responding %s)", routeTarget, routeMaxHops, last))
		}
	}

	if !traced {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Trace",
			Value: "not run",
			Hint:  "no traceroute/tracert tool available, or disabled in the quick profile",
		})
	}

	if pmtuOK {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Path MTU",
			Value: fmt.Sprintf("%d bytes", pmtu),
			Hint:  fmt.Sprintf("binary search with DF pings to %s; interface MTU %d", pmtuHost, mtu),
		})
		if pmtu < mtu {
			res.Issues = append(res.Issues, Issue{
				Check: CheckRoute, Severity: StatusWarn,
				Message: fmt.Sprintf("Path MTU is %d bytes, below the %d-byte interface MTU.", pmtu, mtu),
				Hint:    "Encapsulation such as PPPoE, VPNs or tunnels lowers the MTU; large packets can stall when ICMP is filtered and MSS clamping is missing.",
			})
			parts = append(parts, fmt.Sprintf("path MTU %d bytes (interface MTU %d)", pmtu, mtu))
		} else {
			parts = append(parts, fmt.Sprintf("path MTU %d bytes matches the interface MTU", pmtu))
		}
	} else {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Path MTU",
			Value: "not measured",
			Hint:  "ICMP is filtered, the ping tool is missing or probes were inconclusive",
		})
	}

	switch {
	case len(res.Issues) > 0:
		res.Status = StatusWarn
		res.Score = 60
		res.Message = capitalizeFirst(strings.Join(parts, "; ")) + "."
	case traced || pmtuOK:
		res.Status = StatusPass
		res.Message = capitalizeFirst(strings.Join(parts, "; ")) + "."
	default:
		res.Status = StatusSkip
		res.Score = 0
		res.Message = "Route trace unavailable: no traceroute/tracert or ICMP probe tool was found."
	}
	return res
}

func capitalizeFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
