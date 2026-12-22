package registryauth

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// E-R1-7.
func TestTokenPrefixesAsUsername(t *testing.T) {
	for _, p := range []string{"gho_", "ghu_", "ghs_", "ghr_", "dckr_oat_", "ghp_", "dckr_pat_"} {
		if ValidUsername(p+"abcdefgh", NewSecret("tok-12345678")) {
			t.Errorf("user name with prefix %q accepted", p)
		}
	}
}

// E-R1-5: an interrupted write leaves a copy of the tokens; Open removes it.
func TestOpenRemovesTempFiles(t *testing.T) {
	_, dir, logs := openStore(t)
	left := filepath.Join(dir, ".tmp-0123456789abcdef")
	other := filepath.Join(dir, "settings.json")
	for _, f := range []string{left, other} {
		if err := os.WriteFile(f, []byte("tok-12345678"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	Open(dir, nil, slog.New(slog.NewTextHandler(logs, nil)))
	if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("temp file: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("other file: %v", err)
	}
}

// §3: an accepted login is believed for 10 minutes, then asked again.
func TestConfirmationExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := openStore(t)
		asked := 0
		s.Login = func(context.Context, Credential) error { asked++; return nil }
		if _, err := s.Put(testCredential("ghcr.io")); err != nil {
			t.Fatal(err)
		}
		refuse := func(want int) {
			t.Helper()
			a, err := s.Select("ghcr.io", false, false)
			if err != nil || s.Refused(t.Context(), a) || asked != want {
				t.Fatalf("select %v, asked %d, want %d", err, asked, want)
			}
		}
		refuse(1)
		time.Sleep(confirmedFor - time.Second)
		refuse(1)
		time.Sleep(time.Second)
		refuse(2)
	})
}

// E-R1-8: no token, base64 or header in the operational log of the credential
// operations, whatever the daemon answers.
func TestOperationalLogsWithoutToken(t *testing.T) {
	v := newService(t)
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	v.Log, v.Store.log = log, log
	req := request()
	mirrored := errors.New("denied " + req.Token.Reveal() + " " + authHeader(Credential{Registry: "ghcr.io",
		Username: req.Username, Token: req.Token}).Reveal())
	v.daemon.infoErr = errors.New("docker info: status 500")
	if _, err := v.Set(t.Context(), "admin", "ghcr.io", req); err == nil {
		t.Error("stored without info")
	}
	v.daemon.infoErr, v.daemon.login = nil, mirrored // stored unverified
	if _, err := v.Set(t.Context(), "admin", "docker.io", req); err != nil {
		t.Fatal(err)
	}
	v.daemon.infoErr = errors.New("docker info: status 500")
	if _, err := v.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	v.Store.Login = func(context.Context, Credential) error { return mirrored }
	auth, err := v.Store.Select("docker.io", false, false)
	if err != nil {
		t.Fatal(err)
	}
	v.Store.Refused(t.Context(), auth)
	v.Store.ForCompose([]string{"docker.io"}, RegistryConfig{}) // paused
	v.syncErr = errors.New("audit unwritable")
	if err := v.Delete(t.Context(), "admin", "docker.io", "docker.io"); err == nil {
		t.Error("removed without audit")
	}
	if logs.Len() == 0 {
		t.Fatal("nothing logged")
	}
	for _, secret := range []string{req.Token.Reveal(), auth.Header.Reveal()[:24]} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("%q logged: %s", secret, logs)
		}
	}
}
