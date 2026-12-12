package check

import "testing"

func TestParseTrace(t *testing.T) {
	body := "fl=123\nh=www.cloudflare.com\nip=203.0.113.7\nts=1\nloc=BR\ncolo=GRU\n"
	trace := parseTrace(body)
	if trace["ip"] != "203.0.113.7" || trace["loc"] != "BR" || trace["colo"] != "GRU" {
		t.Fatalf("unexpected trace: %#v", trace)
	}
	if got := parseTrace("garbage\nnoequals\n"); len(got) != 0 {
		t.Fatalf("expected empty map, got %#v", got)
	}
}

func TestClassifyPortal(t *testing.T) {
	cases := []struct {
		code        int
		contentType string
		bodyLen     int
		portal      bool
		ok          bool
	}{
		{204, "", 0, false, true},
		{302, "text/html", 0, true, false},
		{200, "text/html; charset=utf-8", 800, true, false},
		{200, "text/plain", 0, false, true},
		{500, "", 0, false, false},
	}
	for _, c := range cases {
		portal, ok := classifyPortal(c.code, c.contentType, c.bodyLen)
		if portal != c.portal || ok != c.ok {
			t.Fatalf("classifyPortal(%d, %q, %d) = (%v, %v), want (%v, %v)",
				c.code, c.contentType, c.bodyLen, portal, ok, c.portal, c.ok)
		}
	}
}

func TestResolverLabels(t *testing.T) {
	if resolverLabel("1.1.1.1") != "Cloudflare" {
		t.Fatal("expected Cloudflare label")
	}
	if resolverLabel("system") != "System" {
		t.Fatal("expected System label")
	}
	if resolverLabel("203.0.113.1") != "203.0.113.1" {
		t.Fatal("unknown resolver should keep its address")
	}
}
