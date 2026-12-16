package check

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var ipv4Pattern = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

func commandOutput(timeout time.Duration, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// powershellOutput runs an inline PowerShell script, trying Windows PowerShell
// and PowerShell Core. It returns empty output when neither is available.
func powershellOutput(timeout time.Duration, script string) string {
	for _, name := range []string{"powershell.exe", "pwsh.exe", "powershell", "pwsh"} {
		out := commandOutput(timeout, name, "-NoProfile", "-NonInteractive", "-Command", script)
		if strings.TrimSpace(out) != "" {
			return out
		}
	}
	return ""
}

type defaultRoute struct {
	Gateway   string
	Interface string
	Metric    int
}

func parseRoutePrint(text string) []defaultRoute {
	var routes []defaultRoute
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if fields[0] != "0.0.0.0" || fields[1] != "0.0.0.0" || !isIPv4(fields[2]) {
			continue
		}
		metric := 0
		if n, err := strconv.Atoi(fields[len(fields)-1]); err == nil {
			metric = n
		}
		routes = append(routes, defaultRoute{Gateway: fields[2], Interface: fields[3], Metric: metric})
	}
	sort.SliceStable(routes, func(i, j int) bool { return routes[i].Metric < routes[j].Metric })
	return routes
}

func parseIPRoute(text string) []defaultRoute {
	var routes []defaultRoute
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "default" {
			continue
		}
		r := defaultRoute{}
		for i := 0; i < len(fields); i++ {
			switch fields[i] {
			case "via":
				if i+1 < len(fields) && isIPv4(fields[i+1]) {
					r.Gateway = fields[i+1]
				}
			case "dev":
				if i+1 < len(fields) {
					r.Interface = fields[i+1]
				}
			case "metric":
				if i+1 < len(fields) {
					if n, err := strconv.Atoi(fields[i+1]); err == nil {
						r.Metric = n
					}
				}
			}
		}
		if r.Gateway != "" {
			routes = append(routes, r)
		}
	}
	sort.SliceStable(routes, func(i, j int) bool { return routes[i].Metric < routes[j].Metric })
	return routes
}

func parseNetstatRoutes(text string) []defaultRoute {
	var routes []defaultRoute
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "default" || !isIPv4(fields[1]) {
			continue
		}
		r := defaultRoute{Gateway: fields[1]}
		if len(fields) > 2 {
			r.Interface = fields[len(fields)-1]
		}
		routes = append(routes, r)
	}
	return routes
}

// defaultRoutes returns every IPv4 default route, best metric first.
func defaultRoutes() []defaultRoute {
	switch runtime.GOOS {
	case "windows":
		return parseRoutePrint(commandOutput(2*time.Second, "route", "print", "-4", "0.0.0.0"))
	case "darwin":
		return parseNetstatRoutes(commandOutput(2*time.Second, "netstat", "-rn", "-f", "inet"))
	default:
		return parseIPRoute(commandOutput(2*time.Second, "ip", "route", "show", "default"))
	}
}

// gateway returns the preferred IPv4 default gateway.
func gateway() string {
	if routes := defaultRoutes(); len(routes) > 0 {
		return routes[0].Gateway
	}
	return ""
}

// systemResolvers lists the DNS servers currently configured, best effort.
func systemResolvers() []string {
	var found []string
	add := func(s string) {
		if !isIPv4(s) {
			return
		}
		for _, existing := range found {
			if existing == s {
				return
			}
		}
		found = append(found, s)
	}

	switch runtime.GOOS {
	case "windows":
		out := commandOutput(2*time.Second, "netsh", "interface", "ip", "show", "dns")
		for _, m := range ipv4Pattern.FindAllString(out, -1) {
			add(m)
		}
	case "darwin":
		out := commandOutput(2*time.Second, "scutil", "--dns")
		for _, line := range strings.Split(out, "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "nameserver[0]" {
				add(strings.TrimSpace(v))
			}
		}
	default:
		data, err := os.ReadFile("/etc/resolv.conf")
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && fields[0] == "nameserver" {
					add(fields[1])
				}
			}
		}
	}
	return found
}

type adapterCounters struct {
	Errors   uint64
	Discards uint64
	Source   string
}

func (a adapterCounters) Dirty() bool { return a.Errors > 0 || a.Discards > 0 }

// readAdapterCounters reads interface error and discard counters.
func readAdapterCounters(iface string) (adapterCounters, bool) {
	switch runtime.GOOS {
	case "windows":
		if iface == "" {
			return adapterCounters{}, false
		}
		script := `$s = Get-NetAdapterStatistics -Name '` + strings.ReplaceAll(iface, "'", "''") +
			`' -ErrorAction SilentlyContinue; if ($s) { $s | Select-Object ReceivedPacketErrors,OutboundPacketErrors,ReceivedDiscardedPackets,OutboundDiscardedPackets | ConvertTo-Json -Compress }`
		out := powershellOutput(4*time.Second, script)
		var raw struct {
			ReceivedPacketErrors     uint64
			OutboundPacketErrors     uint64
			ReceivedDiscardedPackets uint64
			OutboundDiscardedPackets uint64
		}
		if out != "" && json.Unmarshal([]byte(out), &raw) == nil {
			return adapterCounters{
				Errors:   raw.ReceivedPacketErrors + raw.OutboundPacketErrors,
				Discards: raw.ReceivedDiscardedPackets + raw.OutboundDiscardedPackets,
				Source:   "Get-NetAdapterStatistics",
			}, true
		}
	case "darwin":
		out := commandOutput(3*time.Second, "netstat", "-I", iface)
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 9 && fields[0] == iface {
				in, _ := strconv.ParseUint(fields[5], 10, 64)
				on, _ := strconv.ParseUint(fields[8], 10, 64)
				return adapterCounters{Errors: in + on, Source: "netstat -I"}, true
			}
		}
	default:
		if iface == "" {
			return adapterCounters{}, false
		}
		sum := func(name string) uint64 {
			data, err := os.ReadFile("/sys/class/net/" + iface + "/statistics/" + name)
			if err != nil {
				return 0
			}
			n, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
			return n
		}
		return adapterCounters{
			Errors:   sum("rx_errors") + sum("tx_errors"),
			Discards: sum("rx_dropped") + sum("tx_dropped"),
			Source:   "/sys/class/net",
		}, true
	}
	return adapterCounters{}, false
}

var pingTimePattern = regexp.MustCompile(`(?i)(?:time|tempo|tiempo|temps|zeit|tijd|hora)([=<])\s*([0-9]+(?:[.,][0-9]+)?)\s*ms`)

func parsePingTimes(out string) []float64 {
	var samples []float64
	for _, m := range pingTimePattern.FindAllStringSubmatch(out, -1) {
		if len(m) < 3 {
			continue
		}
		value, err := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", "."), 64)
		if err != nil {
			continue
		}
		if m[1] == "<" && value > 0 {
			value /= 2
		}
		samples = append(samples, round1(value))
	}
	return samples
}

// pingHost shells out to the platform ping. It is used only for the first hop,
// where ICMP is the most direct signal and routers usually answer it.
func pingHost(ctx context.Context, host string, count int, timeout time.Duration) []float64 {
	if !isIPv4(host) {
		return nil
	}
	args := []string{"-c", strconv.Itoa(count), host}
	if runtime.GOOS == "windows" {
		args = []string{"-n", strconv.Itoa(count), "-w", strconv.Itoa(int(timeout.Milliseconds())), host}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout*time.Duration(count)+2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ping", args...).Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	return parsePingTimes(string(out))
}

// tcpProbe measures how long the peer takes to answer, accepting a refusal as
// a valid answer (the host replied, it just closed the port).
func tcpProbe(ctx context.Context, addr string, timeout time.Duration) (float64, bool) {
	dialer := net.Dialer{Timeout: timeout}
	start := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	elapsed := float64(time.Since(start).Microseconds()) / 1000
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil {
		return round1(elapsed), true
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return round1(elapsed), true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return round1(elapsed), false
	}
	// Any other fast error still means something answered on the path.
	return round1(elapsed), elapsed < float64(timeout.Milliseconds())*0.9
}

func isIPv4(s string) bool {
	if s == "" || strings.Contains(s, ":") {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 {
			return false
		}
		n := 0
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
			n = n*10 + int(r-'0')
		}
		if n > 255 {
			return false
		}
	}
	return true
}

// isGlobalIPv6 reports whether addr is a routable, non-link-local IPv6 address.
func isGlobalIPv6(addr string) bool {
	addr = strings.Split(addr, "%")[0]
	if strings.Contains(addr, ".") || !strings.Contains(addr, ":") {
		return false
	}
	lower := strings.ToLower(addr)
	if strings.HasPrefix(lower, "fe80") || strings.HasPrefix(lower, "fc") || strings.HasPrefix(lower, "fd") {
		return false
	}
	return lower != "::1" && lower != "::"
}
