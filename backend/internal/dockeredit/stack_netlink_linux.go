//go:build linux

package dockeredit

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"syscall"
	"time"
)

const (
	stackDumpInterrupted = 0x10 // NLM_F_DUMP_INTR
	stackAddressFlags    = 8    // IFA_FLAGS
	maxStackNetlinkDump  = 8 << 20
)

// stackNetworks reads all IPv4 and IPv6 address and route tables. The caller
// supplies only bridge indices already covered by Docker IPAM inspection.
func (h *LinuxHost) stackNetworks(ctx context.Context, dockerBridges map[uint32][]netip.Prefix) (stackHostNetworks, error) {
	var records []stackHostPrefix
	for _, request := range []uint16{syscall.RTM_GETADDR, syscall.RTM_GETROUTE} {
		err := dumpStackNetlink(ctx, request, func(msg syscall.NetlinkMessage) error {
			record, ok, err := decodeStackNetlink(msg, dockerBridges)
			if ok {
				records = append(records, record)
			}
			return err
		})
		if err != nil {
			return stackHostNetworks{}, editErr(ErrCodeStackUnsupported, err)
		}
	}
	return buildStackHostNetworks(records)
}

func dumpStackNetlink(ctx context.Context, request uint16, visit func(syscall.NetlinkMessage) error) error {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	kernel := &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}
	if err := syscall.Bind(fd, kernel); err != nil {
		return err
	}
	local, err := syscall.Getsockname(fd)
	if err != nil {
		return err
	}
	pid, ok := local.(*syscall.SockaddrNetlink)
	if !ok {
		return syscall.EINVAL
	}
	order := binary.NativeEndian
	// nlmsghdr and rtgenmsg with AF_UNSPEC, matching both address families.
	var req [syscall.NLMSG_HDRLEN + 1]byte
	order.PutUint32(req[:4], uint32(len(req)))
	order.PutUint16(req[4:6], request)
	order.PutUint16(req[6:8], syscall.NLM_F_REQUEST|syscall.NLM_F_DUMP)
	order.PutUint32(req[8:12], 1)
	if err := syscall.Sendto(fd, req[:], syscall.MSG_DONTWAIT, kernel); err != nil {
		return err
	}
	buffer := make([]byte, 64<<10)
	size := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		wait := time.Second
		if deadline, ok := ctx.Deadline(); ok {
			wait = min(wait, time.Until(deadline))
			if wait <= 0 {
				return context.DeadlineExceeded
			}
		}
		timeout := syscall.NsecToTimeval(wait.Nanoseconds())
		if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &timeout); err != nil {
			return err
		}
		n, _, flags, sender, err := syscall.Recvmsg(fd, buffer, nil, 0)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		size += n
		source, kernelSender := sender.(*syscall.SockaddrNetlink)
		if !kernelSender || source.Pid != 0 || n < syscall.NLMSG_HDRLEN || flags&syscall.MSG_TRUNC != 0 || size > maxStackNetlinkDump {
			return syscall.EINVAL
		}
		msgs, err := syscall.ParseNetlinkMessage(buffer[:n])
		if err != nil {
			return err
		}
		for _, msg := range msgs {
			if msg.Header.Seq != 1 || msg.Header.Pid != pid.Pid || msg.Header.Flags&stackDumpInterrupted != 0 {
				return syscall.EINVAL
			}
			switch msg.Header.Type {
			case syscall.NLMSG_DONE:
				if len(msg.Data) < 4 || order.Uint32(msg.Data[:4]) != 0 {
					return syscall.EINVAL
				}
				return ctx.Err()
			case syscall.NLMSG_ERROR, syscall.NLMSG_OVERRUN:
				return syscall.EINVAL
			}
			if err := visit(msg); err != nil {
				return err
			}
		}
	}
}

func decodeStackNetlink(msg syscall.NetlinkMessage, dockerBridges map[uint32][]netip.Prefix) (stackHostPrefix, bool, error) {
	var record stackHostPrefix
	switch msg.Header.Type {
	case syscall.RTM_NEWADDR:
		if len(msg.Data) < syscall.SizeofIfAddrmsg {
			return record, false, syscall.EINVAL
		}
	case syscall.RTM_NEWROUTE:
		if len(msg.Data) < syscall.SizeofRtMsg {
			return record, false, syscall.EINVAL
		}
		record.route = true
	default:
		return record, false, syscall.EINVAL
	}
	var addr netip.Addr
	switch msg.Data[0] {
	case syscall.AF_INET:
		addr = netip.IPv4Unspecified()
	case syscall.AF_INET6:
		addr = netip.IPv6Unspecified()
	default:
		return record, false, nil
	}
	attrs, err := syscall.ParseNetlinkRouteAttr(&msg)
	if err != nil {
		return record, false, err
	}
	order := binary.NativeEndian
	var address, local []byte
	var outputIndex uint32
	if record.route {
		switch msg.Data[7] {
		case syscall.RTN_BLACKHOLE, syscall.RTN_UNREACHABLE, syscall.RTN_PROHIBIT:
			record.rejectRoute = true
		case syscall.RTN_MULTICAST:
			record.multicast = true
		case syscall.RTN_LOCAL:
			record.localRoute = true
		}
		record.cloned = order.Uint32(msg.Data[8:12])&syscall.RTM_F_CLONED != 0
		for _, a := range attrs {
			switch a.Attr.Type {
			case syscall.RTA_DST:
				address = a.Value
			case syscall.RTA_OIF:
				if len(a.Value) != 4 {
					return record, false, syscall.EINVAL
				}
				outputIndex = order.Uint32(a.Value)
			}
		}
	} else {
		flags := uint32(msg.Data[2])
		for _, a := range attrs {
			switch a.Attr.Type {
			case syscall.IFA_ADDRESS:
				address = a.Value
			case syscall.IFA_LOCAL:
				local = a.Value
			case stackAddressFlags:
				if len(a.Value) != 4 {
					return record, false, syscall.EINVAL
				}
				flags = order.Uint32(a.Value)
			}
		}
		if local != nil {
			address = local
		}
		record.temporary = flags&1 != 0
	}
	bits := int(msg.Data[1])
	if address != nil {
		parsed, ok := netip.AddrFromSlice(address)
		if !ok || parsed.BitLen() != addr.BitLen() {
			return record, false, syscall.EINVAL
		}
		addr = parsed
	} else if !record.route || bits != 0 {
		return record, false, syscall.EINVAL
	}
	record.prefix = netip.PrefixFrom(addr, bits)
	if !record.prefix.IsValid() {
		return record, false, syscall.EINVAL
	}
	if record.route && outputIndex != 0 {
		record.dockerBridge = slices.ContainsFunc(dockerBridges[outputIndex], func(pool netip.Prefix) bool {
			return pool.IsValid() && pool.Bits() <= bits && pool.Contains(addr)
		})
	}
	return record, true, nil
}

// stackNetworksByBridge resolves Docker bridge interface names to indices and
// reads the host networks. A bridge without interface (no container attached
// yet or a stale name) simply has no routes to exclude.
func (h *LinuxHost) stackNetworksByBridge(ctx context.Context, bridges map[string][]netip.Prefix) (stackHostNetworks, error) {
	indices := make(map[uint32][]netip.Prefix, len(bridges))
	for name, pools := range bridges {
		iface, err := net.InterfaceByName(name)
		if err != nil || iface.Index <= 0 {
			continue
		}
		indices[uint32(iface.Index)] = append(indices[uint32(iface.Index)], pools...)
	}
	return h.stackNetworks(ctx, indices)
}
