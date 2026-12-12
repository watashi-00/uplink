package check

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// webMeta is learned during the HTTP check and merged into the report.
type webMeta struct {
	PublicIP string
	Country  string
	Colo     string
	Portal   bool
}

type portalProbe struct {
	URL         string
	Code        int
	Location    string
	ContentType string
	BodyLen     int
	Ms          float64
	Err         error
}

var portalURLs = []string{
	"https://connectivitycheck.gstatic.com/generate_204",
	"https://cp.cloudflare.com/generate_204",
}

var traceURLs = []string{
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://1.1.1.1/cdn-cgi/trace",
}

func newHTTPClient(timeout time.Duration, followRedirects bool) *http.Client {
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			DisableCompression:    true,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
		},
	}
	if !followRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

func probePortal(ctx context.Context, opts Options) portalProbe {
	var last portalProbe
	for _, url := range portalURLs {
		reqCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "uplink/"+Version)
		req.Header.Set("Cache-Control", "no-cache")

		client := newHTTPClient(opts.Timeout, false)
		start := time.Now()
		resp, err := client.Do(req)
		p := portalProbe{URL: url, Ms: float64(time.Since(start).Microseconds()) / 1000}
		if err != nil {
			p.Err = err
			cancel()
			last = p
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		cancel()

		p.Code = resp.StatusCode
		p.Location = resp.Header.Get("Location")
		p.ContentType = resp.Header.Get("Content-Type")
		p.BodyLen = len(body)
		last = p
		if p.Code == http.StatusNoContent {
			return p
		}
	}
	return last
}

// classifyPortal interprets a connectivity-check response.
func classifyPortal(code int, contentType string, bodyLen int) (portal bool, ok bool) {
	switch {
	case code == http.StatusNoContent:
		return false, true
	case code >= 300 && code < 400:
		return true, false
	case code == http.StatusOK && (strings.Contains(strings.ToLower(contentType), "html") || bodyLen > 32):
		return true, false
	case code >= 200 && code < 300:
		return false, true
	default:
		return false, false
	}
}

// parseTrace turns the Cloudflare trace text into a map.
func parseTrace(body string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(body, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found || key == "" {
			continue
		}
		out[key] = value
	}
	return out
}

func fetchTrace(ctx context.Context, opts Options) map[string]string {
	for _, url := range traceURLs {
		reqCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "uplink/"+Version)
		resp, err := newHTTPClient(opts.Timeout, true).Do(req)
		if err != nil {
			cancel()
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		trace := parseTrace(string(body))
		if trace["ip"] != "" {
			return trace
		}
	}
	return nil
}

// runWeb performs a real end-to-end HTTP request, detects captive portals and
// reads the network's public egress metadata.
func runWeb(ctx context.Context, opts Options, emit func(Event)) (Result, webMeta) {
	started := time.Now()
	res := Result{ID: CheckWeb, Title: "HTTP & portal", Category: "Web"}
	var meta webMeta

	emit(Event{Type: EventProgress, ID: CheckWeb, Progress: 0.2, Note: "Connectivity check"})
	probe := probePortal(ctx, opts)
	portal, ok := classifyPortal(probe.Code, probe.ContentType, probe.BodyLen)
	meta.Portal = portal

	emit(Event{Type: EventProgress, ID: CheckWeb, Progress: 0.6, Note: "Reading egress metadata"})
	trace := fetchTrace(ctx, opts)
	if trace != nil {
		meta.PublicIP = trace["ip"]
		meta.Country = trace["loc"]
		meta.Colo = trace["colo"]
	}

	checkName := "Google"
	switch {
	case strings.Contains(probe.URL, "cloudflare"):
		checkName = "Cloudflare"
	case strings.Contains(probe.URL, "gstatic"):
		checkName = "Google"
	}
	if probe.Err == nil && probe.Code != 0 {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Connectivity check",
			Value: fmt.Sprintf("%d · %s · %s", probe.Code, FormatMS(probe.Ms), checkName),
			Hint:  probe.URL,
		})
	}

	if portal {
		res.Metrics = append(res.Metrics,
			Metric{Label: "Captive portal", Value: "detected"},
			Metric{Label: "Redirect", Value: fallback(probe.Location, "intercepted")},
		)
		if meta.PublicIP != "" {
			res.Metrics = append(res.Metrics, Metric{Label: "Public egress", Value: meta.PublicIP,
				Hint: strings.TrimSpace(meta.Country + " " + meta.Colo)})
		}
		res.Status = StatusFail
		res.Score = 10
		res.Error = "captive portal"
		res.Message = "A captive portal is intercepting HTTP traffic."
		res.Issues = append(res.Issues, Issue{
			Check: CheckWeb, Severity: StatusFail,
			Message: "The network requires sign-in through a captive portal.",
			Hint:    "Open any browser page, complete the sign-in, then run the check again.",
		})
		res.Duration = time.Since(started)
		return res, meta
	}

	if !ok {
		res.Status = StatusFail
		res.Score = 0
		if probe.Err != nil {
			res.Error = probe.Err.Error()
		}
		res.Message = "End-to-end HTTP request failed."
		res.Metrics = append(res.Metrics, Metric{Label: "Connectivity check", Value: "failed"})
		res.Issues = append(res.Issues, Issue{
			Check: CheckWeb, Severity: StatusFail,
			Message: "Could not complete an HTTP request to a connectivity endpoint.",
			Hint:    errorText(probe.Err, "The network may block these endpoints or HTTPS may be intercepted."),
		})
		res.Duration = time.Since(started)
		return res, meta
	}

	res.Metrics = append(res.Metrics,
		Metric{Label: "Captive portal", Value: "none detected"},
	)
	if meta.PublicIP != "" {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Public egress",
			Value: meta.PublicIP,
			Hint:  strings.TrimSpace(meta.Country + " " + meta.Colo),
		})
	}
	res.Score = 100
	res.Status = StatusPass
	if meta.PublicIP != "" {
		res.Message = fmt.Sprintf("HTTP 204 · egress %s (%s).", meta.PublicIP, strings.TrimSpace(meta.Country+" "+meta.Colo))
	} else {
		res.Score = 95
		res.Message = "End-to-end HTTP works; egress metadata unavailable."
	}

	res.Duration = time.Since(started)
	return res, meta
}

func errorText(err error, fallbackText string) string {
	if err != nil {
		return err.Error()
	}
	return fallbackText
}
