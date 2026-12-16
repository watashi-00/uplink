package check

import (
	"context"
	"testing"
	"time"
)

func TestRunIPv6SkipsWhenDefaultRouteHasNoIPv6(t *testing.T) {
	// Link discovery ran (Interface is set) and found no global IPv6 on the
	// default-route interface. runIPv6 must not fall back to scanning every
	// interface, because WSL/Hyper-V/VPN adapters would produce a false pass.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res := runIPv6(ctx, Options{Interface: "Ethernet", Timeout: 200 * time.Millisecond}, 10, func(Event) {})
	if res.ID != CheckIPv6 {
		t.Errorf("id = %q, want %q", res.ID, CheckIPv6)
	}
	if res.Status != StatusSkip {
		t.Errorf("status = %q, want skip (message: %s)", res.Status, res.Message)
	}
	if len(res.Samples) != 0 {
		t.Errorf("unexpected samples on skip: %v", res.Samples)
	}
}
