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
	raw := make([]rawNetwork, MaxNetworks+5)
	for i := range raw {
		raw[i] = rawNetwork{Name: fmt.Sprintf("n%04d", len(raw)-i), ID: netID3, Driver: "bridge", Scope: "local"}
		for j := range maxNetworkPools + 2 {
			raw[i].IPAM.Config = append(raw[i].IPAM.Config, struct {
				Subnet  string `json:"Subnet"`
				Gateway string `json:"Gateway"`
			}{Subnet: fmt.Sprintf("10.%d.0.0/16", j)})
		}
	}
	got := convertNetworks(raw)
	if len(got) != MaxNetworks || got[0].Name != "n0001" || len(got[0].IPAM) != maxNetworkPools {
		t.Errorf("convertNetworks: %d networks, first %q with %d pools; want %d, n0001, %d", len(got), got[0].Name, len(got[0].IPAM), MaxNetworks, maxNetworkPools)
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

func FuzzConvertNetworks(f *testing.F) {
	f.Add([]byte(networksJSON))
	f.Add([]byte(`[{"Name":"a","Id":"` + netID1 + `","Driver":"bridge","Scope":"local","IPAM":{"Config":[{"Subnet":"fe80::%eth0/64","Gateway":"fe80::1%eth0"}]}}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var raw []rawNetwork
		if json.Unmarshal(data, &raw) != nil {
			return
		}
		for _, n := range convertNetworks(raw) {
			if !networkNameRe.MatchString(n.Name) || !isFullID(n.ID) || len(n.IPAM) > maxNetworkPools {
				t.Fatalf("convertNetworks returned invalid entry %+v", n)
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
