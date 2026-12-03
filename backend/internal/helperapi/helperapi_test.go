package helperapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/drivesmart"
	"github.com/Saez24/dockpit/internal/rapl"
	"github.com/Saez24/dockpit/internal/reqinfo"
)

func start(t *testing.T, uid uint32) *Client {
	s := &Server{
		ClientUID: uid,
		Auth: func(u, p string) error {
			if p == "pw" {
				return nil
			}
			return errors.New("nein")
		},
		Authorize:        func(u string) ([]string, bool) { return []string{"dockpit-admin"}, u == "alex" || u == "sudoer" },
		ElevateAuthorize: func(u string) bool { return u == "sudoer" },
		Setup:            &fakeSetup{},
		Power: func() []rapl.Counter {
			return []rapl.Counter{{ID: "intel-rapl:0", Name: "package-0", EnergyUJ: 42, MaxUJ: 100}}
		},
	}
	return NewClient(startServer(t, s))
}

func startServer(t *testing.T, s *Server) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: s.Handler(), ConnContext: ConnContext, ReadHeaderTimeout: time.Second}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	return sock
}

func TestHelperRequestID(t *testing.T) {
	id := reqinfo.NewID()
	seen := make(chan string, 1)
	client := NewClient(startServer(t, &Server{
		ClientUID: uint32(os.Getuid()),
		SMART: func(ctx context.Context) map[string]drivesmart.Reading {
			seen <- reqinfo.ID(ctx)
			return nil
		},
	}))
	ctx := reqinfo.With(t.Context(), id, netip.Addr{})
	if _, err := client.DriveSMART(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != id {
		t.Errorf("helper request ID = %q, want %q", got, id)
	}

	for _, values := range [][]string{nil, {"foreign value"}, {id, id}, {strings.Repeat("A", 65)}} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://helper/v1/drives/smart", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range values {
			req.Header.Add(reqinfo.Header, value)
		}
		resp, err := client.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("helper status = %d", resp.StatusCode)
		}
		got := <-seen
		if got == "" || got == id || strings.Contains(got, " ") || len(got) > 64 {
			t.Errorf("invalid header %q produced request ID %q", values, got)
		}
	}
}

func TestHelper(t *testing.T) {
	me := uint32(os.Getuid())
	c := start(t, me)
	ctx := context.Background()
	if r, err := c.Authenticate(ctx, "alex", "pw"); err != nil || !r.OK || r.User != "alex" {
		t.Fatalf("erlaubt: %v %+v", err, r)
	}
	if _, err := c.Authenticate(ctx, "alex", "falsch"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("falsches Passwort: %v", err)
	}
	if _, err := c.Authenticate(ctx, "bob", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("nicht berechtigt muss wie falsches Passwort aussehen: %v", err)
	}
}

func TestPeerCredRejected(t *testing.T) {
	c := start(t, uint32(os.Getuid())+12345) // anderer erlaubter Client
	if _, err := c.Authenticate(context.Background(), "alex", "pw"); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("fremder Peer muss abgewiesen werden (403), war: %v", err)
	}
}

func TestDockerProxyRequiresMatchingPeer(t *testing.T) {
	uid := uint32(os.Getuid())
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/containers/json?all=true" {
			t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL.RequestURI())
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[{"Id":"sample"}]`))
	})
	allowed := docker.New(startServer(t, &Server{ClientUID: uid, DockerProxy: proxy}))
	containers, err := allowed.Containers(t.Context())
	if err != nil || len(containers) != 1 || containers[0].ID != "sample" {
		t.Fatalf("containers = %v, error = %v", containers, err)
	}

	denied := docker.New(startServer(t, &Server{
		ClientUID: uid + 1,
		DockerProxy: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("foreign peer reached Docker proxy")
		}),
	}))
	if _, err := denied.Containers(t.Context()); !errors.Is(err, docker.ErrDocker) {
		t.Fatalf("foreign peer error = %v", err)
	}
}

var exampleID = strings.Repeat("e", 64)

func TestDockerMutationRequiresPAMGrant(t *testing.T) {
	type event struct{ operation, outcome, user, container string }
	audit := make(chan event, 8)
	s := &Server{
		ClientUID: uint32(os.Getuid()),
		Auth: func(user, password string) error {
			if user != "admin" || password != "pw" {
				return ErrInvalidCredentials
			}
			return nil
		},
		Authorize:        func(user string) ([]string, bool) { return nil, user == "admin" },
		ElevateAuthorize: func(user string) bool { return user == "admin" },
		DockerProxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/containers/"+exampleID+"/stop" {
				t.Errorf("unexpected request: %s", r.URL.Path)
			}
			w.WriteHeader(http.StatusNoContent)
		}),
		Audit: func(operation, outcome, user string) { audit <- event{operation, outcome, user, ""} },
		DockerAudit: func(action, outcome, user, container string) {
			audit <- event{"docker_" + action, outcome, user, container}
		},
	}
	socket := startServer(t, s)
	helper, engine := NewClient(socket), docker.New(socket)
	ctx := t.Context()
	if _, err := engine.Do(ctx, exampleID, docker.Stop, ""); !errors.Is(err, docker.ErrElevationRequired) {
		t.Fatalf("missing grant: %v", err)
	}
	token, err := helper.Elevate(ctx, "admin", "pw")
	if err != nil || token == "" {
		t.Fatalf("issue grant: %v", err)
	}
	if _, err := engine.Do(ctx, exampleID, docker.Stop, token); err != nil {
		t.Fatalf("valid grant: %v", err)
	}
	if err := helper.DropElevation(ctx, token); err != nil {
		t.Fatalf("revoke grant: %v", err)
	}
	if _, err := engine.Do(ctx, exampleID, docker.Stop, token); !errors.Is(err, docker.ErrElevationRequired) {
		t.Fatalf("revoked grant: %v", err)
	}
	for _, want := range []event{{"docker", "denied", "", ""}, {"elevate", "success", "admin", ""},
		{"docker_stop", "success", "admin", exampleID}, {"docker", "denied", "", ""}} {
		select {
		case got := <-audit:
			if got != want {
				t.Fatalf("audit = %v, want %v", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing audit record %v", want)
		}
	}
}

type fakeSetup struct{ created []string }

func (f *fakeSetup) Needed() bool { return true }
func (f *fakeSetup) Create(code, u, p string, sudo bool) error {
	switch code {
	case "OK":
		f.created = append(f.created, u)
		return nil
	case "BAD":
		return ErrBadCode
	case "DONE":
		return ErrAlreadySetup
	}
	return InvalidInput("Passwort zu kurz")
}

func TestElevate(t *testing.T) {
	c := start(t, uint32(os.Getuid()))
	ctx := context.Background()
	if _, err := c.Elevate(ctx, "sudoer", "pw"); err != nil {
		t.Fatalf("sudoer: %v", err)
	}
	if _, err := c.Elevate(ctx, "alex", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Benutzer ohne sudo darf nicht erhöhen: %v", err)
	}
	if _, err := c.Elevate(ctx, "sudoer", "falsch"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("falsches Passwort: %v", err)
	}
	if r, err := c.Authenticate(ctx, "sudoer", "pw"); err != nil || !r.CanElevate {
		t.Fatalf("CanElevate fehlt: %v %+v", err, r)
	}
	if r, err := c.Authenticate(ctx, "alex", "pw"); err != nil || r.CanElevate {
		t.Fatalf("alex darf nicht erhöhen: %v %+v", err, r)
	}
}

func TestSetupEndpoints(t *testing.T) {
	c := start(t, uint32(os.Getuid()))
	ctx := context.Background()
	if n, err := c.SetupNeeded(ctx); err != nil || !n {
		t.Fatalf("status: %v %v", n, err)
	}
	if err := c.SetupCreate(ctx, SetupRequest{Code: "OK", Username: "x", Password: "y"}); err != nil {
		t.Fatalf("ok: %v", err)
	}
	if err := c.SetupCreate(ctx, SetupRequest{Code: "BAD"}); !errors.Is(err, ErrBadCode) {
		t.Fatalf("bad: %v", err)
	}
	if err := c.SetupCreate(ctx, SetupRequest{Code: "DONE"}); !errors.Is(err, ErrAlreadySetup) {
		t.Fatalf("done: %v", err)
	}
	var inv InvalidInput
	if err := c.SetupCreate(ctx, SetupRequest{Code: "X"}); !errors.As(err, &inv) || inv != "Passwort zu kurz" {
		t.Fatalf("invalid: %v", err)
	}
}

func TestPowerCounters(t *testing.T) {
	c := start(t, uint32(os.Getuid()))
	cs, err := c.PowerCounters(context.Background())
	if err != nil || len(cs) != 1 || cs[0].EnergyUJ != 42 || cs[0].Name != "package-0" {
		t.Fatalf("%v %+v", err, cs)
	}
	c2 := start(t, uint32(os.Getuid())+1) // fremder Peer
	if _, err := c2.PowerCounters(context.Background()); err == nil {
		t.Fatal("fremder Peer muss abgewiesen werden")
	}
}
