// Package reqinfo carries per-request metadata (request ID, resolved client IP)
// through the request context and adds the request ID to every slog record
// that is logged with that context.
package reqinfo

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Header carries the request ID between dockpitd and its helper.
const Header = "X-Request-ID"

type ctxKey struct{}

type info struct {
	id string
	ip netip.Addr
}

// NewID returns a random, unguessable request ID.
func NewID() string { return rand.Text() }

// With returns a copy of ctx carrying the request ID and client IP.
func With(ctx context.Context, id string, ip netip.Addr) context.Context {
	return context.WithValue(ctx, ctxKey{}, info{id: id, ip: ip})
}

// ID returns the request ID stored in ctx, or "".
func ID(ctx context.Context) string {
	i, _ := ctx.Value(ctxKey{}).(info)
	return i.id
}

// ForwardID attaches the server-assigned request ID to an internal request.
func ForwardID(r *http.Request) {
	if id := ID(r.Context()); id != "" {
		r.Header.Set(Header, id)
	}
}

// FromHelperHeader accepts one bounded base32 ID from the authenticated peer.
func FromHelperHeader(h http.Header) string {
	values := h.Values(Header)
	if len(values) != 1 || len(values[0]) < 26 || len(values[0]) > 64 {
		return NewID()
	}
	for _, c := range values[0] {
		if !(c >= 'A' && c <= 'Z' || c >= '2' && c <= '7') {
			return NewID()
		}
	}
	return values[0]
}

// ClientIP returns the client address of r: the value resolved by the request
// middleware if present, otherwise the TCP peer address.
func ClientIP(r *http.Request) netip.Addr {
	if i, ok := r.Context().Value(ctxKey{}).(info); ok && i.ip.IsValid() {
		return i.ip
	}
	return peer(r)
}

func peer(r *http.Request) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// Proxies is the set of reverse proxies whose X-Forwarded-For header is trusted.
// The zero value trusts nobody.
type Proxies struct{ prefixes []netip.Prefix }

// ParseProxies parses a comma-separated list of IP addresses or CIDR prefixes.
// An empty string yields an empty (trust nobody) set.
func ParseProxies(list string) (Proxies, error) {
	var p Proxies
	for f := range strings.SplitSeq(list, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.Contains(f, "/") {
			pfx, err := netip.ParsePrefix(f)
			if err != nil {
				return Proxies{}, fmt.Errorf("trusted proxy %q: %w", f, err)
			}
			p.prefixes = append(p.prefixes, pfx.Masked())
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil {
			return Proxies{}, fmt.Errorf("trusted proxy %q: %w", f, err)
		}
		a = a.Unmap()
		p.prefixes = append(p.prefixes, netip.PrefixFrom(a, a.BitLen()))
	}
	return p, nil
}

func (p Proxies) trusted(a netip.Addr) bool {
	for _, pfx := range p.prefixes {
		if pfx.Contains(a) {
			return true
		}
	}
	return false
}

// Resolve returns the client address of r. X-Forwarded-For is only honoured when
// the TCP peer is a trusted proxy; the list is then walked from the right and the
// first address that is not itself a trusted proxy is returned.
func (p Proxies) Resolve(r *http.Request) netip.Addr {
	ip := peer(r)
	if len(p.prefixes) == 0 || !ip.IsValid() || !p.trusted(ip) {
		return ip
	}
	hops := r.Header.Values("X-Forwarded-For")
	var all []string
	for _, h := range hops {
		all = append(all, strings.Split(h, ",")...)
	}
	for i := len(all) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(all[i]))
		if err != nil {
			return ip // malformed chain: fall back to the proxy itself
		}
		a = a.Unmap()
		if !p.trusted(a) {
			return a
		}
		ip = a
	}
	return ip
}

// LimitKey maps an address to the unit used for rate limiting: the address itself
// for IPv4 and the /64 prefix for IPv6 (one host usually owns a whole /64).
func LimitKey(a netip.Addr) string {
	if !a.IsValid() {
		return "unknown"
	}
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

// Handler is a slog.Handler that adds the request ID found in the record's context.
type Handler struct{ slog.Handler }

// Handle implements slog.Handler.
func (h Handler) Handle(ctx context.Context, r slog.Record) error {
	if id := ID(ctx); id != "" {
		r.AddAttrs(slog.String("request_id", id))
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs implements slog.Handler.
func (h Handler) WithAttrs(as []slog.Attr) slog.Handler { return Handler{h.Handler.WithAttrs(as)} }

// WithGroup implements slog.Handler.
func (h Handler) WithGroup(name string) slog.Handler { return Handler{h.Handler.WithGroup(name)} }

// IsLoopback reports whether the listen address addr is a loopback address.
func IsLoopback(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.Unmap().IsLoopback()
}
