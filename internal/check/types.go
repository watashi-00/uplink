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
	CheckDNS         = "dns"
	CheckLatency     = "latency"
	CheckTCP         = "tcp"
	CheckTLS         = "tls"
	CheckWeb         = "web"
	CheckIPv6        = "ipv6"
	CheckDownload    = "download"
	CheckUpload      = "upload"
	CheckBufferbloat = "bufferbloat"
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
	{CheckDNS, "DNS resolution", "Names", "Resolver speed, reliability and best server", 15},
	{CheckLatency, "Latency & jitter", "Quality", "Round-trip samples, packet loss and stability", 20},
	{CheckTCP, "TCP reachability", "Network", "Handshakes with major providers on port 443", 15},
	{CheckTLS, "TLS handshake", "Transport", "Certificate chain and encrypted handshake", 10},
	{CheckWeb, "HTTP & portal", "Web", "End-to-end request, public IP and captive portal", 10},
	{CheckIPv6, "IPv6", "Network", "Global IPv6 address and end-to-end reachability", 0},
	{CheckDownload, "Download", "Speed", "Sustained download throughput and time to first byte", 15},
	{CheckUpload, "Upload", "Speed", "Sustained upload throughput", 10},
	{CheckBufferbloat, "Bufferbloat", "Quality", "Latency increase while the link is saturated", 5},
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
	Interface string `json:"interface,omitempty"`
	LocalIP   string `json:"local_ip,omitempty"`
	Gateway   string `json:"gateway,omitempty"`
	MTU       int    `json:"mtu,omitempty"`
	PublicIP  string `json:"public_ip,omitempty"`
	Country   string `json:"country,omitempty"`
	Colo      string `json:"colo,omitempty"`
	IPv6      bool   `json:"ipv6"`
}

// Summary is the final verdict.
type Summary struct {
	Score   float64 `json:"score"`
	Grade   string  `json:"grade"`
	Verdict string  `json:"verdict"`
	Pass    int     `json:"pass"`
	Warn    int     `json:"warn"`
	Fail    int     `json:"fail"`
	Skip    int     `json:"skip"`
	Issues  []Issue `json:"issues"`
}

// Report is the complete, serialisable result of a run.
type Report struct {
	Schema      int         `json:"schema"`
	Version     string      `json:"version"`
	StartedAt   time.Time   `json:"started_at"`
	FinishedAt  time.Time   `json:"finished_at"`
	DurationMS  int64       `json:"duration_ms"`
	Host        HostInfo    `json:"host"`
	Network     NetworkInfo `json:"network"`
	Results     []Result    `json:"results"`
	Summary     Summary     `json:"summary"`
	GeneratedBy string      `json:"generated_by"`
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
var DefaultResolvers = []string{"system", "1.1.1.1", "8.8.8.8", "9.9.9.9"}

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
