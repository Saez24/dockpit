package helperapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// TestProxyLockBrokenJournal covers Elena's SOLL 1 end to end: with an
// invalid create journal the helper knows no open job IDs, yet a proxied
// start of a container carrying the job label is refused; a container
// without the label still reaches the Docker proxy.
func TestProxyLockBrokenJournal(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(filepath.Join(stateDir, "edit-journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(stateDir, "edit-journal", "create-AAAAAAAAAAAAAAAAAAAAAA.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := &editEngine{container: readEditFixture(t, "inspect_jellyfin.json"), image: readEditFixture(t, "image_jellyfin.json")}
	labelled, plain := strings.Repeat("c", 64), strings.Repeat("d", 64)
	engine.others.Store(labelled, []byte(`{"Id":"`+labelled+`","Config":{"Labels":{"`+dockeredit.JobLabel+`":"BBBBBBBBBBBBBBBBBBBBBB"}}}`))
	engine.others.Store(plain, []byte(`{"Id":"`+plain+`","Config":{"Labels":{}}}`))
	edit := &dockeredit.Service{
		Engine: engine, Policy: dockeredit.DefaultPolicy(), StateDir: stateDir,
		Log: slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := edit.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); edit.Wait() })

	proxied := 0
	var outcomes []string
	s := &Server{
		StartProbe:       engineProbe{engine},
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(u, p string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		Edit:             edit,
		DockerProxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxied++
			w.WriteHeader(http.StatusNoContent)
		}),
		DockerAudit: func(action, outcome, user, container string) {
			outcomes = append(outcomes, action+" "+outcome)
		},
	}
	helper := NewClient(startServer(t, s))
	token, err := helper.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	start := func(id string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), "POST", "http://helper/containers/"+id+"/start", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := helper.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	if code := start(labelled); code != http.StatusConflict || proxied != 0 {
		t.Errorf("start of a labelled container with a broken journal: %d (proxied %d), want 409", code, proxied)
	}
	if code := start(plain); code != http.StatusNoContent || proxied != 1 {
		t.Errorf("start of an unlabelled container with a broken journal: %d (proxied %d), want 204", code, proxied)
	}
	if got := strings.Join(outcomes, ","); got != "start locked,start success" {
		t.Errorf("docker audit = %q", got)
	}
}
