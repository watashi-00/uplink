package check

import (
	"strings"
	"testing"
)

func TestParseRoutePrint(t *testing.T) {
	for _, file := range []string{"route_print_en.txt", "route_print_ptbr.txt"} {
		t.Run(file, func(t *testing.T) {
			routes := parseRoutePrint(readFixture(t, file))
			if len(routes) != 2 {
				t.Fatalf("default routes = %d, want 2: %+v", len(routes), routes)
			}
			// Metric 5 must sort ahead of metric 35 even though it appears
			// second in the table, matching the OS route selection.
			if routes[0].Gateway != "172.24.16.1" || routes[0].Interface != "172.24.16.50" || routes[0].Metric != 5 {
				t.Errorf("best route = %+v", routes[0])
			}
			if routes[1].Gateway != "192.168.1.1" || routes[1].Metric != 35 {
				t.Errorf("second route = %+v", routes[1])
			}
		})
	}
}

func TestParseRoutePrintMetricSort(t *testing.T) {
	text := "Network Destination Netmask Gateway Interface Metric\n" +
		"0.0.0.0 0.0.0.0 192.168.0.1 192.168.0.10 100\n" +
		"0.0.0.0 0.0.0.0 10.0.0.1 10.0.0.2 5\n"
	routes := parseRoutePrint(text)
	if len(routes) != 2 || routes[0].Metric != 5 {
		t.Fatalf("routes not sorted by metric: %+v", routes)
	}
}

func TestParseNetstatRoutes(t *testing.T) {
	routes := parseNetstatRoutes(readFixture(t, "netstat_darwin.txt"))
	if len(routes) != 2 {
		t.Fatalf("default routes = %d, want 2", len(routes))
	}
	if routes[0].Gateway != "192.168.1.1" || routes[0].Interface != "en0" {
		t.Errorf("first route = %+v", routes[0])
	}
	if routes[1].Gateway != "10.8.0.1" || routes[1].Interface != "utun3" {
		t.Errorf("second route = %+v", routes[1])
	}
}

func TestParseIPRoute(t *testing.T) {
	routes := parseIPRoute(readFixture(t, "ip_route_linux.txt"))
	if len(routes) != 3 {
		t.Fatalf("default routes = %d, want 3: %+v", len(routes), routes)
	}
	want := []struct {
		gw     string
		iface  string
		metric int
	}{
		{"10.8.0.1", "tun0", 50},
		{"192.168.1.1", "eth0", 100},
		{"192.168.1.254", "wlan0", 600},
	}
	for i, w := range want {
		if routes[i].Gateway != w.gw || routes[i].Interface != w.iface || routes[i].Metric != w.metric {
			t.Errorf("route %d = %+v, want %+v", i, routes[i], w)
		}
	}
}

func TestParsePingTimes(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []float64
	}{
		{
			"windows en-US",
			"Reply from 192.168.1.1: bytes=32 time=3ms TTL=64\nReply from 192.168.1.1: bytes=32 time=4ms TTL=64\nReply from 192.168.1.1: bytes=32 time<1ms TTL=64\n",
			[]float64{3, 4, 0.5},
		},
		{
			"windows pt-BR",
			"Resposta de 192.168.1.1: bytes=32 tempo=2ms TTL=64\nResposta de 192.168.1.1: bytes=32 tempo=5ms TTL=64\nResposta de 192.168.1.1: bytes=32 tempo<1ms TTL=64\n",
			[]float64{2, 5, 0.5},
		},
		{
			"linux iputils",
			"64 bytes from 192.168.1.1: icmp_seq=1 ttl=64 time=1.23 ms\n64 bytes from 192.168.1.1: icmp_seq=2 ttl=64 time=1.5 ms\n",
			[]float64{1.2, 1.5},
		},
		{
			"windows es-ES with comma",
			"Respuesta desde 192.168.1.1: bytes=32 tiempo=7,5ms TTL=64\n",
			[]float64{7.5},
		},
		{
			"macOS",
			"64 bytes from 192.168.1.1: icmp_seq=0 ttl=64 time=2.345 ms\n",
			[]float64{2.3},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parsePingTimes(tc.text)
			if len(got) != len(tc.want) {
				t.Fatalf("samples = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("sample %d = %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestIsGlobalIPv6(t *testing.T) {
	yes := []string{"2606:4700:4700::1111", "2001:4860:4860::8888", "2804:14d:1:0::1"}
	for _, a := range yes {
		if !isGlobalIPv6(a) {
			t.Errorf("isGlobalIPv6(%q) = false, want true", a)
		}
	}
	no := []string{"fe80::1", "fc00::1", "fd12:3456::1", "::1", "::", "192.168.1.1", ""}
	for _, a := range no {
		if isGlobalIPv6(a) {
			t.Errorf("isGlobalIPv6(%q) = true, want false", a)
		}
	}
}

func TestBuildLinkResultMultipleDefaultRoutes(t *testing.T) {
	res := buildLinkResult(linkInfo{
		Interface:     "Wi-Fi",
		LocalIP:       "192.168.1.42",
		Gateway:       "172.24.16.1",
		DefaultRoutes: 2,
		MTU:           1500,
		IPv6:          []string{"2804:14d:1:0::1"},
	})
	if res.Status != StatusPass {
		t.Errorf("status = %q, want pass", res.Status)
	}
	var metric, issue bool
	for _, m := range res.Metrics {
		if m.Label == "Default routes" && m.Value == "2 · using 172.24.16.1" {
			metric = true
		}
	}
	for _, is := range res.Issues {
		if is.Severity == StatusWarn && strings.Contains(is.Message, "2 IPv4 default routes") {
			issue = true
		}
	}
	if !metric || !issue {
		t.Errorf("multi-route warning missing: metric=%v issue=%v result=%+v", metric, issue, res)
	}
}

func TestBuildLinkResultSingleRouteHasNoWarning(t *testing.T) {
	res := buildLinkResult(linkInfo{Interface: "Ethernet", LocalIP: "10.0.0.2", Gateway: "10.0.0.1", DefaultRoutes: 1})
	if len(res.Issues) != 0 || res.Status != StatusPass {
		t.Errorf("unexpected issues for a single route: %+v", res)
	}
	for _, m := range res.Metrics {
		if m.Label == "Default routes" {
			t.Errorf("unexpected default routes metric: %+v", m)
		}
	}
}

func TestIsIPv4(t *testing.T) {
	for _, s := range []string{"192.168.1.1", "0.0.0.0", "255.255.255.255", "8.8.8.8"} {
		if !isIPv4(s) {
			t.Errorf("isIPv4(%q) = false", s)
		}
	}
	for _, s := range []string{"", "1.2.3", "1.2.3.4.5", "256.1.1.1", "a.b.c.d", "::1", "1.2.3.-1"} {
		if isIPv4(s) {
			t.Errorf("isIPv4(%q) = true", s)
		}
	}
}
