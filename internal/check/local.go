package check

import (
	"context"
	"fmt"
	"net"
	"time"
)

// linkInfo is the local view of the path to the internet.
type linkInfo struct {
	Interface     string
	LocalIP       string
	Gateway       string
	DefaultRoutes int
	MTU           int
	IPv6          []string
	WiFi          *WiFiInfo
}

// discoverLink finds the interface that carries the default route, its address,
// the default gateway, global IPv6 addresses on that same interface and, when
// the path is wireless, the Wi-Fi link details.
func discoverLink() linkInfo {
	var info linkInfo

	if conn, err := net.Dial("udp4", "1.1.1.1:53"); err == nil {
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil {
			info.LocalIP = addr.IP.String()
		}
		_ = conn.Close()
	}

	routes := defaultRoutes()
	if len(routes) > 0 {
		info.Gateway = routes[0].Gateway
		info.DefaultRoutes = len(routes)
	}

	ifaces, err := net.Interfaces()
	if err != nil {
		return info
	}

	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		matched := false
		var v6 []string
		for _, a := range addrs {
			ip, _, err := net.ParseCIDR(a.String())
			if err != nil {
				continue
			}
			if ip.To4() != nil && ip.String() == info.LocalIP {
				matched = true
			}
			if ip.To4() == nil && isGlobalIPv6(ip.String()) {
				v6 = append(v6, ip.String())
			}
		}
		if matched {
			info.Interface = iface.Name
			info.MTU = iface.MTU
			// Only IPv6 addresses on the interface that carries the default
			// IPv4 route count. WSL, Hyper-V and VPN adapters otherwise create
			// false positives.
			info.IPv6 = v6
		}
	}

	if info.Interface != "" {
		if wifi, ok := detectWiFi(info.Interface); ok {
			info.WiFi = wifi
		}
	}
	return info
}

// runLink reports the local link. It is informational and has no weight.
func runLink(ctx context.Context, _ Options, emit func(Event)) (Result, linkInfo) {
	started := time.Now()
	emit(Event{Type: EventProgress, ID: CheckLink, Progress: 0.2, Note: "Inspecting interfaces"})

	info := discoverLink()
	emit(Event{Type: EventProgress, ID: CheckLink, Progress: 0.8, Note: "Reading gateway"})

	res := buildLinkResult(info)
	res.Duration = time.Since(started)
	return res, info
}

// buildLinkResult turns discovered link facts into a check result.
func buildLinkResult(info linkInfo) Result {
	res := Result{
		ID:       CheckLink,
		Title:    "Local link",
		Category: "Link",
		Status:   StatusPass,
		Score:    100,
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Interface", Value: fallback(info.Interface, "unknown")},
		Metric{Label: "Local address", Value: fallback(info.LocalIP, "none")},
		Metric{Label: "Gateway", Value: fallback(info.Gateway, "not detected")},
	)
	if info.DefaultRoutes > 1 {
		res.Metrics = append(res.Metrics, Metric{
			Label: "Default routes",
			Value: fmt.Sprintf("%d · using %s", info.DefaultRoutes, info.Gateway),
			Hint:  "lowest metric wins; VPNs, Hyper-V and ICS can add extra routes",
		})
	}
	if info.MTU > 0 {
		res.Metrics = append(res.Metrics, Metric{Label: "MTU", Value: fmt.Sprintf("%d bytes", info.MTU)})
	}
	v6 := "not available"
	if len(info.IPv6) > 0 {
		v6 = fmt.Sprintf("%d global address(es)", len(info.IPv6))
	}
	res.Metrics = append(res.Metrics, Metric{Label: "IPv6", Value: v6})

	switch {
	case info.LocalIP == "":
		res.Status = StatusFail
		res.Score = 0
		res.Message = "No outbound IPv4 address — this device is offline."
		res.Issues = append(res.Issues, Issue{
			Check: CheckLink, Severity: StatusFail,
			Message: "The device has no usable local IPv4 address.",
			Hint:    "Connect to Wi-Fi or Ethernet and make sure the adapter is enabled.",
		})
	case info.Gateway == "":
		res.Status = StatusWarn
		res.Score = 60
		res.Message = "Local address found, but no default gateway was detected."
		res.Issues = append(res.Issues, Issue{
			Check: CheckLink, Severity: StatusWarn,
			Message: "Could not detect the IPv4 default gateway.",
			Hint:    "Internet access may still work; other checks will confirm the path.",
		})
	default:
		res.Message = fmt.Sprintf("%s · %s · gateway %s", info.Interface, info.LocalIP, info.Gateway)
	}

	if info.DefaultRoutes > 1 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckLink, Severity: StatusWarn,
			Message: fmt.Sprintf("%d IPv4 default routes are configured; using %s.", info.DefaultRoutes, info.Gateway),
			Hint:    "This is normal with a VPN or virtual adapters, but it can send probes through the wrong path.",
		})
	}

	return res
}

func fallback(v, alt string) string {
	if v == "" {
		return alt
	}
	return v
}
