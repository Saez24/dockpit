package helperapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/rapl"
)

func start(t *testing.T, uid uint32) *Client {
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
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
	hs := &http.Server{Handler: s.Handler(), ConnContext: ConnContext, ReadHeaderTimeout: time.Second}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	return NewClient(sock)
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
	if err := c.Elevate(ctx, "sudoer", "pw"); err != nil {
		t.Fatalf("sudoer: %v", err)
	}
	if err := c.Elevate(ctx, "alex", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Benutzer ohne sudo darf nicht erhöhen: %v", err)
	}
	if err := c.Elevate(ctx, "sudoer", "falsch"); !errors.Is(err, ErrInvalidCredentials) {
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
