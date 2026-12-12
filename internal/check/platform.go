package check

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var ipv4Pattern = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

func commandOutput(timeout time.Duration, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// gateway returns the IPv4 default gateway, best effort and locale tolerant.
func gateway() string {
	switch runtime.GOOS {
	case "windows":
		out := commandOutput(2*time.Second, "route", "print", "-4", "0.0.0.0")
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && fields[0] == "0.0.0.0" && fields[1] == "0.0.0.0" && isIPv4(fields[2]) {
				return fields[2]
			}
		}
	case "darwin":
		out := commandOutput(2*time.Second, "route", "-n", "get", "default")
		for _, line := range strings.Split(out, "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "gateway" {
				if isIPv4(strings.TrimSpace(v)) {
					return strings.TrimSpace(v)
				}
			}
		}
	default:
		out := commandOutput(2*time.Second, "ip", "route", "show", "default")
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			for i := 0; i+1 < len(fields); i++ {
				if fields[i] == "via" && isIPv4(fields[i+1]) {
					return fields[i+1]
				}
			}
		}
	}
	return ""
}

// systemResolvers lists the DNS servers currently configured, best effort.
func systemResolvers() []string {
	var found []string
	add := func(s string) {
		if !isIPv4(s) {
			return
		}
		for _, existing := range found {
			if existing == s {
				return
			}
		}
		found = append(found, s)
	}

	switch runtime.GOOS {
	case "windows":
		out := commandOutput(2*time.Second, "netsh", "interface", "ip", "show", "dns")
		for _, m := range ipv4Pattern.FindAllString(out, -1) {
			add(m)
		}
	case "darwin":
		out := commandOutput(2*time.Second, "scutil", "--dns")
		for _, line := range strings.Split(out, "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "nameserver[0]" {
				add(strings.TrimSpace(v))
			}
		}
	default:
		data, err := os.ReadFile("/etc/resolv.conf")
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && fields[0] == "nameserver" {
					add(fields[1])
				}
			}
		}
	}
	return found
}

func isIPv4(s string) bool {
	if s == "" || strings.Contains(s, ":") {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 {
			return false
		}
		n := 0
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
			n = n*10 + int(r-'0')
		}
		if n > 255 {
			return false
		}
	}
	return true
}

// isGlobalIPv6 reports whether addr is a routable, non-link-local IPv6 address.
func isGlobalIPv6(addr string) bool {
	addr = strings.Split(addr, "%")[0]
	if strings.Contains(addr, ".") || !strings.Contains(addr, ":") {
		return false
	}
	lower := strings.ToLower(addr)
	if strings.HasPrefix(lower, "fe80") || strings.HasPrefix(lower, "fc") || strings.HasPrefix(lower, "fd") {
		return false
	}
	return lower != "::1" && lower != "::"
}
