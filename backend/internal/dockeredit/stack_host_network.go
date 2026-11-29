package dockeredit

import (
	"crypto/sha256"
	"fmt"
	"net/netip"
	"slices"
)

// stackHostPrefix records the flags that affect planning after a host
// address or route has been decoded.
type stackHostPrefix struct {
	prefix       netip.Prefix
	route        bool
	temporary    bool
	cloned       bool
	multicast    bool
	dockerBridge bool
	rejectRoute  bool // Blackhole, unreachable, or prohibit.
	localRoute   bool
}

type stackHostNetworks struct {
	prefixes []netip.Prefix
	hash     [sha256.Size]byte
}

var stackHostIgnoredPrefixes = [...]netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("ff00::/8"),
}

// buildStackHostNetworks builds the overlap set and hostNetHash from a
// complete address and route dump. Invalid prefixes invalidate the dump.
func buildStackHostNetworks(records []stackHostPrefix) (stackHostNetworks, error) {
	var result stackHostNetworks
	var stable []netip.Prefix
	temporary := make(map[netip.Addr]bool)
	for _, record := range records {
		if !record.route && record.temporary && record.prefix.Addr().Is6() {
			temporary[record.prefix.Addr()] = true
		}
	}
	for _, record := range records {
		p := record.prefix
		if !p.IsValid() || p.Addr().Is4In6() || (!record.route && p.Bits() == 0) {
			return stackHostNetworks{}, editErr(ErrCodeStackUnsupported, nil)
		}
		p = p.Masked()
		ignored := !record.route && p.Addr().Is6() && record.temporary
		if record.route {
			ignored = p.Bits() == 0 || record.cloned || record.multicast || record.dockerBridge ||
				(record.localRoute && p.Bits() == 128 && temporary[p.Addr()])
		}
		for _, excluded := range stackHostIgnoredPrefixes {
			ignored = ignored || (p.Bits() >= excluded.Bits() && excluded.Contains(p.Addr()))
		}
		if !ignored {
			stable = append(stable, p)
		}
		if !ignored || record.route && record.rejectRoute {
			result.prefixes = append(result.prefixes, p)
		}
	}
	sortPrefixes := func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	}
	slices.SortFunc(stable, sortPrefixes)
	h := sha256.New()
	for _, prefix := range slices.Compact(stable) {
		fmt.Fprintln(h, prefix)
	}
	copy(result.hash[:], h.Sum(nil))
	return result, nil
}

func (h stackHostNetworks) overlaps(subnet netip.Prefix) bool {
	return slices.ContainsFunc(h.prefixes, subnet.Overlaps)
}
