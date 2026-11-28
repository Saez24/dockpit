package dockerproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/jsonlist"
)

// daemonNetworks is a GET /networks answer with fields that must not cross
// the privilege boundary (Containers, Labels, Options, IPRange, aux addresses).
const daemonNetworks = `[
 {"Name":"lan","Id":"` + "7aed1140e0cfd4b0ad2ccc1528bbd578ec600c37f60143ab908894424cedacd3" + `","Created":"2026-01-01T00:00:00Z","Scope":"local","Driver":"macvlan","EnableIPv6":false,
  "IPAM":{"Driver":"default","Options":{"secret":"x"},"Config":[{"Subnet":"192.0.2.0/24","IPRange":"192.0.2.248/30","Gateway":"192.0.2.1","AuxiliaryAddresses":{"nas":"192.0.2.90"}}]},
  "Internal":false,"Attachable":false,"Ingress":false,"ConfigFrom":{"Network":""},"ConfigOnly":false,
  "Containers":{"abc":{"Name":"web","IPv4Address":"192.0.2.5/24"}},"Options":{"parent":"eth0"},"Labels":{"owner":"private"}},
 {"Name":"app_default","Id":"` + "1111111111111111111111111111111111111111111111111111111111111111" + `","Scope":"local","Driver":"bridge",
  "IPAM":{"Config":[{"Subnet":"172.20.0.0/16","Gateway":"172.20.0.1"},{"Subnet":"fd00:1::/64"}]},"Internal":true,"Attachable":true}
]`

func TestProjectNetworks(t *testing.T) {
	out, err := projectNetworks([]byte(daemonNetworks))
	if err != nil {
		t.Fatalf("projectNetworks: %v", err)
	}
	for _, leaked := range []string{"Containers", "Labels", "Options", "IPRange", "Auxiliary", "private", "parent", "secret", "web", "Created", "ConfigFrom"} {
		if strings.Contains(string(out), leaked) {
			t.Errorf("projectNetworks output contains %q: %s", leaked, out)
		}
	}
	var got []network
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "app_default" || got[1].Name != "lan" {
		t.Fatalf("projectNetworks = %+v, want 2 networks sorted by name", got)
	}
	want := []networkPool{{Subnet: "172.20.0.0/16", Gateway: "172.20.0.1"}, {Subnet: "fd00:1::/64"}}
	if !reflect.DeepEqual(got[0].IPAM.Config, want) || !got[0].Internal || !got[0].Attachable {
		t.Errorf("app_default = %+v, want pools %v, internal and attachable", got[0], want)
	}
}

func TestProjectNetworksBounds(t *testing.T) {
	var b strings.Builder
	b.WriteString("[")
	for i := range maxNetworks + 10 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"Name":"n%04d","IPAM":{"Config":[`, i)
		for j := range maxNetworkPools + 3 {
			if j > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"Subnet":"10.%d.%d.0/24"}`, i%250, j)
		}
		b.WriteString("]}}")
	}
	fmt.Fprintf(&b, `,{"Name":"a%s"},{"Name":"a","IPAM":{"Config":[{"Subnet":"%s"}]}}]`, strings.Repeat("x", maxNetworkField), strings.Repeat("1", maxNetworkField+1))
	out, err := projectNetworks([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	var got []network
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != maxNetworks {
		t.Fatalf("projectNetworks returned %d networks, want %d", len(got), maxNetworks)
	}
	if got[0].Name != "a" || len(got[0].IPAM.Config) != 0 {
		t.Errorf("first = %+v, want network a without the oversized pool", got[0])
	}
	if got[1].Name != "n0000" || len(got[1].IPAM.Config) != maxNetworkPools {
		t.Errorf("second = %s with %d pools, want n0000 with %d", got[1].Name, len(got[1].IPAM.Config), maxNetworkPools)
	}
	for _, n := range got {
		if len(n.Name) > maxNetworkField {
			t.Errorf("oversized name forwarded (%d bytes)", len(n.Name))
		}
	}
}

// entries returns a JSON array of n copies of elem.
func entries(n int, elem string) string {
	return "[" + strings.TrimSuffix(strings.Repeat(elem+",", n), ",") + "]"
}

func TestProjectNetworksHardLimits(t *testing.T) {
	if _, err := projectNetworks([]byte(entries(maxNetworkEntries+1, "{}"))); !errors.Is(err, jsonlist.ErrTooMany) {
		t.Errorf("projectNetworks(%d entries) error = %v, want ErrTooMany", maxNetworkEntries+1, err)
	}
	out, err := projectNetworks([]byte(entries(maxNetworkEntries, "{}")))
	if err != nil {
		t.Fatalf("projectNetworks(%d entries): %v", maxNetworkEntries, err)
	}
	var got []network
	if err := json.Unmarshal(out, &got); err != nil || len(got) != maxNetworks {
		t.Errorf("projectNetworks(%d entries) = %d networks (%v), want %d", maxNetworkEntries, len(got), err, maxNetworks)
	}
	// The element must be complete JSON (the decoder validates the raw pool
	// list), but structs are created only for the first maxNetworkPools.
	huge := `[{"Name":"x","IPAM":{"Config":` + entries(100000, `{"Subnet":"10.0.0.0/8"}`)[:400000] + `}}]`
	if _, err := projectNetworks([]byte(huge)); err == nil {
		t.Error("projectNetworks accepted a truncated pool list")
	}
	many := `[{"Name":"x","IPAM":{"Config":` + entries(100000, `{"Subnet":"10.0.0.0/8"}`) + `}}]`
	out, err = projectNetworks([]byte(many))
	if err != nil {
		t.Fatalf("projectNetworks(100000 pools): %v", err)
	}
	if err := json.Unmarshal(out, &got); err != nil || len(got) != 1 || len(got[0].IPAM.Config) != maxNetworkPools {
		t.Errorf("projectNetworks(100000 pools) = %s, want one network with %d pools", out[:min(len(out), 200)], maxNetworkPools)
	}
}

func TestBrokerNetworksProjectsAndRejectsGarbage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"projected", daemonNetworks, http.StatusOK},
		{"empty", "null", http.StatusOK},
		{"not a list", `{"message":"private daemon detail"}`, http.StatusBadGateway},
		{"too many entries", entries(maxNetworkEntries+1, "{}"), http.StatusBadGateway},
		{"response over limit", `[{"Name":"x","Labels":{"l":"` + strings.Repeat("a", maxNetworksResponse) + `"}}]`, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &broker{
				active: make(chan struct{}, 1),
				log:    slog.New(slog.DiscardHandler),
				engine: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
				})},
			}
			reply := httptest.NewRecorder()
			h.ServeHTTP(reply, httptest.NewRequest(http.MethodGet, networksTarget, nil))
			if reply.Code != tc.status || strings.Contains(reply.Body.String(), "private") {
				t.Errorf("ServeHTTP = %d %q, want %d without daemon details", reply.Code, reply.Body.String(), tc.status)
			}
		})
	}
}

func FuzzProjectNetworks(f *testing.F) {
	f.Add([]byte(daemonNetworks))
	f.Add([]byte(`null`))
	f.Add([]byte(`[{"Name":1}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		out, err := projectNetworks(data)
		if err != nil {
			return
		}
		var got []network
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("projectNetworks produced invalid JSON: %v", err)
		}
		if len(got) > maxNetworks {
			t.Fatalf("projectNetworks returned %d networks", len(got))
		}
		for _, n := range got {
			if len(n.IPAM.Config) > maxNetworkPools || !short(n.Name, n.ID, n.Driver, n.Scope) {
				t.Fatalf("projectNetworks returned unbounded entry %+v", n)
			}
		}
	})
}
