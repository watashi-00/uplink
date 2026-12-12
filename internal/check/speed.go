package check

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type downloadMeta struct {
	OK       bool
	TTFB     float64
	Loaded   []float64
	Endpoint string
}

func transferTimeout(size int64) time.Duration {
	switch {
	case size <= 8<<20:
		return 45 * time.Second
	case size <= 30<<20:
		return 75 * time.Second
	default:
		return 120 * time.Second
	}
}

func uploadTimeout(size int64) time.Duration {
	if size <= 10<<20 {
		return 30 * time.Second
	}
	return 60 * time.Second
}

func downloadURL(size int64) string {
	return fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d&r=%d", size, time.Now().UnixNano())
}

// runDownload measures sustained download throughput while sampling latency
// under load (the raw material for the bufferbloat check).
func runDownload(ctx context.Context, opts Options, emit func(Event)) (Result, downloadMeta) {
	started := time.Now()
	res := Result{ID: CheckDownload, Title: "Download", Category: "Speed"}
	meta := downloadMeta{}

	size := opts.DownloadBytes
	if size <= 0 {
		size = 15 << 20
	}
	urls := []string{
		downloadURL(size),
		"https://proof.ovh.net/files/10Mb.dat",
		"https://speedtest.tele2.net/10MB.zip",
	}

	transferCtx, cancel := context.WithTimeout(ctx, transferTimeout(size))
	defer cancel()

	client := newHTTPClient(0, true)
	defer client.CloseIdleConnections()

	var lastErr error
	var bytesRead int64
	var ttfb, elapsed float64
	var loaded []float64
	var endpoint string

	for i, url := range urls {
		emit(Event{Type: EventProgress, ID: CheckDownload, Progress: 0.02, Note: "Connecting"})
		bytesRead, ttfb, elapsed, loaded, lastErr = downloadWithProgress(transferCtx, client, url, size, emit)
		if lastErr == nil && bytesRead > 256<<10 && elapsed > 0 {
			endpoint = hostOf(url)
			break
		}
		if i < len(urls)-1 {
			emit(Event{Type: EventProgress, ID: CheckDownload, Progress: 0.02, Note: "Trying fallback endpoint"})
		}
	}

	if lastErr != nil || bytesRead <= 0 || elapsed <= 0 {
		res.Status = StatusFail
		res.Score = 0
		res.Message = "Download test failed."
		if lastErr != nil {
			res.Error = lastErr.Error()
		}
		res.Issues = append(res.Issues, Issue{
			Check: CheckDownload, Severity: StatusFail,
			Message: "Could not complete a sustained download.",
			Hint:    errorText(lastErr, "The network may block large transfers or be extremely slow."),
		})
		res.Duration = time.Since(started)
		return res, meta
	}

	mbps := float64(bytesRead) * 8 / elapsed / 1e6
	res.Score = scoreThroughput(mbps)
	res.Metrics = append(res.Metrics,
		Metric{Label: "Throughput", Value: FormatMbps(mbps)},
		Metric{Label: "Time to first byte", Value: FormatMS(ttfb)},
		Metric{Label: "Transferred", Value: fmt.Sprintf("%.1f MB in %.1f s", float64(bytesRead)/(1<<20), elapsed)},
		Metric{Label: "Endpoint", Value: endpoint},
	)
	meta = downloadMeta{OK: true, TTFB: ttfb, Loaded: loaded, Endpoint: endpoint}

	switch {
	case res.Score >= 60:
		res.Status = StatusPass
	case res.Score >= 30:
		res.Status = StatusWarn
	default:
		res.Status = StatusFail
	}
	res.Message = fmt.Sprintf("%s down · %s TTFB.", FormatMbps(mbps), FormatMS(ttfb))
	if res.Score < 50 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckDownload, Severity: StatusWarn,
			Message: fmt.Sprintf("Download speed is low (%s).", FormatMbps(mbps)),
			Hint:    "Test on a wired connection and check for background transfers.",
		})
	}

	res.Duration = time.Since(started)
	return res, meta
}

// downloadWithProgress streams a URL and emits periodic progress events.
func downloadWithProgress(ctx context.Context, client *http.Client, url string, size int64, emit func(Event)) (int64, float64, float64, []float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	req.Header.Set("User-Agent", "uplink/"+Version)
	req.Header.Set("Cache-Control", "no-cache")

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return 0, 0, 0, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	total := size
	if resp.ContentLength > 0 {
		total = resp.ContentLength
	}

	var loaded []float64
	var mu sync.Mutex
	loadCtx, stopLoad := context.WithCancel(ctx)
	loadDone := make(chan struct{})
	go func() {
		defer close(loadDone)
		probe := func() {
			rtt, err := tcpRTT(loadCtx, "1.1.1.1:443", 1200*time.Millisecond)
			if err == nil {
				mu.Lock()
				loaded = append(loaded, rtt)
				mu.Unlock()
			}
		}
		probe()
		ticker := time.NewTicker(120 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-loadCtx.Done():
				return
			case <-ticker.C:
				probe()
			}
		}
	}()

	buf := make([]byte, 64<<10)
	var bytesRead int64
	firstByte := time.Duration(0)
	lastEmit := time.Now()
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if bytesRead == 0 {
				firstByte = time.Since(start)
			}
			bytesRead += int64(n)
		}
		if time.Since(lastEmit) > 120*time.Millisecond {
			mbps := 0.0
			if e := time.Since(start).Seconds(); e > 0 {
				mbps = float64(bytesRead) * 8 / e / 1e6
			}
			frac := 0.98
			if total > 0 && size == total {
				frac = Clamp(float64(bytesRead)/float64(total), 0.03, 0.98)
			}
			emit(Event{
				Type:     EventProgress,
				ID:       CheckDownload,
				Progress: frac,
				Note:     fmt.Sprintf("%.1f MB · %s", float64(bytesRead)/(1<<20), FormatMbps(mbps)),
			})
			lastEmit = time.Now()
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			stopLoad()
			<-loadDone
			return bytesRead, 0, 0, nil, readErr
		}
	}

	elapsed := time.Since(start)
	stopLoad()
	<-loadDone
	mu.Lock()
	samples := append([]float64(nil), loaded...)
	mu.Unlock()

	emit(Event{Type: EventProgress, ID: CheckDownload, Progress: 1, Note: "Complete"})
	ttfb := float64(firstByte.Microseconds()) / 1000
	return bytesRead, ttfb, float64(elapsed.Microseconds()) / 1e6, samples, nil
}

func scoreUpload(mbps float64) float64 {
	switch {
	case mbps <= 0:
		return 0
	case mbps >= 50:
		return 100
	case mbps >= 20:
		return 95
	case mbps >= 10:
		return 88
	case mbps >= 5:
		return 78
	case mbps >= 2:
		return 64
	case mbps >= 1:
		return 50
	default:
		return 30
	}
}

type countingReader struct {
	reader io.Reader
	total  int64
	read   int64
	start  time.Time
	emit   func(Event)
	last   time.Time
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.read += int64(n)
	if time.Since(c.last) > 150*time.Millisecond {
		mbps := 0.0
		if e := time.Since(c.start).Seconds(); e > 0 {
			mbps = float64(c.read) * 8 / e / 1e6
		}
		c.emit(Event{
			Type:     EventProgress,
			ID:       CheckUpload,
			Progress: Clamp(float64(c.read)/float64(c.total), 0.02, 0.98),
			Note:     fmt.Sprintf("%.1f MB · %s", float64(c.read)/(1<<20), FormatMbps(mbps)),
		})
		c.last = time.Now()
	}
	return n, err
}

// uploadOnce sends one payload and returns the measured throughput.
func uploadOnce(ctx context.Context, size int64, emit func(Event)) (float64, float64, error) {
	body := bytes.NewReader(make([]byte, size))
	reader := &countingReader{reader: body, total: size, start: time.Now(), emit: emit, last: time.Now()}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://speed.cloudflare.com/__up", reader)
	if err != nil {
		return 0, 0, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("User-Agent", "uplink/"+Version)

	client := newHTTPClient(0, true)
	defer client.CloseIdleConnections()
	emit(Event{Type: EventProgress, ID: CheckUpload, Progress: 0.02, Note: "Sending"})
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	elapsed := time.Since(start).Seconds()
	if elapsed <= 0 {
		elapsed = 0.001
	}
	return float64(size) * 8 / elapsed / 1e6, elapsed, nil
}

// runUpload measures sustained upload throughput.
func runUpload(ctx context.Context, opts Options, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckUpload, Title: "Upload", Category: "Speed"}

	size := opts.UploadBytes
	if size <= 0 {
		size = 5 << 20
	}

	transferCtx, cancel := context.WithTimeout(ctx, uploadTimeout(size))
	defer cancel()

	mbps, elapsed, err := uploadOnce(transferCtx, size, emit)
	if err != nil {
		res.Status = StatusWarn
		res.Score = 40
		res.Message = "Upload test could not complete."
		res.Error = err.Error()
		res.Issues = append(res.Issues, Issue{
			Check: CheckUpload, Severity: StatusWarn,
			Message: "Could not upload a test payload.",
			Hint:    "Some networks block speed-test endpoints. Verify uploads with another service.",
		})
		res.Metrics = append(res.Metrics, Metric{Label: "Endpoint", Value: "speed.cloudflare.com"})
		res.Duration = time.Since(started)
		return res
	}

	res.Score = scoreUpload(mbps)
	res.Metrics = append(res.Metrics,
		Metric{Label: "Throughput", Value: FormatMbps(mbps)},
		Metric{Label: "Transferred", Value: fmt.Sprintf("%.1f MB in %.1f s", float64(size)/(1<<20), elapsed)},
		Metric{Label: "Endpoint", Value: "speed.cloudflare.com"},
	)
	res.Status = StatusPass
	if res.Score < 60 {
		res.Status = StatusWarn
	}
	res.Message = FormatMbps(mbps) + " up."
	if res.Score < 50 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckUpload, Severity: StatusWarn,
			Message: fmt.Sprintf("Upload speed is low (%s).", FormatMbps(mbps)),
			Hint:    "Slow upload hurts video calls and cloud backups.",
		})
	}
	emit(Event{Type: EventProgress, ID: CheckUpload, Progress: 1, Note: "Complete"})

	res.Duration = time.Since(started)
	return res
}

// bufferLoadWindow is how long a dedicated load phase runs when the download
// transfer was too short to collect enough latency samples.
const bufferLoadWindow = 2500 * time.Millisecond

// sampleLoadedLatency streams a payload in the background while probing TCP
// round-trip times, so bufferbloat can be measured even on very fast links.
func sampleLoadedLatency(ctx context.Context, emit func(Event)) []float64 {
	loadCtx, stop := context.WithTimeout(ctx, bufferLoadWindow)
	defer stop()

	client := newHTTPClient(0, false)
	go func() {
		defer client.CloseIdleConnections()
		req, err := http.NewRequestWithContext(loadCtx, http.MethodGet, downloadURL(40<<20), nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", "uplink/"+Version)
		req.Header.Set("Cache-Control", "no-cache")
		resp, err := client.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
	}()

	var samples []float64
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-loadCtx.Done():
			return samples
		case <-ticker.C:
			rtt, err := tcpRTT(loadCtx, "1.1.1.1:443", 900*time.Millisecond)
			if err == nil {
				samples = append(samples, rtt)
				emit(Event{
					Type:     EventProgress,
					ID:       CheckBufferbloat,
					Progress: Clamp(float64(len(samples))/8.0, 0.1, 0.9),
					Note:     fmt.Sprintf("Latency under load · %d samples", len(samples)),
				})
			}
		}
	}
}

// runBufferbloat compares idle latency with latency measured during download.
func runBufferbloat(ctx context.Context, _ Options, idle Stats, dl downloadMeta, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckBufferbloat, Title: "Bufferbloat", Category: "Quality"}
	emit(Event{Type: EventProgress, ID: CheckBufferbloat, Progress: 0.1, Note: "Comparing latency"})

	if !dl.OK {
		res.Status = StatusSkip
		res.Message = "Skipped — the download stage did not complete."
		res.Duration = time.Since(started)
		return res
	}

	samples := append([]float64(nil), dl.Loaded...)
	if len(samples) < 3 && ctx.Err() == nil {
		emit(Event{Type: EventProgress, ID: CheckBufferbloat, Progress: 0.2, Note: "Saturating the link"})
		samples = append(samples, sampleLoadedLatency(ctx, emit)...)
	}
	if len(samples) < 2 || idle.Recv == 0 {
		res.Status = StatusSkip
		res.Message = "Skipped — not enough latency samples were collected under load."
		res.Duration = time.Since(started)
		return res
	}

	dl.Loaded = samples
	loaded := Summarize(dl.Loaded, 0)
	increase := round1(max(0, loaded.Avg-idle.Avg))
	res.Score = scoreBufferbloat(increase)
	res.Samples = dl.Loaded
	res.Metrics = append(res.Metrics,
		Metric{Label: "Idle latency", Value: FormatMS(idle.Avg)},
		Metric{Label: "Loaded latency", Value: FormatMS(loaded.Avg), Hint: fmt.Sprintf("p95 %s", FormatMS(loaded.P95))},
		Metric{Label: "Increase", Value: "+" + FormatMS(increase)},
	)
	res.Message = fmt.Sprintf("%s idle → %s loaded (+%s).", FormatMS(idle.Avg), FormatMS(loaded.Avg), FormatMS(increase))

	switch {
	case increase <= 30:
		res.Status = StatusPass
	case increase <= 100:
		res.Status = StatusWarn
		res.Issues = append(res.Issues, Issue{
			Check: CheckBufferbloat, Severity: StatusWarn,
			Message: fmt.Sprintf("Latency rises by %s under load.", FormatMS(increase)),
			Hint:    "Enable SQM/QoS on the router to keep calls smooth during downloads.",
		})
	default:
		res.Status = StatusFail
		res.Issues = append(res.Issues, Issue{
			Check: CheckBufferbloat, Severity: StatusFail,
			Message: fmt.Sprintf("Bufferbloat is severe (+%s under load).", FormatMS(increase)),
			Hint:    "The router is queuing too much data. Enable SQM/QoS or lower the link rate.",
		})
	}

	res.Duration = time.Since(started)
	return res
}

func hostOf(rawURL string) string {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(rawURL, "https://"), "http://")
	if i := strings.IndexByte(trimmed, '/'); i >= 0 {
		trimmed = trimmed[:i]
	}
	return trimmed
}
