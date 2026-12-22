package dockeredit

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(m))
}

// ST-T-30: the key sets of the network and volume bodies are fixed; no
// Options, Attachable, CheckDuplicate, ConfigFrom or DriverOpts.
func TestStackWriteBodiesGolden(t *testing.T) {
	jobID := strings.Repeat("j", 22)
	n := &stackNetworkPlan{Key: "default", Name: "media_default", Project: true, Create: true, Driver: "bridge",
		Pools:  []IPAMPool{{Subnet: "10.20.0.0/24", Gateway: "10.20.0.1"}},
		Labels: map[string]string{composeProjectLabel: "media", composeNetworkLabel: "default", dockpitStackLabel: "media"}}
	body, err := stackNetworkBody(n, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := jsonKeys(t, body), []string{"Driver", "EnableIPv6", "IPAM", "Internal", "Labels", "Name"}; !slices.Equal(got, want) {
		t.Errorf("network body keys = %v, want %v", got, want)
	}
	if got, want := jsonKeys(t, body.IPAM), []string{"Config", "Driver"}; !slices.Equal(got, want) || body.IPAM.Driver != "default" || body.Driver != "bridge" {
		t.Errorf("IPAM keys = %v, body %+v", got, body)
	}
	if got := jsonKeys(t, body.IPAM.Config[0]); !slices.Equal(got, []string{"Gateway", "Subnet"}) {
		t.Errorf("pool keys = %v", got)
	}
	if body.Labels[JobLabel] != jobID || len(body.Labels) != 4 || len(n.Labels) != 3 {
		t.Errorf("network labels = %v (plan %v)", body.Labels, n.Labels)
	}
	if _, err := stackNetworkBody(&stackNetworkPlan{Name: "media_x"}, jobID); !errors.Is(err, ErrBuild) {
		t.Errorf("body for an existing network: %v", err)
	}
	v := &stackVolumeDigest{Key: "data", Name: "media_data", Labels: map[string]string{composeProjectLabel: "media"}}
	vb, err := stackVolumeBody(v)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := jsonKeys(t, vb), []string{"Driver", "Labels", "Name"}; !slices.Equal(got, want) || vb.Driver != "local" {
		t.Errorf("volume body keys = %v, want %v", got, want)
	}
	if _, err := stackVolumeBody(&stackVolumeDigest{Name: "media_data", Exists: true}); !errors.Is(err, ErrBuild) {
		t.Errorf("body for an existing volume: %v", err)
	}
}

// The HTTP engine sends exactly the fixed requests (§7.1).
func TestHTTPEngineStackWrites(t *testing.T) {
	var mu sync.Mutex
	var got []string
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		mu.Unlock()
		switch r.URL.Path {
		case "/v1.44/networks/create":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"Id":"`+strings.Repeat("c", 64)+`","Warning":""}`)
		case "/v1.44/volumes/create":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"Name":"media_data","Driver":"local","Labels":{"a":"b"},"Options":null}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	e, ctx := NewHTTPEngine(sock), t.Context()
	id, err := e.NetworkCreate(ctx, &NetworkCreateBody{Name: "media_default", Driver: "bridge", IPAM: NetworkCreateIPAM{Driver: "default", Config: []NetworkCreatePool{}}, Labels: map[string]string{"a": "b"}})
	if err != nil || id != strings.Repeat("c", 64) {
		t.Fatalf("NetworkCreate = %q, %v", id, err)
	}
	vol, err := e.VolumeCreate(ctx, &VolumeCreateBody{Name: "media_data", Driver: "local", Labels: map[string]string{"a": "b"}})
	if err != nil || vol.Name != "media_data" {
		t.Fatalf("VolumeCreate = %+v, %v", vol, err)
	}
	if err := e.NetworkRemove(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := e.VolumeRemove(ctx, "media_data"); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"", "-a", "../x", "a/b", "media_data?force=true"} {
		if err := e.VolumeRemove(ctx, ref); err == nil {
			t.Errorf("VolumeRemove(%q) accepted", ref)
		}
	}
	for _, bad := range []*NetworkCreateBody{nil, {Name: "x y", Driver: "bridge", IPAM: NetworkCreateIPAM{Driver: "default"}}, {Name: "media_x", Driver: "macvlan", IPAM: NetworkCreateIPAM{Driver: "default"}}} {
		if _, err := e.NetworkCreate(ctx, bad); err == nil {
			t.Errorf("NetworkCreate(%+v) accepted", bad)
		}
	}
	want := []string{
		`POST /v1.44/networks/create {"Name":"media_default","Driver":"bridge","Internal":false,"EnableIPv6":false,"IPAM":{"Driver":"default","Config":[]},"Labels":{"a":"b"}}`,
		`POST /v1.44/volumes/create {"Name":"media_data","Driver":"local","Labels":{"a":"b"}}`,
		"DELETE /v1.44/networks/" + strings.Repeat("c", 64) + " ",
		"DELETE /v1.44/volumes/media_data?force=false ",
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, want) {
		t.Errorf("requests =\n%q\nwant\n%q", got, want)
	}
}

// D3 review F5: an unreadable StopTimeout counts as the maximum.
func TestStackStopTimeout(t *testing.T) {
	for _, tt := range []struct {
		raw  string
		want int
	}{
		{`{"Config":{}}`, 10},
		{`{"Config":{"StopTimeout":30}}`, 30},
		{`{"Config":{"StopTimeout":9999}}`, maxStopTimeout},
		{`{"Config":{"StopTimeout":-1}}`, 0},
		{`{"Config":{"StopTimeout":"x"}}`, maxStopTimeout},
		{`not json`, maxStopTimeout},
	} {
		if got := stackStopTimeout([]byte(tt.raw)); got != tt.want {
			t.Errorf("stackStopTimeout(%s) = %d, want %d", tt.raw, got, tt.want)
		}
	}
}

// D3 review: finding paths stay within 256 bytes at a segment boundary (Pfadkürzung)
// and a key failing its pattern never enters a path (N1).
func TestStackFindingPaths(t *testing.T) {
	long := "services.app.labels." + strings.Repeat("a", 300)
	if got := boundStackPath(long); got != "services.app.labels" {
		t.Errorf("boundStackPath(long) = %q", got)
	}
	if got := boundStackPath("services.app"); got != "services.app" {
		t.Errorf("short path changed: %q", got)
	}
	if got := boundStackPath(strings.Repeat("ä", 200)); len(got) > maxStackFindingPath || !utf8.ValidString(got) {
		t.Errorf("unsegmented path = %d bytes", len(got))
	}
	c := &stackChecked{}
	c.fail(ErrCodeStackInvalid, StackFinding{Code: "x", Path: long})
	if len(c.findings[0].Path) > maxStackFindingPath {
		t.Error("fail did not bound the path")
	}
	for key, want := range map[string]string{"default": "networks.default", "Bad Key\n": "networks", strings.Repeat("a", 40): "networks"} {
		if got := stackResourcePath("networks", key); got != want {
			t.Errorf("stackResourcePath(%q) = %q, want %q", key, got, want)
		}
	}
	f := newStackPlanFixture(t)
	f.def.Networks = map[string]StackNetwork{"Bad$Key": {Name: "media_Bad$Key"}}
	_, err := f.preview(t)
	_, failure := stackErrCode(err)
	if failure == nil || len(failure.Findings) == 0 {
		t.Fatalf("preview = %v", err)
	}
	for _, finding := range failure.Findings {
		if strings.Contains(finding.Path, "Bad$Key") {
			t.Errorf("finding path contains the invalid key: %+v", finding)
		}
	}
}

// D3 review: stack paths never answer edit_unsupported (§14).
func TestStackEditErr(t *testing.T) {
	err := stackEditErr(editErr(ErrCodeUnsupported, errors.New("bad inspect")))
	if !isCode(err, ErrCodeStackUnsupported) {
		t.Errorf("stackEditErr = %v, want stack_unsupported", err)
	}
	if err := stackEditErr(editErr(ErrCodeConflict, nil)); !isCode(err, ErrCodeConflict) {
		t.Errorf("other codes changed: %v", err)
	}
	for _, tt := range []struct{ name, image string }{
		{"malformed JSON", `{"Id":`},
		{"invalid ID", `{"Id":"not-an-id"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newStackPlanFixture(t)
			f.e.images["jellyfin/jellyfin:10.10"] = []byte(tt.image)
			if _, err := f.preview(t); !isCode(err, ErrCodeStackUnsupported) {
				t.Errorf("preview with an unusable image inspect = %v, want stack_unsupported", err)
			}
		})
	}
}

func TestExternalNetworkBody(t *testing.T) {
	pool := NetworkCreatePool{Subnet: "192.168.1.0/24", Gateway: "192.168.1.1"}
	for _, c := range []struct {
		body *ExternalNetworkBody
		want string
	}{
		{&ExternalNetworkBody{Name: "a", Driver: "bridge"}, `{"Name":"a","Driver":"bridge"}`},
		{&ExternalNetworkBody{Name: "a", Driver: "macvlan", Parent: "eth0", Pool: pool},
			`{"Name":"a","Driver":"macvlan","Options":{"parent":"eth0"},"IPAM":{"Driver":"default",` +
				`"Config":[{"Subnet":"192.168.1.0/24","Gateway":"192.168.1.1"}]}}`},
		{&ExternalNetworkBody{Name: "a", Driver: "bridge", Parent: "eth0"}, ""},
		{&ExternalNetworkBody{Name: "a", Driver: "macvlan", Parent: "eth0"}, ""},
		{&ExternalNetworkBody{Name: "a", Driver: "host"}, ""},
		{nil, ""},
	} {
		got, err := c.body.request()
		if string(got) != c.want || (err == nil) != (c.want != "") {
			t.Errorf("request(%+v) = %s, %v; want %s", c.body, got, err, c.want)
		}
	}
}
