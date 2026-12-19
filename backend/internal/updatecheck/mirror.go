package updatecheck

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// insecureRegistry reports whether domain must not be queried: the registry
// itself is configured insecure (IP-12), or, for Docker Hub only, one of the
// mirrors is (CU-13). Host names are not resolved (spec §8.6).
func insecureRegistry(cfg RegistryConfig, domain string) bool {
	if ic, ok := cfg.IndexConfigs[domain]; ok && !ic.Secure {
		return true
	}
	if domain != dockeredit.DockerHub {
		return false
	}
	for _, m := range cfg.Mirrors {
		if insecureMirror(cfg, m) {
			return true
		}
	}
	return false
}

// insecureMirror judges one mirror URL; anything unclear is insecure.
func insecureMirror(cfg RegistryConfig, mirror string) bool {
	u, err := url.Parse(mirror)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return true
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for name, ic := range cfg.IndexConfigs {
		if !ic.Secure && (strings.EqualFold(name, u.Host) || strings.EqualFold(name, host)) {
			return true
		}
	}
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false // a host name, not resolved
	}
	addr = addr.WithZone("").Unmap()
	if addr.IsLoopback() || addr.IsUnspecified() {
		return true
	}
	for _, c := range cfg.InsecureRegistryCIDRs {
		prefix, err := netip.ParsePrefix(c)
		if err != nil || prefix.Contains(addr) {
			return true
		}
	}
	return false
}
