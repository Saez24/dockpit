package docker

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// FakeEngine serves h on a Unix socket in a temp dir and returns the socket path.
func fakeEngine(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dck") // short path: sun_path is limited to 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return sock
}

const listJSON = `[
 {"Id":"a1","Names":["/web"],"Image":"nginx","State":"running","Status":"Up 2 hours (healthy)","Created":1,
  "Ports":[{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":8080,"Type":"tcp"}]},
 {"Id":"b2","Names":["/db"],"Image":"pg","State":"running","Status":"Up 1 hour (unhealthy)","Created":2},
 {"Id":"c3","Names":["/old"],"Image":"x","State":"exited","Status":"Exited (0)","Created":3},
 {"Id":"d4","Names":["/p"],"Image":"x","State":"paused","Status":"Up (Paused)","Created":4,"Health":{"Status":"unhealthy"}},
 {"Id":"e5","Names":["/n"],"Image":"x","State":"created","Status":"Created","Created":5}
]`

func TestSummaryAndContainers(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/containers/json" || r.URL.Query().Get("all") != "true" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(listJSON))
	}))
	c := New(sock)
	s, err := c.Summary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := Summary{Running: 2, Paused: 1, Stopped: 2, Unhealthy: 2, Total: 5}
	if s != want {
		t.Errorf("Summary() = %+v, want %+v", s, want)
	}
	list, err := c.Containers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 5 || list[0].Names[0] != "web" || list[0].Ports[0].PublicPort != 8080 {
		t.Errorf("Containers() = %+v", list)
	}
}

func TestStats(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":300},"system_cpu_usage":2000,"online_cpus":2},
			"precpu_stats":{"cpu_usage":{"total_usage":100},"system_cpu_usage":1000},
			"memory_stats":{"usage":1000,"limit":4000,"stats":{"inactive_file":200}}}`))
	}))
	st, err := New(sock).ContainerStats(t.Context(), "a1")
	if err != nil {
		t.Fatal(err)
	}
	if st.CPUPercent != 40 || st.MemUsage != 800 || st.MemLimit != 4000 {
		t.Errorf("ContainerStats() = %+v, want 40%% 800/4000", st)
	}
}

func TestDo(t *testing.T) {
	var mu sync.Mutex
	var got []string
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/containers/missing/start":
			w.WriteHeader(404)
		case "/containers/broken/start":
			w.WriteHeader(500)
		case "/containers/a1/start":
			w.WriteHeader(304) // already running: not an error
		default:
			w.WriteHeader(204)
		}
	}))
	c := New(sock)
	tests := []struct {
		id   string
		a    Action
		want error
	}{
		{"a1", Start, nil},
		{"a1", Stop, nil},
		{"a1", Restart, nil},
		{"missing", Start, ErrNotFound},
		{"broken", Start, ErrDocker},
	}
	for _, tc := range tests {
		if _, err := c.Do(t.Context(), tc.id, tc.a, ""); !errors.Is(err, tc.want) {
			t.Errorf("Do(%s, %s) = %v, want %v", tc.id, tc.a, err, tc.want)
		}
	}
	if _, err := c.Do(t.Context(), "a1", Action("kill"), ""); err == nil {
		t.Error("Do(kill) = nil, want error")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, g := range got {
		if g == "POST /containers/a1/kill" {
			t.Error("unknown action reached Docker")
		}
	}
}

func TestUnavailable(t *testing.T) {
	c := New(filepath.Join(t.TempDir(), "nope.sock"))
	if _, err := c.Summary(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Summary() without socket = %v, want ErrUnavailable", err)
	}
}

func TestBadJSONIsDockerError(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{not json`))
	}))
	if _, err := New(sock).Containers(t.Context()); !errors.Is(err, ErrDocker) {
		t.Errorf("Containers() = %v, want ErrDocker", err)
	}
}

func TestResolveID(t *testing.T) {
	a := strings.Repeat("a", 64)
	ab := "aaaaaaaaaaaa" + strings.Repeat("b", 52)
	c := strings.Repeat("c", 64)
	list := `[{"Id":"` + a + `","Names":["/web"]},{"Id":"` + ab + `","Names":["/db"]},{"Id":"` + c + `","Names":["/cache"]},{"Id":"short","Names":["/bad"]}]`
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(list)) }))
	cl := New(sock)
	tests := []struct {
		ref, want string
	}{
		{a, a},
		{"web", a},
		{"db", ab},
		{"cccccccccccc", c},
		{"cccc", ""},         // too short a prefix
		{"aaaaaaaaaaaa", ""}, // ambiguous prefix
		{"bad", ""},          // entry without a full ID is ignored
		{"missing", ""},
	}
	for _, tc := range tests {
		got, err := cl.ResolveID(t.Context(), tc.ref)
		if tc.want == "" {
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("ResolveID(%q) = %q, %v, want ErrNotFound", tc.ref, got, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ResolveID(%q) = %q, %v, want %q", tc.ref, got, err, tc.want)
		}
	}
}
