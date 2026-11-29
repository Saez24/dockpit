package dockeredit

import (
	"errors"
	"net/netip"
	"testing"
)

func TestStackHostNetworks(t *testing.T) {
	prefix := netip.MustParsePrefix
	address := stackHostPrefix{prefix: prefix("192.168.178.20/24")}
	route := stackHostPrefix{prefix: prefix("10.8.0.0/16"), route: true, rejectRoute: true}
	secondary := stackHostPrefix{prefix: prefix("192.168.179.8/24"), temporary: true}
	bridgeAddress := stackHostPrefix{prefix: prefix("172.24.0.1/16"), dockerBridge: true}
	snapshot, err := buildStackHostNetworks([]stackHostPrefix{address, route, secondary, bridgeAddress})
	if err != nil {
		t.Fatal(err)
	}
	noisy, err := buildStackHostNetworks([]stackHostPrefix{
		route,
		{prefix: prefix("fd00:1::1234/64"), temporary: true},
		{prefix: prefix("fd00:1::1234/128"), route: true, localRoute: true},
		{prefix: prefix("10.9.0.0/16"), route: true, cloned: true},
		{prefix: prefix("10.10.0.0/16"), route: true, dockerBridge: true},
		{prefix: prefix("0.0.0.0/0"), route: true},
		{prefix: prefix("ff02::/16"), route: true},
		{prefix: prefix("169.254.2.1/16")},
		{prefix: prefix("192.168.178.99/24")},
		address,
		secondary,
		bridgeAddress,
		{prefix: prefix("10.11.0.0/16"), route: true, cloned: true, rejectRoute: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if noisy.hash != snapshot.hash {
		t.Errorf("filtered and reordered dump changed the hash")
	}
	for _, tt := range []struct {
		subnet string
		want   bool
	}{
		{"192.168.178.0/25", true},
		{"10.8.1.0/24", true},
		{"10.11.1.0/24", true},
		{"10.9.1.0/24", false},
		{"10.10.1.0/24", false},
		{"fd00:1::/64", false},
		{"192.168.179.0/24", true},
		{"172.24.1.0/24", true},
	} {
		if got := noisy.overlaps(prefix(tt.subnet)); got != tt.want {
			t.Errorf("overlaps(%s) = %t, want %t", tt.subnet, got, tt.want)
		}
	}
	blocked, err := buildStackHostNetworks([]stackHostPrefix{
		{prefix: prefix("0.0.0.0/0"), route: true, rejectRoute: true},
	})
	if err != nil || !blocked.overlaps(prefix("10.12.0.0/16")) {
		t.Errorf("reject default did not block IPv4 subnet: %v", err)
	}
	_, err = buildStackHostNetworks([]stackHostPrefix{{}})
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != ErrCodeStackUnsupported {
		t.Errorf("invalid dump error = %v, want stack_unsupported", err)
	}
}
