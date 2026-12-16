package check

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"
)

type reachTarget struct {
	Label  string
	Host   string
	OK     bool
	Ms     float64
	ErrMsg string
}

// runTCP verifies real TCP handshakes to independent providers.
func runTCP(ctx context.Context, opts Options, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckTCP, Title: "TCP reachability", Category: "Network"}

	targets := []reachTarget{
		{Label: "Cloudflare", Host: "cloudflare.com:443"},
		{Label: "Google", Host: "google.com:443"},
		{Label: "GitHub", Host: "github.com:443"},
		{Label: "Microsoft", Host: "microsoft.com:443"},
	}

	success := 0
	for i := range targets {
		dialer := net.Dialer{Timeout: opts.Timeout}
		start := time.Now()
		conn, err := dialer.DialContext(ctx, "tcp", targets[i].Host)
		targets[i].Ms = float64(time.Since(start).Microseconds()) / 1000
		if err == nil {
			targets[i].OK = true
			success++
			_ = conn.Close()
		} else {
			targets[i].ErrMsg = err.Error()
		}
		emit(Event{
			Type:     EventProgress,
			ID:       CheckTCP,
			Progress: float64(i+1) / float64(len(targets)),
			Note:     targets[i].Label,
		})
	}

	res.Metrics = append(res.Metrics, Metric{Label: "Port", Value: "443 / TCP"})
	for _, t := range targets {
		state := "reachable"
		hint := ""
		if !t.OK {
			state = "unreachable"
			hint = t.ErrMsg
		}
		res.Metrics = append(res.Metrics, Metric{
			Label: t.Label,
			Value: fmt.Sprintf("%s · %s", state, FormatMS(t.Ms)),
			Hint:  hint,
		})
	}

	ratio := float64(success) / float64(len(targets))
	res.Score = round1(ratio * 100)
	switch {
	case success == len(targets):
		res.Status = StatusPass
		res.Message = fmt.Sprintf("All %d providers reachable.", success)
	case success == 0:
		res.Status = StatusFail
		res.Message = "No provider accepted a TCP connection on port 443."
		res.Issues = append(res.Issues, Issue{
			Check: CheckTCP, Severity: StatusFail,
			Message: "Outbound TCP/443 is not working.",
			Hint:    "A firewall, VPN or ISP block may be interfering. Try another network.",
		})
	default:
		res.Status = StatusWarn
		res.Message = fmt.Sprintf("%d of %d providers reachable.", success, len(targets))
		for _, t := range targets {
			if !t.OK {
				res.Issues = append(res.Issues, Issue{
					Check: CheckTCP, Severity: StatusWarn,
					Message: fmt.Sprintf("%s could not be reached on port 443.", t.Label),
					Hint:    t.ErrMsg,
				})
			}
		}
	}

	res.Duration = time.Since(started)
	return res
}

func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLS 1.3"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS10:
		return "TLS 1.0"
	default:
		return fmt.Sprintf("0x%04x", v)
	}
}

// runTLS performs a verified TLS handshake, covering certificate validation.
// TCP connect and TLS handshake are timed separately so a PMTU blackhole or a
// middlebox that lets SYN/ACK through but stalls the handshake is visible.
func runTLS(ctx context.Context, opts Options, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckTLS, Title: "TLS handshake", Category: "Transport"}
	host := "cloudflare.com"

	emit(Event{Type: EventProgress, ID: CheckTLS, Progress: 0.2, Note: "Connecting to " + host})
	dialer := &net.Dialer{Timeout: opts.Timeout}
	connectStart := time.Now()
	raw, err := dialer.DialContext(ctx, "tcp", host+":443")
	connectMS := float64(time.Since(connectStart).Microseconds()) / 1000
	if err != nil {
		res.Status = StatusFail
		res.Score = 0
		res.Error = err.Error()
		res.Message = "TCP connection to the TLS endpoint failed."
		res.Metrics = append(res.Metrics, Metric{Label: "TCP connect", Value: FormatMS(connectMS)})
		res.Issues = append(res.Issues, Issue{
			Check: CheckTLS, Severity: StatusFail,
			Message: "Could not open TCP port 443 to " + host + ".",
			Hint:    err.Error(),
		})
		res.Duration = time.Since(started)
		return res
	}
	defer raw.Close()

	emit(Event{Type: EventProgress, ID: CheckTLS, Progress: 0.6, Note: "Negotiating TLS"})
	conn := tls.Client(raw, &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	})
	handshakeStart := time.Now()
	handshakeErr := conn.HandshakeContext(ctx)
	handshakeMS := float64(time.Since(handshakeStart).Microseconds()) / 1000
	totalMS := connectMS + handshakeMS

	if handshakeErr != nil {
		res.Status = StatusFail
		res.Score = 0
		res.Error = handshakeErr.Error()
		res.Message = "TLS handshake failed after TCP connected."
		res.Metrics = append(res.Metrics,
			Metric{Label: "TCP connect", Value: FormatMS(connectMS)},
			Metric{Label: "TLS handshake", Value: FormatMS(handshakeMS)},
		)
		issue := Issue{
			Check: CheckTLS, Severity: StatusFail,
			Message: "Could not establish a trusted TLS connection to " + host + ".",
			Hint:    handshakeErr.Error(),
		}
		if handshakeMS > connectMS*2+300 {
			issue.Hint = "TCP connected quickly but the TLS handshake stalled. This pattern often means a PMTU blackhole or a filtering middlebox. " + handshakeErr.Error()
		}
		res.Issues = append(res.Issues, issue)
		res.Duration = time.Since(started)
		return res
	}

	state := conn.ConnectionState()
	emit(Event{Type: EventProgress, ID: CheckTLS, Progress: 0.9, Note: "Validating certificate"})

	issuer := "unknown"
	daysLeft := 0
	if len(state.PeerCertificates) > 0 {
		leaf := state.PeerCertificates[0]
		issuer = leaf.Issuer.CommonName
		if issuer == "" && len(leaf.Issuer.Organization) > 0 {
			issuer = leaf.Issuer.Organization[0]
		}
		daysLeft = int(time.Until(leaf.NotAfter).Hours() / 24)
	}

	cipher := tls.CipherSuiteName(state.CipherSuite)
	version := tlsVersionName(state.Version)
	res.Metrics = append(res.Metrics,
		Metric{Label: "Protocol", Value: version},
		Metric{Label: "Cipher", Value: cipher},
		Metric{Label: "Certificate", Value: fmt.Sprintf("valid for %d days", daysLeft), Hint: issuer},
		Metric{Label: "TCP connect", Value: FormatMS(connectMS)},
		Metric{Label: "TLS handshake", Value: FormatMS(handshakeMS)},
		Metric{Label: "Total", Value: FormatMS(totalMS)},
	)
	res.Score = 100
	res.Status = StatusPass
	res.Message = fmt.Sprintf("%s · %s · certificate valid for %d days.", version, cipher, daysLeft)

	if daysLeft < 14 {
		res.Status = StatusWarn
		res.Score = 70
		res.Issues = append(res.Issues, Issue{
			Check: CheckTLS, Severity: StatusWarn,
			Message: fmt.Sprintf("The certificate expires in %d days.", daysLeft),
			Hint:    "The remote server should renew it automatically.",
		})
	}
	if state.Version < tls.VersionTLS12 {
		res.Status = StatusWarn
		res.Score = 50
		res.Issues = append(res.Issues, Issue{
			Check: CheckTLS, Severity: StatusWarn,
			Message: "The connection negotiated an outdated TLS version.",
			Hint:    "Check for a TLS-intercepting proxy or outdated middlebox.",
		})
	}

	res.Duration = time.Since(started)
	return res
}
