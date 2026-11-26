package reqinfo

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	tests := []struct {
		name    string
		trusted string
		remote  string
		xff     []string
		want    string
	}{
		{"no proxies ignores header", "", "203.0.113.7:1234", []string{"1.2.3.4"}, "203.0.113.7"},
		{"untrusted peer ignores header", "10.0.0.1", "203.0.113.7:1234", []string{"1.2.3.4"}, "203.0.113.7"},
		{"trusted peer uses last hop", "10.0.0.1", "10.0.0.1:1234", []string{"1.2.3.4, 198.51.100.9"}, "198.51.100.9"},
		{"skips trusted hops", "10.0.0.0/8", "10.0.0.1:1234", []string{"1.2.3.4, 198.51.100.9, 10.0.0.2"}, "198.51.100.9"},
		{"multiple header lines", "10.0.0.1", "10.0.0.1:1", []string{"1.2.3.4", "198.51.100.9"}, "198.51.100.9"},
		{"malformed chain falls back to proxy", "10.0.0.1", "10.0.0.1:1", []string{"evil"}, "10.0.0.1"},
		{"no header", "10.0.0.1", "10.0.0.1:1", nil, "10.0.0.1"},
		{"ipv4-mapped peer", "10.0.0.1", "[::ffff:10.0.0.1]:1", []string{"1.2.3.4"}, "1.2.3.4"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseProxies(tc.trusted)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := p.Resolve(r).String(); got != tc.want {
				t.Errorf("Resolve() = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestParseProxiesRejectsGarbage(t *testing.T) {
	for _, in := range []string{"x", "10.0.0.0/99", "1.2.3.4, nope"} {
		if _, err := ParseProxies(in); err == nil {
			t.Errorf("ParseProxies(%q) = nil error, want error", in)
		}
	}
}

func TestLimitKey(t *testing.T) {
	a := LimitKey(netip.MustParseAddr("2001:db8:1:2:aaaa::1"))
	b := LimitKey(netip.MustParseAddr("2001:db8:1:2:bbbb::2"))
	if a != b || a != "2001:db8:1:2::/64" {
		t.Errorf("LimitKey IPv6 = %q, %q; want same /64", a, b)
	}
	if got := LimitKey(netip.MustParseAddr("192.0.2.1")); got != "192.0.2.1" {
		t.Errorf("LimitKey(192.0.2.1) = %q", got)
	}
}

func TestHandlerAddsRequestID(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(Handler{slog.NewJSONHandler(&buf, nil)}).With("svc", "x")
	ctx := With(context.Background(), "REQ123", netip.Addr{})
	log.InfoContext(ctx, "hello")
	if !strings.Contains(buf.String(), `"request_id":"REQ123"`) {
		t.Errorf("log line %s lacks request_id", buf.String())
	}
}

func TestIsLoopback(t *testing.T) {
	for in, want := range map[string]bool{
		"127.0.0.1:8080": true, "[::1]:80": true, "localhost:1": true,
		"0.0.0.0:80": false, ":80": false, "192.168.1.2:80": false,
	} {
		if got := IsLoopback(in); got != want {
			t.Errorf("IsLoopback(%q) = %v, want %v", in, got, want)
		}
	}
}
