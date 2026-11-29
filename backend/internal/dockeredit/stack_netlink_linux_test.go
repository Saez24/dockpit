//go:build linux

package dockeredit

import (
	"encoding/binary"
	"net/netip"
	"syscall"
	"testing"
)

func TestDecodeStackNetlink(t *testing.T) {
	attr := func(kind uint16, value []byte) []byte {
		n := syscall.SizeofRtAttr + len(value)
		data := make([]byte, (n+3)&^3)
		binary.NativeEndian.PutUint16(data[:2], uint16(n))
		binary.NativeEndian.PutUint16(data[2:4], kind)
		copy(data[4:], value)
		return data
	}
	address := []byte{syscall.AF_INET, 24, 0, 0, 7, 0, 0, 0}
	address = append(address, attr(syscall.IFA_ADDRESS, []byte{192, 168, 1, 20})...)
	address = append(address, attr(syscall.IFA_LOCAL, []byte{192, 168, 1, 21})...)
	address = append(address, attr(stackAddressFlags, binary.NativeEndian.AppendUint32(nil, 1))...)
	route := []byte{syscall.AF_INET, 16, 0, 0, 45, 0, 0, syscall.RTN_BLACKHOLE, 0, 0, 0, 0}
	route = append(route, attr(syscall.RTA_DST, []byte{10, 8, 0, 0})...)
	route = append(route, attr(syscall.RTA_OIF, binary.NativeEndian.AppendUint32(nil, 9))...)
	for _, tt := range []struct {
		name string
		kind uint16
		data []byte
		want stackHostPrefix
	}{
		{"local address", syscall.RTM_NEWADDR, address, stackHostPrefix{
			prefix: netip.MustParsePrefix("192.168.1.21/24"), temporary: true,
		}},
		{"blackhole in custom table", syscall.RTM_NEWROUTE, route, stackHostPrefix{
			prefix: netip.MustParsePrefix("10.8.0.0/16"), route: true, rejectRoute: true,
		}},
		{"missing destination", syscall.RTM_NEWROUTE, route[:syscall.SizeofRtMsg], stackHostPrefix{}},
		{"truncated address header", syscall.RTM_NEWADDR, address[:3], stackHostPrefix{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			msg := syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: tt.kind}, Data: tt.data}
			record, ok, err := decodeStackNetlink(msg, map[uint32][]netip.Prefix{9: {netip.MustParsePrefix("10.9.0.0/16")}})
			if tt.want == (stackHostPrefix{}) {
				if err == nil || ok {
					t.Fatalf("malformed record accepted: %+v", record)
				}
			} else if err != nil || !ok || record != tt.want {
				t.Fatalf("record = (%+v, %t, %v), want %+v", record, ok, err, tt.want)
			}
		})
	}
}
