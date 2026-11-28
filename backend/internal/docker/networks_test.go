package docker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

var (
	netID1 = strings.Repeat("1", 64)
	netID2 = strings.Repeat("2", 64)
	netID3 = strings.Repeat("3", 64)
	netID4 = strings.Repeat("4", 64)
	netID5 = strings.Repeat("5", 64)
)

// networksJSON mixes default, user-defined and invalid entries.
var networksJSON = `[
 {"Name":"bridge","Id":"` + netID1 + `","Driver":"bridge","Scope":"local","IPAM":{"Config":[{"Subnet":"172.17.0.0/16","Gateway":"172.17.0.1"}]}},
 {"Name":"host","Id":"` + netID2 + `","Driver":"host","Scope":"local","IPAM":{"Config":[]}},
 {"Name":"app_default","Id":"` + netID3 + `","Driver":"bridge","Scope":"local","Internal":true,
  "IPAM":{"Config":[{"Subnet":"172.20.0.0/16","Gateway":"172.20.0.1"},{"Subnet":"fd00:1::/64","Gateway":"fd00:1::1"},{"Subnet":"bogus"},{"Subnet":"10.0.0.0/8","Gateway":"192.0.2.1"}]},
  "Labels":{"x":"y"},"Containers":{}},
 {"Name":"lan","Id":"` + netID4 + `","Driver":"macvlan","Scope":"local","IPAM":{"Config":[]}},
 {"Name":"ov","Id":"` + netID5 + `","Driver":"overlay","Scope":"swarm","Attachable":true,"IPAM":{"Config":[{"Subnet":"10.10.0.5/24"}]}},
 {"Name":"-bad","Id":"` + netID1 + `","Driver":"bridge","Scope":"local"},
 {"Name":"short-id","Id":"abc","Driver":"bridge","Scope":"local"},
 {"Name":"weird-scope","Id":"` + netID1 + `","Driver":"bridge","Scope":"LOCAL"},
 {"Name":"weird-driver","Id":"` + netID1 + `","Driver":"a b","Scope":"local"}
]`

func TestNetworks(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/networks" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(networksJSON))
	}))
	got, err := New(sock).Networks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []Network{
		{ID: netID3, Name: "app_default", Driver: "bridge", Scope: "local", Internal: true,
			IPAM:     []NetworkPool{{"172.20.0.0/16", "172.20.0.1"}, {"fd00:1::/64", "fd00:1::1"}, {"10.0.0.0/8", ""}},
			Editable: true, FixedIPPossible: true},
		{ID: netID1, Name: "bridge", Driver: "bridge", Scope: "local", IPAM: []NetworkPool{{"172.17.0.0/16", "172.17.0.1"}}},
		{ID: netID2, Name: "host", Driver: "host", Scope: "local", IPAM: []NetworkPool{}},
		{ID: netID4, Name: "lan", Driver: "macvlan", Scope: "local", IPAM: []NetworkPool{}, Editable: true},
		{ID: netID5, Name: "ov", Driver: "overlay", Scope: "swarm", Attachable: true,
			IPAM: []NetworkPool{{"10.10.0.0/24", ""}}, Editable: true, FixedIPPossible: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Networks() =\n%+v\nwant\n%+v", got, want)
	}
	b, err := json.Marshal(got[3])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"ipam":[]`) || strings.Contains(string(b), "Labels") {
		t.Errorf("JSON = %s, want empty ipam list and no raw fields", b)
	}
}

func TestNetworksBound(t *testing.T) {
	var b strings.Builder
	b.WriteString("[")
	for i := range MaxNetworks + 5 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"Name":"n%04d","Id":"%s","Driver":"bridge","Scope":"local","IPAM":{"Config":[`, MaxNetworks+5-i, netID3)
		for j := range maxNetworkPools + 2 {
			if j > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"Subnet":"10.%d.0.0/16"}`, j)
		}
		b.WriteString("]}}")
	}
	b.WriteString("]")
	got, err := decodeNetworks(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != MaxNetworks || got[0].Name != "n0001" || len(got[0].IPAM) != maxNetworkPools {
		t.Errorf("decodeNetworks: %d networks, first %q with %d pools; want %d, n0001, %d", len(got), got[0].Name, len(got[0].IPAM), MaxNetworks, maxNetworkPools)
	}
	// Only the first maxNetworkPools entries of a huge pool list are read.
	many := `[{"Name":"x","Id":"` + netID3 + `","Driver":"bridge","Scope":"local","IPAM":{"Config":[` +
		strings.TrimSuffix(strings.Repeat(`{"Subnet":"10.0.0.0/8"},`, 100000), ",") + `]}}]`
	if got, err := decodeNetworks(strings.NewReader(many)); err != nil || len(got) != 1 || len(got[0].IPAM) != maxNetworkPools {
		t.Errorf("decodeNetworks(100000 pools) = %d networks, err %v; want 1 with %d pools", len(got), err, maxNetworkPools)
	}
	// A pool list of the wrong type drops only that network.
	bad := `[{"Name":"x","Id":"` + netID3 + `","Driver":"bridge","Scope":"local","IPAM":{"Config":{"Subnet":"10.0.0.0/8"}}}]`
	if got, err := decodeNetworks(strings.NewReader(bad)); err != nil || len(got) != 0 {
		t.Errorf("decodeNetworks(pool object) = %v, %v; want empty list", got, err)
	}
}

func TestNetworksHardLimits(t *testing.T) {
	entries := func(n int, elem string) string {
		return "[" + strings.TrimSuffix(strings.Repeat(elem+",", n), ",") + "]"
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"too many entries", entries(maxNetworkEntries+1, "{}")},
		{"response over limit", `[{"Name":"x","Labels":{"l":"` + strings.Repeat("a", maxNetworksResponse) + `"}}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Write([]byte(tc.body))
			}))
			if _, err := New(sock).Networks(t.Context()); !errors.Is(err, ErrDocker) {
				t.Errorf("Networks() error = %v, want %v", err, ErrDocker)
			}
		})
	}
	if got, err := decodeNetworks(strings.NewReader(entries(maxNetworkEntries, "{}"))); err != nil || len(got) != 0 {
		t.Errorf("decodeNetworks(%d invalid entries) = %d, %v; want empty list", maxNetworkEntries, len(got), err)
	}
}

func TestNetworksErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"unavailable", http.StatusServiceUnavailable, "", ErrUnavailable},
		{"daemon error", http.StatusBadGateway, "", ErrDocker},
		{"garbage", http.StatusOK, "{", ErrDocker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			if _, err := New(sock).Networks(t.Context()); !errors.Is(err, tc.want) {
				t.Errorf("Networks() error = %v, want %v", err, tc.want)
			}
		})
	}
}

func FuzzDecodeNetworks(f *testing.F) {
	f.Add([]byte(networksJSON))
	f.Add([]byte(`[{"Name":"a","Id":"` + netID1 + `","Driver":"bridge","Scope":"local","IPAM":{"Config":[{"Subnet":"fe80::%eth0/64","Gateway":"fe80::1%eth0"}]}}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		list, err := decodeNetworks(strings.NewReader(string(data)))
		if err != nil {
			return
		}
		if len(list) > MaxNetworks {
			t.Fatalf("decodeNetworks returned %d networks", len(list))
		}
		for _, n := range list {
			if !networkNameRe.MatchString(n.Name) || !isFullID(n.ID) || len(n.IPAM) > maxNetworkPools {
				t.Fatalf("decodeNetworks returned invalid entry %+v", n)
			}
			if n.FixedIPPossible && (!n.Editable || len(n.IPAM) == 0) {
				t.Fatalf("fixedIpPossible without editable subnet: %+v", n)
			}
			for _, p := range n.IPAM {
				if strings.Contains(p.Subnet, "%") || strings.Contains(p.Gateway, "%") {
					t.Fatalf("zone forwarded: %+v", p)
				}
			}
		}
	})
}
