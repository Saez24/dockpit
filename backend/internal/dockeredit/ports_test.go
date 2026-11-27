package dockeredit

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

func TestParseReservedPorts(t *testing.T) {
	tests := []struct {
		in   string
		want []PortKey
		ok   bool
	}{
		{"", nil, false}, // missing flag: edit module off (G11)
		{"8443/udp", []PortKey{{22, "tcp"}, {8443, "udp"}}, true},
		{"8443/tcp", []PortKey{{22, "tcp"}, {8443, "tcp"}}, true},
		{"22/tcp,8443/tcp,53/udp", []PortKey{{22, "tcp"}, {8443, "tcp"}, {53, "udp"}}, true},
		{"8443", nil, false},
		{"0/tcp", nil, false},
		{"65536/tcp", nil, false},
		{"80/icmp", nil, false},
		{"80/tcp,", nil, false},
		{" 80/tcp", nil, false},
		{strings.Repeat("1/tcp,", 32) + "1/tcp", nil, false},
	}
	for _, tc := range tests {
		got, err := ParseReservedPorts(tc.in)
		if (err == nil) != tc.ok {
			t.Errorf("ParseReservedPorts(%q) err = %v, want ok=%v", tc.in, err, tc.ok)
			continue
		}
		if err != nil {
			if !errors.Is(err, ErrReservedPorts) {
				t.Errorf("ParseReservedPorts(%q) err = %v, want ErrReservedPorts", tc.in, err)
			}
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("ParseReservedPorts(%q) = %v, want %v", tc.in, got, tc.want)
		}
		for _, k := range tc.want {
			if !got.Has(k) {
				t.Errorf("ParseReservedPorts(%q) lacks %v", tc.in, k)
			}
		}
	}
}

const procTCP = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0CEA 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1 0000000000000000 100 0 0 10 0
   1: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 2 1 0000000000000000 100 0 0 10 0
   2: 0100007F:1F90 0100007F:A1B2 01 00000000:00000000 00:00000000 00000000  1000        0 3 1 0000000000000000 20 4 30 10 -1
`

const procUDP = `   sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops
  1: 00000000:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 4 2 0000000000000000 0
`

func TestParseProcNet(t *testing.T) {
	got, err := ParseProcNet(strings.NewReader(procTCP), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != 3306 || got[1] != 22 {
		t.Errorf("ParseProcNet(tcp) = %v, want [3306 22] (8080 is ESTABLISHED)", got)
	}
	got, err = ParseProcNet(strings.NewReader(procUDP), true)
	if err != nil || len(got) != 1 || got[0] != 53 {
		t.Errorf("ParseProcNet(udp) = %v, %v, want [53]", got, err)
	}
	if _, err := ParseProcNet(strings.NewReader("hdr\n0: zz 00 0A\n"), false); !errors.Is(err, ErrProcNet) {
		t.Errorf("ParseProcNet(garbage) err = %v, want ErrProcNet", err)
	}
	big := "hdr\n" + strings.Repeat("   0: 0100007F:0CEA 00000000:0000 0A x\n", maxProcNetSize/30)
	if _, err := ParseProcNet(strings.NewReader(big), false); !errors.Is(err, ErrProcNet) {
		t.Errorf("ParseProcNet(> 8 MiB) err = %v, want ErrProcNet", err)
	}
}

func TestReadHostPorts(t *testing.T) {
	fsys := fstest.MapFS{
		"net/tcp": {Data: []byte(procTCP)},
		"net/udp": {Data: []byte(procUDP)},
		// tcp6/udp6 missing: IPv6 disabled
	}
	set, err := ReadHostPorts(fsys)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []PortKey{{3306, "tcp"}, {22, "tcp"}, {53, "udp"}} {
		if !set.Has(k) {
			t.Errorf("ReadHostPorts lacks %v", k)
		}
	}
	if set.Has(PortKey{8080, "tcp"}) || set.Has(PortKey{53, "tcp"}) {
		t.Errorf("ReadHostPorts = %v, has unexpected ports", set)
	}
	if _, err := ReadHostPorts(fstest.MapFS{"net/udp": {Data: []byte(procUDP)}}); err == nil {
		t.Error("ReadHostPorts without net/tcp succeeded, want fail closed")
	}
}

func TestCheckPorts(t *testing.T) {
	occ := Occupancy{
		Host:       PortSet{{8096, "tcp"}: {}, {3306, "tcp"}: {}, {8443, "tcp"}: {}},
		Containers: PortSet{{9000, "tcp"}: {}},
		Own:        PortSet{{8096, "tcp"}: {}, {8443, "tcp"}: {}},
		Reserved:   PortSet{{22, "tcp"}: {}, {8443, "tcp"}: {}},
	}
	tests := []struct {
		name string
		port Port
		busy bool
	}{
		{"own port exempt", Port{8096, "tcp", "", 8096}, false},
		{"host listener", Port{3306, "tcp", "127.0.0.1", 3306}, true},
		{"other container", Port{9000, "tcp", "", 9000}, true},
		{"ssh reserved", Port{22, "tcp", "", 22}, true},
		{"reserved beats own", Port{443, "tcp", "", 8443}, true},
		{"udp differs", Port{3306, "udp", "", 3306}, false},
		{"random port", Port{3306, "tcp", "", 0}, false},
		{"free", Port{80, "tcp", "", 8080}, false},
	}
	for _, tc := range tests {
		got := CheckPorts([]Port{tc.port}, occ)
		if (len(got) > 0) != tc.busy {
			t.Errorf("%s: CheckPorts(%v) = %v, want busy=%v", tc.name, tc.port, got, tc.busy)
		}
	}
}

func FuzzProcNet(f *testing.F) {
	f.Add(procTCP, false)
	f.Add(procUDP, true)
	f.Add("hdr\n0: 0:FFFF 0:0 0A\n", false)
	f.Fuzz(func(t *testing.T, data string, udp bool) {
		ports, err := ParseProcNet(strings.NewReader(data), udp)
		if err != nil {
			return
		}
		for _, p := range ports {
			if p == 0 {
				t.Fatalf("ParseProcNet returned port 0")
			}
		}
	})
}
