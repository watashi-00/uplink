package check

import (
	"os"
	"path/filepath"
	"testing"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(data)
}

func TestParseNetshInterfaces(t *testing.T) {
	cases := []struct {
		file string
		ssid string
	}{
		{"netsh_interfaces_en.txt", "HomeNet"},
		{"netsh_interfaces_ptbr.txt", "Rede de Casa"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			ifaces := parseNetshInterfaces(readFixture(t, tc.file))
			if len(ifaces) != 1 {
				t.Fatalf("interfaces = %d, want 1", len(ifaces))
			}
			w := ifaces[0]
			if w.Name != "Wi-Fi" {
				t.Errorf("name = %q, want Wi-Fi", w.Name)
			}
			if !connectedState(w.State) {
				t.Errorf("state %q not recognised as connected", w.State)
			}
			if w.SSID != tc.ssid {
				t.Errorf("ssid = %q, want %q", w.SSID, tc.ssid)
			}
			if w.BSSID != "a4:2b:8c:11:22:33" {
				t.Errorf("bssid = %q", w.BSSID)
			}
			if w.Band != "5 GHz" {
				t.Errorf("band = %q, want 5 GHz", w.Band)
			}
			if w.Channel != 149 {
				t.Errorf("channel = %d, want 149", w.Channel)
			}
			if w.PHYRate != 866.7 || w.TxRate != 780 {
				t.Errorf("rates = %v/%v, want 866.7/780", w.PHYRate, w.TxRate)
			}
			if w.SignalPct != 86 {
				t.Errorf("signal = %d, want 86", w.SignalPct)
			}
			if w.RSSI != -57 {
				t.Errorf("rssi = %d, want -57", w.RSSI)
			}
			if w.Security == "" {
				t.Errorf("security was not parsed")
			}
			if w.Description == "" {
				t.Errorf("description was not parsed")
			}
		})
	}
}

func TestParseNetshInterfacesLocalizedVariants(t *testing.T) {
	// French and German headings should still map onto the same fields.
	cases := []string{
		"    Nom                    : Wi-Fi\n    État                   : connecté\n    SSID                   : HomeNet\n    Bande                  : 5 GHz\n    Canal                  : 36\n    Signal                 : 70%\n",
		"    Name                   : WLAN\n    Zustand                : verbunden\n    SSID                   : HomeNet\n    Frequenzband           : 2,4 GHz\n    Kanal                  : 6\n    Signalstärke           : 50%\n",
	}
	for i, text := range cases {
		ifaces := parseNetshInterfaces(text)
		if len(ifaces) != 1 {
			t.Fatalf("case %d: interfaces = %d, want 1", i, len(ifaces))
		}
		w := ifaces[0]
		if w.SSID != "HomeNet" || !connectedState(w.State) {
			t.Errorf("case %d: ssid=%q state=%q", i, w.SSID, w.State)
		}
		if w.Band == "" || w.Channel == 0 {
			t.Errorf("case %d: band=%q channel=%d", i, w.Band, w.Channel)
		}
		if w.RSSI == 0 {
			t.Errorf("case %d: rssi not derived from signal percent", i)
		}
	}
}

func TestParseNetshInterfacesMultiple(t *testing.T) {
	text := "There are 2 interfaces on the system:\n\n" +
		"    Name                   : Wi-Fi\n    State                  : connected\n    SSID                   : HomeNet\n    Channel                : 44\n\n" +
		"    Name                   : Wi-Fi 2\n    State                  : disconnected\n    SSID                   : \n"
	ifaces := parseNetshInterfaces(text)
	if len(ifaces) != 2 {
		t.Fatalf("interfaces = %d, want 2", len(ifaces))
	}
	if ifaces[0].Band != "5 GHz" || ifaces[0].Channel != 44 {
		t.Errorf("first interface = %+v", ifaces[0])
	}
	if !disconnectedState(ifaces[1].State) || ifaces[1].SSID != "" {
		t.Errorf("second interface = %+v", ifaces[1])
	}
}

func TestParseNetshNetworks(t *testing.T) {
	neighbors, channels := parseNetshNetworks(readFixture(t, "netsh_networks_en.txt"))
	if neighbors != 3 {
		t.Errorf("neighbors = %d, want 3", neighbors)
	}
	if channels[149] != 2 {
		t.Errorf("channel 149 count = %d, want 2", channels[149])
	}
	if channels[6] != 1 {
		t.Errorf("channel 6 count = %d, want 1", channels[6])
	}
}

func TestParseAirport(t *testing.T) {
	info := parseAirport(readFixture(t, "airport.txt"))
	if info == nil {
		t.Fatal("parseAirport returned nil")
	}
	if info.SSID != "HomeNet" || info.BSSID != "a4:2b:8c:11:22:33" {
		t.Errorf("ssid/bssid = %q/%q", info.SSID, info.BSSID)
	}
	if info.RSSI != -52 || info.Noise != -92 {
		t.Errorf("rssi/noise = %d/%d, want -52/-92", info.RSSI, info.Noise)
	}
	if info.SNR != 40 {
		t.Errorf("snr = %d, want 40", info.SNR)
	}
	if info.Channel != 149 || info.WidthMHz != 80 || info.Band != "5 GHz" {
		t.Errorf("channel = %d width = %d band = %q", info.Channel, info.WidthMHz, info.Band)
	}
	if info.TxRate != 780 {
		t.Errorf("tx rate = %v, want 780", info.TxRate)
	}
	if info.Security != "wpa3-psk" {
		t.Errorf("security = %q", info.Security)
	}
	if !connectedState(info.State) {
		t.Errorf("state = %q", info.State)
	}
}

func TestParseAirportDisconnected(t *testing.T) {
	text := "     agrCtlRSSI: 0\n     state: init\n            SSID: \n"
	if info := parseAirport(text); info != nil {
		t.Errorf("expected nil for unassociated interface, got %+v", info)
	}
}

func TestParseSystemProfiler(t *testing.T) {
	text := `      Interfaces:
        en0:
          Card Type: Wi-Fi
          Current Network Information:
            HomeNet:
              PHY Mode: 802.11ax
              Channel: 149 (5GHz, 80MHz)
              Signal / Noise: -55 dBm / -90 dBm
              Transmit Rate: 1200
          Other Local Wi-Fi Networks:
            Neighbor:
              Channel: 6 (2GHz, 20MHz)
`
	iface, info := parseSystemProfiler(text)
	if info == nil {
		t.Fatal("parseSystemProfiler returned nil")
	}
	if iface != "en0" {
		t.Errorf("iface = %q, want en0", iface)
	}
	if info.SSID != "HomeNet" {
		t.Errorf("ssid = %q", info.SSID)
	}
	if info.Channel != 149 || info.Band != "5 GHz" || info.WidthMHz != 80 {
		t.Errorf("channel = %d band = %q width = %d", info.Channel, info.Band, info.WidthMHz)
	}
	if info.RSSI != -55 || info.Noise != -90 || info.SNR != 35 {
		t.Errorf("signal = %d noise = %d snr = %d", info.RSSI, info.Noise, info.SNR)
	}
	if info.TxRate != 1200 {
		t.Errorf("tx = %v, want 1200", info.TxRate)
	}
}

func TestParseSystemProfiler6GHz(t *testing.T) {
	text := `        en0:
          Current Network Information:
            HomeNet:
              Channel: 37 (6GHz, 160MHz)
              Signal / Noise: -60 dBm / -95 dBm
`
	_, info := parseSystemProfiler(text)
	if info == nil {
		t.Fatal("parseSystemProfiler returned nil")
	}
	if info.Band != "6 GHz" || info.WidthMHz != 160 {
		t.Errorf("band = %q width = %d", info.Band, info.WidthMHz)
	}
}

func TestParseIWLink(t *testing.T) {
	info := parseIWLink(readFixture(t, "iw_link.txt"))
	if info == nil {
		t.Fatal("parseIWLink returned nil")
	}
	if info.State != "connected" {
		t.Errorf("state = %q", info.State)
	}
	if info.SSID != "HomeNet" || info.BSSID != "a4:2b:8c:11:22:33" {
		t.Errorf("ssid/bssid = %q/%q", info.SSID, info.BSSID)
	}
	if info.Band != "5 GHz" {
		t.Errorf("band = %q, want 5 GHz", info.Band)
	}
	if info.RSSI != -58 {
		t.Errorf("rssi = %d, want -58", info.RSSI)
	}
	if info.TxRate != 433.3 || info.PHYRate != 866.7 {
		t.Errorf("rates = tx %v phy %v", info.TxRate, info.PHYRate)
	}
}

func TestParseIWLinkDisconnected(t *testing.T) {
	if info := parseIWLink("Not connected.\n"); info != nil {
		t.Errorf("expected nil, got %+v", info)
	}
}

func TestParseIWInfo(t *testing.T) {
	text := "Interface wlan0\n\tifindex 3\n\twdev 0x1\n\taddr a0:b1:c2:d3:e4:f5\n\tssid HomeNet\n\ttype managed\n\tchannel 149 (5745 MHz), width: 80 MHz, center1: 5775 MHz\n"
	ch, width, freq := parseIWInfo(text)
	if ch != 149 || width != 80 || freq != 5745 {
		t.Errorf("got channel=%d width=%d freq=%d", ch, width, freq)
	}
}

func TestParseProcWireless(t *testing.T) {
	info := parseProcWireless(readFixture(t, "proc_net_wireless.txt"), "wlan0")
	if info == nil {
		t.Fatal("parseProcWireless returned nil")
	}
	if info.RSSI != -52 || info.SignalPct != 58 {
		t.Errorf("rssi = %d signal = %d", info.RSSI, info.SignalPct)
	}
}

func TestBandFromChannel(t *testing.T) {
	cases := []struct {
		ch, freq int
		want     string
	}{
		{6, 0, "2.4 GHz"},
		{1, 0, "2.4 GHz"},
		{14, 0, "2.4 GHz"},
		{36, 0, "5 GHz"},
		{149, 0, "5 GHz"},
		{0, 2412, "2.4 GHz"},
		{0, 5745, "5 GHz"},
		{0, 5975, "6 GHz"},
		{0, 0, ""},
	}
	for _, tc := range cases {
		if got := bandFromChannel(tc.ch, tc.freq); got != tc.want {
			t.Errorf("bandFromChannel(%d, %d) = %q, want %q", tc.ch, tc.freq, got, tc.want)
		}
	}
}

func TestWiFiQuality(t *testing.T) {
	var nilInfo *WiFiInfo
	if nilInfo.Quality() != "unknown" {
		t.Errorf("nil quality = %q", nilInfo.Quality())
	}
	cases := map[int]string{-45: "excellent", -55: "good", -65: "fair", -70: "weak", -85: "poor"}
	for rssi, want := range cases {
		w := &WiFiInfo{RSSI: rssi}
		if got := w.Quality(); got != want {
			t.Errorf("Quality(%d) = %q, want %q", rssi, got, want)
		}
	}
}

func TestRunWiFiSkipOnWired(t *testing.T) {
	// An empty interface name on a non-Wi-Fi machine should be a skip, but the
	// test only asserts the wired path when no wireless interface exists.
	if name := firstWirelessIface(); name != "" || readWiFiState("") != nil {
		t.Skip("machine has a wireless interface; wired skip path not deterministic")
	}
	res := runWiFi(nil, Options{}, func(Event) {})
	if res.ID != CheckWiFi {
		t.Errorf("id = %q", res.ID)
	}
	if res.Status != StatusSkip {
		t.Errorf("status = %q, want skip", res.Status)
	}
}
