package dockeredit

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
)

// PortSet is a set of host ports compared by number and protocol only.
type PortSet map[PortKey]struct{}

// Has reports whether k is in the set.
func (s PortSet) Has(k PortKey) bool { _, ok := s[k]; return ok }

// Add inserts k.
func (s PortSet) Add(k PortKey) { s[k] = struct{}{} }

var reReservedPorts = regexp.MustCompile(`^[0-9]{1,5}/(tcp|udp|sctp)(,[0-9]{1,5}/(tcp|udp|sctp)){0,31}$`)

// ErrReservedPorts reports an invalid -reserved-ports value; the edit module
// stays off (C1).
var ErrReservedPorts = errors.New("invalid -reserved-ports")

// ParseReservedPorts parses the helper flag -reserved-ports (C1), e.g.
// "22/tcp,8443/tcp". 22/tcp is always added. An empty or missing value is an
// error: without the dockpitd ports the edit module stays off.
func ParseReservedPorts(s string) (PortSet, error) {
	set := PortSet{{22, "tcp"}: {}}
	if !reReservedPorts.MatchString(s) {
		return nil, ErrReservedPorts
	}
	for item := range strings.SplitSeq(s, ",") {
		num, proto, _ := strings.Cut(item, "/")
		n, err := strconv.Atoi(num)
		if err != nil || n < 1 || n > 65535 {
			return nil, ErrReservedPorts
		}
		set.Add(PortKey{uint16(n), proto})
	}
	return set, nil
}

// maxProcNetSize bounds each /proc/net/{tcp,tcp6,udp,udp6} file.
const maxProcNetSize = 8 << 20

// ErrProcNet reports an unreadable or oversized /proc/net file (fail closed).
var ErrProcNet = errors.New("invalid /proc/net table")

// ParseProcNet returns the local ports from a /proc/net/{tcp,udp}[6] table.
// For TCP only sockets in state 0A (LISTEN) count; for UDP every socket with
// a bound local port counts.
func ParseProcNet(r io.Reader, udp bool) ([]uint16, error) {
	lr := &io.LimitedReader{R: r, N: maxProcNetSize + 1}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 0, 4096), 4096)
	var out []uint16
	first := true
	for sc.Scan() {
		if first { // header line
			first = false
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 4 {
			return nil, fmt.Errorf("%w: short line", ErrProcNet)
		}
		_, portHex, ok := strings.Cut(f[1], ":")
		if !ok || len(portHex) != 4 {
			return nil, fmt.Errorf("%w: local address", ErrProcNet)
		}
		port, err := strconv.ParseUint(portHex, 16, 16)
		if err != nil {
			return nil, fmt.Errorf("%w: local port", ErrProcNet)
		}
		if port == 0 || (!udp && f[3] != "0A") {
			continue
		}
		out = append(out, uint16(port))
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProcNet, err)
	}
	if lr.N <= 0 {
		return nil, fmt.Errorf("%w: file too large", ErrProcNet)
	}
	return out, nil
}

// ReadHostPorts reads net/tcp, net/tcp6, net/udp and net/udp6 (no SCTP, see
// CheckPorts) from procFS
// (os.DirFS("/proc") in the helper, which runs in the host network
// namespace). A missing *6 file (IPv6 disabled) is skipped; every other
// error fails closed.
func ReadHostPorts(procFS fs.FS) (PortSet, error) {
	set := PortSet{}
	for _, f := range []struct {
		name  string
		proto string
		v6    bool
	}{{"net/tcp", "tcp", false}, {"net/tcp6", "tcp", true}, {"net/udp", "udp", false}, {"net/udp6", "udp", true}} {
		fh, err := procFS.Open(f.name)
		if err != nil {
			if f.v6 && errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("%w: open %s: %w", ErrProcNet, f.name, err)
		}
		ports, err := ParseProcNet(fh, f.proto == "udp")
		fh.Close() // read-only
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.name, err)
		}
		for _, p := range ports {
			set.Add(PortKey{p, f.proto})
		}
	}
	return set, nil
}

// Occupancy describes which host ports are taken (M2).
type Occupancy struct {
	Host       PortSet // listening on the host (/proc/net)
	Containers PortSet // published by other running containers
	Own        PortSet // published by the container being replaced
	Reserved   PortSet // -reserved-ports, always includes 22/tcp
}

// CheckPorts returns port_in_use for every fixed host port of ports that is
// reserved, used by another container or listened on by the host. Ports the
// replaced container itself publishes are exempt from the host check, but
// never from the reserved list (C1).
//
// Limitation: SCTP host listeners are not detected, because /proc/net has no
// sctp table (it lives in /proc/net/sctp/eps only when the sctp module is
// loaded). SCTP ports are checked against reserved ports and other
// containers only; Docker itself fails the start if the port is taken.
func CheckPorts(ports []Port, occ Occupancy) []Violation {
	var out []Violation
	for _, p := range ports {
		if p.HostPort < 1 || p.HostPort > 65535 {
			continue
		}
		k := PortKey{uint16(p.HostPort), p.Protocol}
		inUse := occ.Reserved.Has(k) || occ.Containers.Has(k) || (occ.Host.Has(k) && !occ.Own.Has(k))
		if inUse {
			out = append(out, violation(CodePortInUse, fmt.Sprintf("ports[%d/%s]", p.ContainerPort, p.Protocol)))
		}
	}
	return out
}
