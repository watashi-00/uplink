// Package check implements end-to-end internet validation.
//
// Every probe is unprivileged and portable: no raw sockets, no packet capture,
// no platform-specific networking APIs. The package measures the path from the
// local interface all the way to a real HTTPS payload.
package check

import (
	"fmt"
	"time"
)

// Status is the outcome of a single check.
type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusPass    Status = "pass"
	StatusWarn    Status = "warn"
	StatusFail    Status = "fail"
	StatusSkip    Status = "skip"
)

// Icon returns a compact glyph for the status.
func (s Status) Icon() string {
	switch s {
	case StatusPass:
		return "✓"
	case StatusWarn:
		return "!"
	case StatusFail:
		return "✗"
	case StatusSkip:
		return "–"
	case StatusRunning:
		return "◐"
	default:
		return "·"
	}
}

// Label returns a human friendly name for the status.
func (s Status) Label() string {
	switch s {
	case StatusPass:
		return "PASS"
	case StatusWarn:
		return "WARN"
	case StatusFail:
		return "FAIL"
	case StatusSkip:
		return "SKIP"
	case StatusRunning:
		return "RUN"
	default:
		return "WAIT"
	}
}

// Check identifiers, in execution order.
const (
	CheckLink        = "link"
	CheckWiFi        = "wifi"
	CheckDNS         = "dns"
	CheckLatency     = "latency"
	CheckTCP         = "tcp"
	CheckTLS         = "tls"
	CheckWeb         = "web"
	CheckIPv6        = "ipv6"
	CheckDownload    = "download"
	CheckUpload      = "upload"
	CheckBufferbloat = "bufferbloat"
	CheckStability   = "stability"
	CheckRoute       = "route"
)

// Def describes a check shown in the UI.
type Def struct {
	ID       string
	Title    string
	Category string
	Detail   string
	Weight   float64
}

// Definitions is the canonical list and order of all checks.
var Definitions = []Def{
	{CheckLink, "Local link", "Link", "Interface, local address and default gateway", 0},
	{CheckWiFi, "Wi-Fi link", "Link", "Band, channel, signal, rate and access point", 0},
	{CheckDNS, "DNS resolution", "Names", "Resolver speed, reliability and best server", 15},
	{CheckLatency, "Latency & jitter", "Quality", "TCP round trips, gateway quality, loss and stability", 20},
	{CheckTCP, "TCP reachability", "Network", "Handshakes with major providers on port 443", 15},
	{CheckTLS, "TLS handshake", "Transport", "Certificate chain and encrypted handshake", 10},
	{CheckWeb, "HTTP & portal", "Web", "End-to-end request, public IP and captive portal", 10},
	{CheckIPv6, "IPv6", "Network", "Global IPv6 address and end-to-end reachability", 0},
	{CheckDownload, "Download", "Speed", "Sustained download throughput and time to first byte", 15},
	{CheckUpload, "Upload", "Speed", "Sustained upload throughput", 10},
	{CheckBufferbloat, "Bufferbloat", "Quality", "Latency increase while the link is saturated", 5},
	{CheckStability, "Link stability", "Stability", "Band switches, roaming, adapter errors and WLAN events", 0},
	{CheckRoute, "Route & path", "Network", "Hop-by-hop trace, loss location and path MTU", 0},
}

// Definition returns the definition for an ID.
func Definition(id string) Def {
	for _, d := range Definitions {
		if d.ID == id {
			return d
		}
	}
	return Def{ID: id, Title: id}
}

// Metric is one labelled value in a check result.
type Metric struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Hint  string `json:"hint,omitempty"`
}

// Issue is an actionable finding produced by a check.
type Issue struct {
	Check    string `json:"check"`
	Severity Status `json:"severity"`
	Message  string `json:"message"`
	Hint     string `json:"hint,omitempty"`
}

// Result is the outcome of one check.
type Result struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Category string        `json:"category"`
	Status   Status        `json:"status"`
	Score    float64       `json:"score"`
	Message  string        `json:"message"`
	Metrics  []Metric      `json:"metrics,omitempty"`
	Issues   []Issue       `json:"issues,omitempty"`
	Samples  []float64     `json:"samples,omitempty"`
	Duration time.Duration `json:"duration_ns"`
	Error    string        `json:"error,omitempty"`
}

// Severity ranks issues for sorting and display.
func (s Status) Severity() int {
	switch s {
	case StatusFail:
		return 0
	case StatusWarn:
		return 1
	default:
		return 2
	}
}

// HostInfo identifies the machine.
type HostInfo struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
}

// NetworkInfo is discovered during the run and can be enriched by checks.
type NetworkInfo struct {
	Interface string    `json:"interface,omitempty"`
	LocalIP   string    `json:"local_ip,omitempty"`
	Gateway   string    `json:"gateway,omitempty"`
	MTU       int       `json:"mtu,omitempty"`
	PublicIP  string    `json:"public_ip,omitempty"`
	Country   string    `json:"country,omitempty"`
	Colo      string    `json:"colo,omitempty"`
	IPv6      bool      `json:"ipv6"`
	WiFi      *WiFiInfo `json:"wifi,omitempty"`
}

// WiFiInfo describes the active wireless link. It is nil on wired links.
type WiFiInfo struct {
	SSID       string  `json:"ssid,omitempty"`
	BSSID      string  `json:"bssid,omitempty"`
	State      string  `json:"state,omitempty"`
	Band       string  `json:"band,omitempty"`
	Channel    int     `json:"channel,omitempty"`
	WidthMHz   int     `json:"channel_width_mhz,omitempty"`
	RSSI       int     `json:"rssi_dbm,omitempty"`
	SignalPct  int     `json:"signal_pct,omitempty"`
	Noise      int     `json:"noise_dbm,omitempty"`
	SNR        int     `json:"snr_db,omitempty"`
	PHYRate    float64 `json:"phy_rate_mbps,omitempty"`
	TxRate     float64 `json:"tx_rate_mbps,omitempty"`
	Security   string  `json:"security,omitempty"`
	Driver     string  `json:"driver,omitempty"`
	Neighbors  int     `json:"neighbors,omitempty"`
	Congestion int     `json:"congested_neighbors,omitempty"`
	Default    bool    `json:"default_route"`
}

// Quality returns a short human label for the RSSI.
func (w *WiFiInfo) Quality() string {
	switch {
	case w == nil:
		return "unknown"
	case w.RSSI >= -50:
		return "excellent"
	case w.RSSI >= -60:
		return "good"
	case w.RSSI >= -67:
		return "fair"
	case w.RSSI >= -75:
		return "weak"
	default:
		return "poor"
	}
}

// GatewayInfo is the measured health of the first hop.
type GatewayInfo struct {
	Address string `json:"address"`
	Source  string `json:"source"`
	Stats   Stats  `json:"stats"`
}

// LinkEvent records a change in the wireless link observed during the run.
type LinkEvent struct {
	AtMS int64  `json:"at_ms"`
	Kind string `json:"kind"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// SoakSample is one light probe taken during a soak run.
type SoakSample struct {
	AtMS    int64   `json:"at_ms"`
	Latency float64 `json:"latency_ms"`
	Loss    float64 `json:"loss_pct"`
	Score   float64 `json:"score"`
}

// SoakInfo summarises a long-running stability watch.
type SoakInfo struct {
	Iterations   int          `json:"iterations"`
	IntervalMS   int64        `json:"interval_ms"`
	DurationMS   int64        `json:"duration_ms"`
	WindowMS     int64        `json:"worst_window_ms"`
	WorstAtMS    int64        `json:"worst_window_at_ms,omitempty"`
	WorstLatency float64      `json:"worst_window_avg_ms,omitempty"`
	WorstLoss    float64      `json:"worst_window_loss_pct,omitempty"`
	TotalLoss    float64      `json:"total_loss_pct"`
	DNSChecks    int          `json:"dns_checks,omitempty"`
	DNSFailures  int          `json:"dns_failures,omitempty"`
	TCPChecks    int          `json:"tcp_checks,omitempty"`
	TCPFailures  int          `json:"tcp_failures,omitempty"`
	Samples      []SoakSample `json:"samples,omitempty"`
}

// Likely causes for an unhealthy connection.
const (
	CauseHealthy  = "healthy"
	CauseWireless = "wireless-link"
	CauseLocal    = "local-network"
	CauseISP      = "isp-path"
	CauseDNS      = "dns"
	CauseUnknown  = "unknown"
)

// Summary is the final verdict.
type Summary struct {
	Score    float64  `json:"score"`
	Grade    string   `json:"grade"`
	Verdict  string   `json:"verdict"`
	Cause    string   `json:"cause"`
	Evidence []string `json:"evidence,omitempty"`
	Pass     int      `json:"pass"`
	Warn     int      `json:"warn"`
	Fail     int      `json:"fail"`
	Skip     int      `json:"skip"`
	Issues   []Issue  `json:"issues"`
}

// Report is the complete, serialisable result of a run.
type Report struct {
	Schema      int          `json:"schema"`
	Version     string       `json:"version"`
	StartedAt   time.Time    `json:"started_at"`
	FinishedAt  time.Time    `json:"finished_at"`
	DurationMS  int64        `json:"duration_ms"`
	Host        HostInfo     `json:"host"`
	Network     NetworkInfo  `json:"network"`
	Gateway     *GatewayInfo `json:"gateway,omitempty"`
	Stability   []LinkEvent  `json:"stability,omitempty"`
	Soak        *SoakInfo    `json:"soak,omitempty"`
	Results     []Result     `json:"results"`
	Summary     Summary      `json:"summary"`
	GeneratedBy string       `json:"generated_by"`
}

// Options controls the depth of a run.
type Options struct {
	// Samples is the number of round-trip probes per latency target.
	Samples int
	// Timeout bounds individual network operations.
	Timeout time.Duration
	// DownloadBytes and UploadBytes bound throughput tests.
	DownloadBytes int64
	UploadBytes   int64
	// Domains are resolved on every benchmarked resolver.
	Domains []string
	// Resolvers are DNS servers to benchmark, "system" means the OS resolver.
	Resolvers []string
	// Full enables the deeper latency-under-load sampling.
	Full bool
	// Gateway is filled in by Run from link discovery.
	Gateway string
	// Interface is the name of the interface carrying the default route.
	Interface string
	// WiFi is true when the active path is wireless.
	WiFi bool
	// MTU is the MTU of the interface carrying the default route.
	MTU int
	// Trace enables the hop-by-hop route trace (disabled in the quick profile
	// because tracert spends about a second per hop).
	Trace bool
	// IPv6Addrs are the global IPv6 addresses on the default-route interface.
	IPv6Addrs []string
}

// DefaultDomains are widely cached, globally distributed names.
var DefaultDomains = []string{
	"google.com",
	"github.com",
	"cloudflare.com",
	"wikipedia.org",
	"amazon.com",
	"microsoft.com",
}

// DefaultResolvers mixes the OS resolver with popular public resolvers.
var DefaultResolvers = []string{"system", "1.1.1.1", "1.0.0.1", "8.8.8.8", "9.9.9.9"}

// EventType distinguishes engine events.
type EventType int

const (
	// EventProgress reports partial progress for a running check.
	EventProgress EventType = iota
	// EventResult is emitted when a check finishes.
	EventResult
	// EventDone is emitted once with the final report.
	EventDone
)

// Event is streamed from the engine to any front-end (TUI or plain).
type Event struct {
	Type     EventType
	ID       string
	Progress float64
	Note     string
	Result   *Result
	Report   *Report
}

// Clamp restricts v to [lo, hi].
func Clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// FormatMbps renders a throughput value.
func FormatMbps(mbps float64) string {
	switch {
	case mbps >= 100:
		return fmt.Sprintf("%.0f Mbps", mbps)
	case mbps >= 10:
		return fmt.Sprintf("%.1f Mbps", mbps)
	default:
		return fmt.Sprintf("%.2f Mbps", mbps)
	}
}

// FormatDurationMS renders a millisecond offset as a compact duration.
func FormatDurationMS(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	case d >= time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return fmt.Sprintf("%dms", ms)
	}
}

// FormatMS renders a latency value.
func FormatMS(ms float64) string {
	switch {
	case ms >= 100:
		return fmt.Sprintf("%.0f ms", ms)
	case ms >= 10:
		return fmt.Sprintf("%.1f ms", ms)
	default:
		return fmt.Sprintf("%.2f ms", ms)
	}
}
