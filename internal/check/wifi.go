package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// wifiIface is a parsed wireless interface record.
type wifiIface struct {
	Name        string
	Description string
	State       string
	SSID        string
	BSSID       string
	Band        string
	Channel     int
	WidthMHz    int
	RSSI        int
	SignalPct   int
	Noise       int
	PHYRate     float64
	TxRate      float64
	Security    string
}

var accentReplacer = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a", "å", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ç", "c", "ñ", "n", "ß", "ss",
)

// normalizeLabel lowercases a localized key and strips accents and punctuation
// so pt-BR and en-US output share the same parser.
func normalizeLabel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = accentReplacer.Replace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == ' ', r == '/':
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func keyIs(key string, names ...string) bool {
	for _, n := range names {
		if key == n {
			return true
		}
	}
	return false
}

func keyHas(key string, fragments ...string) bool {
	for _, f := range fragments {
		if strings.Contains(key, f) {
			return true
		}
	}
	return false
}

func parseLooseFloat(s string) float64 {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, ",", ".")
	s = strings.TrimSuffix(s, "%")
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || r == '.' || r == '-' {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			break
		}
	}
	v, _ := strconv.ParseFloat(b.String(), 64)
	return v
}

func parseLooseInt(s string) int {
	return int(parseLooseFloat(s))
}

func firstInt(s string) int {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			break
		}
	}
	n, _ := strconv.Atoi(b.String())
	return n
}

func connectedState(state string) bool {
	k := normalizeLabel(state)
	if k == "" {
		return false
	}
	return keyHas(k, "connected", "conectado", "connecte", "verbunden", "connesso", "verbonden", "running")
}

func disconnectedState(state string) bool {
	k := normalizeLabel(state)
	return keyHas(k, "disconnected", "desconectado", "deconnecte", "getrennt", "disconnesso", "niet verbonden")
}

// bandFromChannel resolves a band from a channel and, when available, a
// frequency in MHz.
func bandFromChannel(ch, freqMHz int) string {
	switch {
	case freqMHz >= 5925:
		return "6 GHz"
	case freqMHz >= 4900:
		return "5 GHz"
	case freqMHz >= 2400 && freqMHz < 2500:
		return "2.4 GHz"
	case ch >= 1 && ch <= 14:
		return "2.4 GHz"
	case ch >= 32 && ch <= 196:
		return "5 GHz"
	case ch > 196:
		return "6 GHz"
	default:
		return ""
	}
}

func normalizeBand(s string) string {
	k := normalizeLabel(s)
	switch {
	case strings.Contains(k, "6"):
		return "6 GHz"
	case strings.Contains(k, "5"):
		return "5 GHz"
	case strings.Contains(k, "2"):
		return "2.4 GHz"
	default:
		return ""
	}
}

// parseNetshInterfaces parses `netsh wlan show interfaces` in en-US and pt-BR.
func parseNetshInterfaces(text string) []wifiIface {
	var out []wifiIface
	var cur *wifiIface
	flush := func() {
		if cur != nil && (cur.Name != "" || cur.SSID != "") {
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(text, "\n") {
		rawKey, rawValue, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := normalizeLabel(rawKey)
		value := strings.TrimSpace(rawValue)
		if key == "" {
			continue
		}
		if keyIs(key, "name", "nome", "nombre", "nom") {
			flush()
			cur = &wifiIface{Name: value}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case keyIs(key, "description", "descricao", "beschreibung", "descripcion"):
			cur.Description = value
		case keyIs(key, "state", "estado", "etat", "status", "zustand"):
			cur.State = value
		case key == "ssid":
			cur.SSID = value
		case key == "bssid":
			cur.BSSID = value
		case keyIs(key, "band", "banda", "bande", "frequenzband"):
			cur.Band = normalizeBand(value)
		case keyIs(key, "channel", "canal", "kanal"):
			cur.Channel = firstInt(value)
		case keyIs(key, "channel width", "largura do canal", "kanalbreite", "largeur du canal"):
			cur.WidthMHz = firstInt(value)
		case keyHas(key, "receive rate", "taxa de recepcao", "empfangsrate", "taux de reception", "velocidad de recepcion"):
			cur.PHYRate = parseLooseFloat(value)
		case keyHas(key, "transmit rate", "taxa de transmissao", "senderate", "taux de transmission", "velocidad de transmision"):
			cur.TxRate = parseLooseFloat(value)
		case keyIs(key, "signal", "sinal", "senal", "signalstarke", "segnale"):
			cur.SignalPct = firstInt(value)
		case keyIs(key, "authentication", "autenticacao", "authentifizierung", "autenticacion"):
			cur.Security = value
		}
	}
	flush()
	for i := range out {
		w := &out[i]
		if w.RSSI == 0 && w.SignalPct > 0 {
			w.RSSI = w.SignalPct/2 - 100
		}
		if w.Band == "" {
			w.Band = bandFromChannel(w.Channel, 0)
		}
		if w.PHYRate == 0 {
			w.PHYRate = w.TxRate
		}
	}
	return out
}

// parseNetshNetworks counts nearby SSIDs and channel usage.
func parseNetshNetworks(text string) (neighbors int, channels map[int]int) {
	channels = map[int]int{}
	for _, line := range strings.Split(text, "\n") {
		rawKey, rawValue, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := normalizeLabel(rawKey)
		switch {
		case strings.HasPrefix(key, "ssid ") && !strings.HasPrefix(key, "bssid "):
			neighbors++
		case keyIs(key, "channel", "canal", "kanal"):
			if ch := firstInt(rawValue); ch > 0 {
				channels[ch]++
			}
		}
	}
	return neighbors, channels
}

// parseAirport parses `airport -I`.
func parseAirport(text string) *WiFiInfo {
	fields := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields[normalizeLabel(k)] = strings.TrimSpace(v)
	}
	info := &WiFiInfo{
		SSID:     fields["ssid"],
		BSSID:    fields["bssid"],
		State:    fields["state"],
		Security: fields["link auth"],
		RSSI:     parseLooseInt(fields["agrctlrssi"]),
		Noise:    parseLooseInt(fields["agrctlnoise"]),
		TxRate:   parseLooseFloat(fields["lasttxrate"]),
		PHYRate:  parseLooseFloat(fields["lasttxrate"]),
	}
	if info.SSID == "" && !connectedState(info.State) {
		return nil
	}
	ch, width := parseAirportChannel(fields["channel"])
	info.Channel = ch
	info.WidthMHz = width
	info.Band = bandFromChannel(ch, 0)
	if info.Noise != 0 {
		info.SNR = info.RSSI - info.Noise
	}
	return info
}

func parseAirportChannel(v string) (channel, width int) {
	parts := strings.Split(v, ",")
	if len(parts) > 0 {
		channel = firstInt(parts[0])
	}
	if len(parts) > 1 {
		width = firstInt(parts[1])
	}
	return channel, width
}

// parseSystemProfiler parses the current network block of SPAirPortDataType.
func parseSystemProfiler(text string) (string, *WiFiInfo) {
	var info *WiFiInfo
	iface := ""
	inCurrent := false
	ssidIndent := -1
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if strings.HasSuffix(trimmed, ":") && strings.HasPrefix(trimmed, "en") {
			iface = strings.TrimSuffix(trimmed, ":")
		}
		if strings.HasPrefix(trimmed, "Current Network Information:") {
			inCurrent = true
			ssidIndent = -1
			continue
		}
		if !inCurrent {
			continue
		}
		if ssidIndent < 0 {
			if strings.HasSuffix(trimmed, ":") && indent > 0 {
				ssidIndent = indent
				info = &WiFiInfo{SSID: strings.TrimSuffix(trimmed, ":"), State: "running"}
			}
			continue
		}
		if indent <= ssidIndent {
			break
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		switch normalizeLabel(k) {
		case "channel":
			info.Channel = firstInt(v)
			info.Band = bandFromChannel(info.Channel, 0)
			if i := strings.Index(v, "("); i >= 0 {
				inner := strings.ToLower(v[i:])
				if strings.Contains(inner, "6ghz") {
					info.Band = "6 GHz"
				} else if strings.Contains(inner, "5ghz") {
					info.Band = "5 GHz"
				} else if strings.Contains(inner, "2ghz") || strings.Contains(inner, "2.4ghz") {
					info.Band = "2.4 GHz"
				}
				// The width is the MHz figure inside the parentheses, e.g.
				// "(5GHz, 80MHz)" — not the "5" of "5GHz".
				if j := strings.LastIndex(inner, "mhz"); j > 0 {
					k := j
					for k > 0 && (inner[k-1] == '.' || (inner[k-1] >= '0' && inner[k-1] <= '9')) {
						k--
					}
					info.WidthMHz = firstInt(inner[k:j])
				}
			}
		case "signal / noise", "signal/noise":
			parts := strings.Split(v, "/")
			info.RSSI = parseLooseInt(parts[0])
			if len(parts) > 1 {
				info.Noise = parseLooseInt(parts[1])
			}
		case "transmit rate":
			info.TxRate = parseLooseFloat(v)
			info.PHYRate = info.TxRate
		case "phy mode":
			info.Security = strings.TrimSpace(v)
		}
	}
	if info != nil && info.Noise != 0 {
		info.SNR = info.RSSI - info.Noise
	}
	return iface, info
}

// parseIWLink parses `iw dev <iface> link`.
func parseIWLink(text string) *WiFiInfo {
	info := &WiFiInfo{State: "disconnected"}
	freq := 0
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Connected to ") {
			rest := strings.TrimPrefix(trimmed, "Connected to ")
			info.BSSID = strings.Fields(rest)[0]
			info.State = "connected"
			continue
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key := normalizeLabel(k)
		value := strings.TrimSpace(v)
		switch {
		case key == "ssid":
			info.SSID = value
		case key == "freq":
			freq = parseLooseInt(value)
		case key == "signal":
			info.RSSI = parseLooseInt(value)
		case key == "tx bitrate":
			info.TxRate = parseLooseFloat(value)
			if info.PHYRate == 0 {
				info.PHYRate = info.TxRate
			}
		case key == "rx bitrate":
			if r := parseLooseFloat(value); r > info.PHYRate {
				info.PHYRate = r
			}
		}
	}
	if info.State != "connected" && info.SSID == "" {
		return nil
	}
	if freq > 0 {
		info.Band = bandFromChannel(0, freq)
	}
	return info
}

// parseIWInfo parses `iw dev <iface> info` for channel and width.
func parseIWInfo(text string) (channel, width, freq int) {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "channel ") {
			fields := strings.Fields(trimmed)
			if len(fields) >= 2 {
				channel = firstInt(fields[1])
			}
			if i := strings.Index(trimmed, "("); i >= 0 {
				freq = firstInt(trimmed[i:])
			}
			if i := strings.Index(trimmed, "width:"); i >= 0 {
				width = firstInt(trimmed[i:])
			}
		}
	}
	return channel, width, freq
}

// parseProcWireless is the fallback when iw is not installed.
func parseProcWireless(text, iface string) *WiFiInfo {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasPrefix(fields[0], iface+":") {
			continue
		}
		link := parseLooseInt(fields[2])
		level := parseLooseInt(fields[3])
		info := &WiFiInfo{State: "connected", SignalPct: link, RSSI: level}
		if info.RSSI == 0 {
			info.RSSI = link/2 - 100
		}
		return info
	}
	return nil
}

func linuxDriver(iface string) string {
	data, err := os.ReadFile(filepath.Join("/sys/class/net", iface, "device", "uevent"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "DRIVER="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isWirelessIface(iface string) bool {
	if iface == "" {
		return false
	}
	_, err := os.Stat(filepath.Join("/sys/class/net", iface, "wireless"))
	return err == nil
}

func firstWirelessIface() string {
	entries, err := os.ReadDir("/sys/class/net")
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if isWirelessIface(entry.Name()) {
			return entry.Name()
		}
	}
	return ""
}

func sameInterface(candidate, active string) bool {
	if active == "" {
		return false
	}
	a := strings.ToLower(strings.TrimSpace(active))
	c := strings.ToLower(strings.TrimSpace(candidate))
	return a == c || (c != "" && strings.Contains(a, c))
}

// detectWiFi returns the wireless link when the active path is Wi-Fi.
func detectWiFi(activeIface string) (*WiFiInfo, bool) {
	switch runtime.GOOS {
	case "windows":
		return detectWindowsWiFi(activeIface)
	case "darwin":
		return detectDarwinWiFi(activeIface)
	default:
		return detectLinuxWiFi(activeIface)
	}
}

// windowsWiFiFromOutput parses `netsh wlan show interfaces` and picks the
// record matching the active interface.
func windowsWiFiFromOutput(out, activeIface string) *WiFiInfo {
	ifaces := parseNetshInterfaces(out)
	var chosen *wifiIface
	for i := range ifaces {
		w := &ifaces[i]
		if sameInterface(w.Name, activeIface) || sameInterface(w.Description, activeIface) {
			chosen = w
			break
		}
	}
	if chosen == nil {
		return nil
	}
	info := &WiFiInfo{
		SSID:      chosen.SSID,
		BSSID:     chosen.BSSID,
		State:     chosen.State,
		Band:      chosen.Band,
		Channel:   chosen.Channel,
		WidthMHz:  chosen.WidthMHz,
		RSSI:      chosen.RSSI,
		SignalPct: chosen.SignalPct,
		Noise:     chosen.Noise,
		PHYRate:   chosen.PHYRate,
		TxRate:    chosen.TxRate,
		Security:  chosen.Security,
		Driver:    chosen.Description,
		Default:   true,
	}
	if info.Noise != 0 {
		info.SNR = info.RSSI - info.Noise
	}
	if connectedState(chosen.State) && chosen.SSID != "" {
		info.State = "connected"
	} else if info.SSID == "" && disconnectedState(chosen.State) {
		info.State = "disconnected"
	}
	return info
}

func detectWindowsWiFi(activeIface string) (*WiFiInfo, bool) {
	out := commandOutput(3*time.Second, "netsh", "wlan", "show", "interfaces")
	if strings.TrimSpace(out) == "" {
		return nil, false
	}
	info := windowsWiFiFromOutput(out, activeIface)
	if info == nil {
		return nil, false
	}
	if info.State == "connected" {
		neighbors, channels := parseNetshNetworks(commandOutput(4*time.Second, "netsh", "wlan", "show", "networks", "mode=bssid"))
		info.Neighbors = neighbors
		info.Congestion = channels[info.Channel]
	}
	return info, true
}

func detectDarwinWiFi(activeIface string) (*WiFiInfo, bool) {
	airportPaths := []string{
		"/System/Library/PrivateFrameworks/Apple80211.framework/Versions/Current/Resources/airport",
		"airport",
	}
	for _, path := range airportPaths {
		out := commandOutput(3*time.Second, path, "-I")
		if strings.TrimSpace(out) == "" {
			continue
		}
		if info := parseAirport(out); info != nil {
			info.Default = true
			info.Driver = "airport"
			return info, true
		}
	}
	iface, info := parseSystemProfiler(commandOutput(8*time.Second, "system_profiler", "SPAirPortDataType"))
	if info == nil || info.SSID == "" {
		return nil, false
	}
	if activeIface != "" && iface != "" && !sameInterface(iface, activeIface) {
		return nil, false
	}
	info.Default = true
	info.Driver = "system_profiler"
	return info, true
}

func detectLinuxWiFi(activeIface string) (*WiFiInfo, bool) {
	iface := activeIface
	if !isWirelessIface(iface) {
		iface = firstWirelessIface()
	}
	if iface == "" {
		return nil, false
	}
	linkOut := commandOutput(3*time.Second, "iw", "dev", iface, "link")
	var info *WiFiInfo
	if strings.TrimSpace(linkOut) != "" {
		info = parseIWLink(linkOut)
	}
	if info == nil {
		if data, err := os.ReadFile("/proc/net/wireless"); err == nil {
			info = parseProcWireless(string(data), iface)
		}
	}
	if info == nil {
		return &WiFiInfo{State: "disconnected", Default: true, Driver: linuxDriver(iface)}, true
	}
	ch, width, freq := parseIWInfo(commandOutput(2*time.Second, "iw", "dev", iface, "info"))
	if info.Channel == 0 {
		info.Channel = ch
	}
	if info.WidthMHz == 0 {
		info.WidthMHz = width
	}
	if info.Band == "" {
		info.Band = bandFromChannel(info.Channel, freq)
	}
	if info.Noise != 0 {
		info.SNR = info.RSSI - info.Noise
	}
	info.Driver = linuxDriver(iface)
	info.Default = true
	return info, true
}

// readWiFiState is the cheap sampler used by the link monitor. On Windows it
// skips `netsh wlan show networks`, which takes seconds, because the monitor
// only needs band, channel, BSSID and signal.
func readWiFiState(activeIface string) *WiFiInfo {
	if runtime.GOOS == "windows" {
		out := commandOutput(2*time.Second, "netsh", "wlan", "show", "interfaces")
		if strings.TrimSpace(out) == "" {
			return nil
		}
		return windowsWiFiFromOutput(out, activeIface)
	}
	info, ok := detectWiFi(activeIface)
	if !ok {
		return nil
	}
	return info
}

// runWiFi reports the wireless link. It is informational and has no weight.
func runWiFi(ctx context.Context, opts Options, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckWiFi, Title: "Wi-Fi link", Category: "Link"}
	emit(Event{Type: EventProgress, ID: CheckWiFi, Progress: 0.3, Note: "Reading wireless link"})

	info := readWiFiState(opts.Interface)
	if info == nil {
		res.Status = StatusSkip
		res.Message = "Wired or non-Wi-Fi link — wireless metrics unavailable."
		res.Metrics = append(res.Metrics, Metric{Label: "Wireless", Value: "not the active path"})
		res.Duration = time.Since(started)
		return res
	}

	emit(Event{Type: EventProgress, ID: CheckWiFi, Progress: 0.9, Note: "Checking signal and channel"})

	if info.SSID != "" {
		res.Metrics = append(res.Metrics, Metric{Label: "Network", Value: info.SSID})
	}
	if info.BSSID != "" {
		res.Metrics = append(res.Metrics, Metric{Label: "Access point", Value: info.BSSID})
	}
	band := fallback(info.Band, "unknown band")
	channel := "unknown"
	if info.Channel > 0 {
		channel = fmt.Sprintf("ch %d", info.Channel)
		if info.WidthMHz > 0 {
			channel += fmt.Sprintf(" · %d MHz", info.WidthMHz)
		}
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Band", Value: band, Hint: channel},
	)
	if info.RSSI != 0 {
		signal := fmt.Sprintf("%d dBm · %s", info.RSSI, info.Quality())
		hint := ""
		if info.SignalPct > 0 {
			hint = fmt.Sprintf("%d%% reported signal", info.SignalPct)
		}
		res.Metrics = append(res.Metrics, Metric{Label: "Signal", Value: signal, Hint: hint})
	}
	if info.Noise != 0 {
		res.Metrics = append(res.Metrics, Metric{Label: "Noise / SNR", Value: fmt.Sprintf("%d dBm / %d dB", info.Noise, info.SNR)})
	}
	if info.PHYRate > 0 {
		res.Metrics = append(res.Metrics, Metric{Label: "PHY rate", Value: FormatMbps(info.PHYRate)})
	}
	if info.Security != "" {
		res.Metrics = append(res.Metrics, Metric{Label: "Security", Value: info.Security})
	}
	if info.Driver != "" {
		res.Metrics = append(res.Metrics, Metric{Label: "Adapter", Value: info.Driver})
	}
	if info.Neighbors > 0 {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Neighbors",
			Value: fmt.Sprintf("%d networks · %d on this channel", info.Neighbors, info.Congestion),
		})
	}

	res.Score = 100
	res.Status = StatusPass
	if info.SSID != "" {
		res.Message = fmt.Sprintf("%s · %s · %d dBm", band, channel, info.RSSI)
	} else {
		res.Message = "Wireless adapter present but not associated."
	}

	if !connectedState(info.State) || info.SSID == "" {
		res.Status = StatusWarn
		res.Score = 40
		res.Message = "Wi-Fi is not associated with an access point."
		res.Issues = append(res.Issues, Issue{
			Check: CheckWiFi, Severity: StatusWarn,
			Message: "The wireless adapter is not connected.",
			Hint:    "Join a network or check the adapter; a wired link is more reliable.",
		})
	}

	if info.RSSI != 0 && info.RSSI <= -75 {
		res.Status = StatusWarn
		res.Score = minScore(res.Score, 45)
		res.Issues = append(res.Issues, Issue{
			Check: CheckWiFi, Severity: StatusWarn,
			Message: fmt.Sprintf("Wi-Fi signal is very weak (%d dBm, %s).", info.RSSI, info.Quality()),
			Hint:    "Move closer to the access point, remove obstructions, or use a wired link.",
		})
	} else if info.RSSI != 0 && info.RSSI <= -67 {
		res.Status = StatusWarn
		res.Score = minScore(res.Score, 70)
		res.Issues = append(res.Issues, Issue{
			Check: CheckWiFi, Severity: StatusWarn,
			Message: fmt.Sprintf("Wi-Fi signal is weak (%d dBm, %s).", info.RSSI, info.Quality()),
			Hint:    "Expect retries and latency spikes at this signal level.",
		})
	}

	if info.Band == "2.4 GHz" {
		res.Issues = append(res.Issues, Issue{
			Check: CheckWiFi, Severity: StatusWarn,
			Message: fmt.Sprintf("Connected on 2.4 GHz (channel %d), the congested band.", info.Channel),
			Hint:    "Prefer 5 GHz or 6 GHz when the access point offers it; 2.4 GHz is shared with Bluetooth and neighbors.",
		})
		if res.Status == StatusPass {
			res.Status = StatusWarn
			res.Score = minScore(res.Score, 80)
		}
	}
	if info.Congestion >= 5 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckWiFi, Severity: StatusWarn,
			Message: fmt.Sprintf("%d neighboring networks share channel %d.", info.Congestion, info.Channel),
			Hint:    "Channel contention causes retries and jitter. Let the router pick a cleaner channel.",
		})
	}
	if info.Security != "" && !strings.Contains(normalizeLabel(info.Security), "wpa") &&
		!strings.Contains(normalizeLabel(info.Security), "wep") &&
		!strings.Contains(normalizeLabel(info.Security), "802.1x") {
		res.Issues = append(res.Issues, Issue{
			Check: CheckWiFi, Severity: StatusWarn,
			Message: "The wireless network does not use WPA encryption.",
			Hint:    "Open networks expose traffic and often enforce captive portals.",
		})
	}

	res.Duration = time.Since(started)
	return res
}

func minScore(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
