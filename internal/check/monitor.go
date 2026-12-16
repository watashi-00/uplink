package check

import (
	"context"
	"strconv"
	"sync"
	"time"
)

// monitorSample is one point on the continuous link timeline.
type monitorSample struct {
	At      time.Duration
	RTT     float64
	OK      bool
	Band    string
	Channel int
	BSSID   string
	RSSI    int
}

// linkMonitor samples the first hop and the wireless state in the background
// for the whole run. It turns a snapshot into a timeline.
type linkMonitor struct {
	mu       sync.Mutex
	runStart time.Time
	iface    string
	wireless bool
	last     *WiFiInfo
	samples  []monitorSample
	events   []LinkEvent

	stopOnce sync.Once
	stop     chan struct{}
	done     chan struct{}
}

const monitorInterval = time.Second
const monitorMaxSamples = 6000

func startLinkMonitor(ctx context.Context, iface string, wireless bool, runStart time.Time) *linkMonitor {
	m := &linkMonitor{
		runStart: runStart,
		iface:    iface,
		wireless: wireless,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	if wireless {
		m.last = readWiFiState(iface)
	}
	go m.loop(ctx)
	return m
}

func (m *linkMonitor) loop(ctx context.Context) {
	defer close(m.done)
	ticker := time.NewTicker(monitorInterval)
	defer ticker.Stop()

	probe := func() {
		if ctx.Err() != nil {
			return
		}
		at := time.Since(m.runStart)
		sample := monitorSample{At: at}
		if rtt, ok := tcpProbe(ctx, "1.1.1.1:443", 1200*time.Millisecond); ok {
			sample.RTT, sample.OK = rtt, true
		}
		if m.wireless {
			if w := readWiFiState(m.iface); w != nil {
				sample.Band, sample.Channel, sample.BSSID, sample.RSSI = w.Band, w.Channel, w.BSSID, w.RSSI
				m.observe(w)
			}
		}
		m.mu.Lock()
		if len(m.samples) < monitorMaxSamples {
			m.samples = append(m.samples, sample)
		}
		m.mu.Unlock()
	}

	probe()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stop:
			return
		case <-ticker.C:
			probe()
		}
	}
}

func (m *linkMonitor) observe(w *WiFiInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.last
	m.last = w
	if prev == nil {
		return
	}
	at := time.Since(m.runStart).Milliseconds()
	add := func(kind, from, to string) {
		if from == to || to == "" {
			return
		}
		m.events = append(m.events, LinkEvent{AtMS: at, Kind: kind, From: from, To: to})
	}
	if prev.SSID != w.SSID {
		add("ssid", prev.SSID, w.SSID)
	}
	if prev.Band != w.Band {
		add("band", prev.Band, w.Band)
	}
	if prev.Channel != w.Channel {
		add("channel", itoa(prev.Channel), itoa(w.Channel))
	}
	if prev.BSSID != w.BSSID {
		add("bssid", prev.BSSID, w.BSSID)
	}
}

func (m *linkMonitor) Stop() {
	m.stopOnce.Do(func() { close(m.stop) })
	<-m.done
}

// Snapshot returns a copy of the samples and events collected so far.
func (m *linkMonitor) Snapshot() ([]monitorSample, []LinkEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	samples := append([]monitorSample(nil), m.samples...)
	events := append([]LinkEvent(nil), m.events...)
	return samples, events
}

func itoa(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}
