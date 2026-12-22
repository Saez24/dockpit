package helperapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// pullEngine is a Docker fake whose pull stream blocks until cancelled.
type pullEngine struct{}

func (pullEngine) Version(context.Context) (imagepull.Version, error) {
	return imagepull.Version{APIVersion: "1.45", Os: "linux", Arch: "amd64"}, nil
}
func (pullEngine) Info(context.Context) (imagepull.Info, error) {
	return imagepull.Info{DockerRootDir: "/var/lib/docker"}, nil
}
func (pullEngine) ImageInspect(_ context.Context, ref string) (imagepull.Image, error) {
	if ref == "docker.io/library/present:1" {
		return imagepull.Image{ID: "sha256:" + strings.Repeat("1", 64)}, nil
	}
	return imagepull.Image{}, imagepull.ErrNotFound
}
func (pullEngine) ImageCreate(ctx context.Context, _, _ string, _ registryauth.Secret) (io.ReadCloser, error) {
	return blockingBody{ctx}, nil
}

type blockingBody struct{ ctx context.Context }

func (b blockingBody) Read([]byte) (int, error) { <-b.ctx.Done(); return 0, b.ctx.Err() }
func (blockingBody) Close() error               { return nil }

type pullSpace struct{}

func (pullSpace) OpenDir(string) (imagepull.Dir, error) { return pullDir{}, nil }

type pullDir struct{}

func (pullDir) Statfs() (imagepull.FSStat, error) {
	return imagepull.FSStat{Avail: 100 << 30, Size: 200 << 30}, nil
}
func (pullDir) Close() error { return nil }

type pullAudits struct {
	mu  sync.Mutex
	evs []imagepull.AuditEvent
}

func (a *pullAudits) add(ev imagepull.AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evs = append(a.evs, ev)
}

func (a *pullAudits) has(op, outcome string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ev := range a.evs {
		if ev.Operation == op && ev.Outcome == outcome {
			return true
		}
	}
	return false
}

func newPullServer(t *testing.T) (*Server, *pullAudits) {
	t.Helper()
	regs := []string{"docker.io", "ghcr.io"}
	al := &pullAudits{}
	pull := &imagepull.Service{Engine: pullEngine{}, Space: pullSpace{}, Registries: &regs,
		Log: slog.New(slog.DiscardHandler), Audit: al.add}
	ctx, cancel := context.WithCancel(context.Background())
	pull.Start(ctx)
	t.Cleanup(func() { cancel(); pull.Wait() })
	return &Server{
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(u, p string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" || u == "other" },
		Pull:             pull, PullAudit: al.add,
	}, al
}

func TestPullRoutes(t *testing.T) {
	s, al := newPullServer(t)
	c := NewClient(startServer(t, s))
	ctx := t.Context()
	admin, err := c.Elevate(ctx, "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	other, err := c.Elevate(ctx, "other", "pw")
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := c.PullConfig(ctx, admin)
	if err != nil || !cfg.Enabled || strings.Join(cfg.Registries, ",") != "docker.io,ghcr.io" {
		t.Fatalf("PullConfig = %+v, %v", cfg, err)
	}
	var pf *PullFailure
	if _, _, err := c.PullStart(ctx, admin, "nginx"); !errors.As(err, &pf) || pf.Status != 422 ||
		pf.Code != imagepull.CodeInvalidInput || len(pf.Violations) != 1 || pf.Violations[0].Code != "ref_tag_required" {
		t.Errorf("no tag: %v %+v", err, pf)
	}
	if _, _, err := c.PullStart(ctx, admin, "present:1"); !errors.As(err, &pf) || pf.Status != 409 ||
		pf.Code != imagepull.CodeImagePresent || pf.ImageID == "" {
		t.Errorf("present: %v %+v", err, pf)
	}
	res, created, err := c.PullStart(ctx, admin, "alpine:3.20")
	if err != nil || !created || res.Ref != "docker.io/library/alpine:3.20" {
		t.Fatalf("PullStart = %+v %v %v", res, created, err)
	}
	if st, err := c.PullStatus(ctx, admin, res.JobID); err != nil || st.Outcome != nil || st.Ref != res.Ref {
		t.Errorf("PullStatus = %+v, %v", st, err)
	}
	// P-N11: a foreign user sees 404 for status and cancel.
	if _, err := c.PullStatus(ctx, other, res.JobID); !errors.As(err, &pf) || pf.Status != 404 || pf.Code != "not_found" {
		t.Errorf("foreign status: %v", err)
	}
	if err := c.PullCancel(ctx, other, res.JobID); !errors.As(err, &pf) || pf.Status != 404 {
		t.Errorf("foreign cancel: %v", err)
	}
	if err := c.PullCancel(ctx, admin, res.JobID); err != nil {
		t.Fatalf("PullCancel: %v", err)
	}
	s.Pull.Wait()
	if st, err := c.PullStatus(ctx, admin, res.JobID); err != nil || st.Code != imagepull.CodeCancelled {
		t.Errorf("after cancel = %+v, %v", st, err)
	}
	if _, err := c.PullConfig(ctx, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); !errors.As(err, &pf) || pf.Code != "elevation_required" {
		t.Errorf("config without grant: %v", err)
	}
	if !al.has(imagepull.OpConfig, "denied") {
		t.Error("denied config not audited")
	}
}

// TestPullBodies is P-N12 plus the empty cancel body and the content type.
func TestPullBodies(t *testing.T) {
	s, _ := newPullServer(t)
	sock := startServer(t, s)
	c := NewClient(sock)
	token, err := c.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, ctype, body string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://helper"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	const pullPath = "/v1/docker/images/pull"
	for _, body := range []string{
		`{"ref":"nginx:1","platform":"linux/arm64"}`, `{"ref":"nginx:1","auth":"x"}`, `{"ref":"nginx:1","tag":"2"}`,
		`{"ref":"nginx:1"}{}`, `{"ref":1}`, `{"ref":"` + strings.Repeat("a", 1100) + `"}`,
	} {
		if code := do("POST", pullPath, "application/json", body); code != 400 {
			t.Errorf("body %.40s: %d, want 400", body, code)
		}
	}
	if code := do("POST", pullPath, "text/plain", `{"ref":"nginx:1"}`); code != 415 {
		t.Errorf("text/plain: %d", code)
	}
	if code := do("POST", "/v1/docker/image-pulls/AAAAAAAAAAAAAAAAAAAAAA/cancel", "", "x"); code != 400 {
		t.Errorf("cancel with body: %d", code)
	}
}

// TestPullPollingDoesNotExtend is P-N13 on the helper side: polling config
// and status every second never extends the grant; it ends after 15 min,
// while pull and cancel (use) still extend it.
func TestPullPollingDoesNotExtend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := newPullServer(t)
		h := s.Handler()
		token, ok := s.elevations.issue("admin", time.Now())
		if !ok {
			t.Fatal("no grant")
		}
		cred := &syscall.Ucred{Uid: s.ClientUID}
		get := func(path string) int {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req = req.WithContext(context.WithValue(req.Context(), ctxKey{}, cred))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Code
		}
		status := "/v1/docker/image-pulls/AAAAAAAAAAAAAAAAAAAAAA"
		for i := 1; i <= 16*60; i++ {
			time.Sleep(time.Second)
			cfg, st := get("/v1/docker/images/pull/config"), get(status)
			expired := time.Duration(i)*time.Second >= 15*time.Minute
			if expired && (cfg != 403 || st != 403) {
				t.Fatalf("after %ds: config %d status %d, want 403", i, cfg, st)
			}
			if !expired && (cfg != 200 || st != 404) {
				t.Fatalf("after %ds: config %d status %d, want 200/404", i, cfg, st)
			}
		}
		// use() still extends.
		token2, _ := s.elevations.issue("admin", time.Now())
		time.Sleep(14 * time.Minute)
		if s.elevations.use(token2, time.Now()) != "admin" {
			t.Fatal("use within the idle window")
		}
		time.Sleep(14 * time.Minute)
		if s.elevations.peek(token2, time.Now()) != "admin" {
			t.Error("use() did not extend the grant")
		}
	})
}
