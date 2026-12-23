package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

func hex64(c string) string { return strings.Repeat(c, 64) }

var (
	imgOld    = "sha256:" + hex64("1")
	imgNew    = "sha256:" + hex64("2")
	digestOld = "sha256:" + hex64("a")
	digestNew = "sha256:" + hex64("b")
)

const nginx = "docker.io/library/nginx:latest"

type fakeContainer struct {
	id, name, ref, image string
	labels               map[string]string
	state                map[string]any // "State" of the inspect answer
}

type fakeImage struct {
	ID          string   `json:"Id"`
	RepoDigests []string `json:"RepoDigests"`
}

type query struct {
	ref string
	at  time.Time
}

// fakeEngine is an in-memory Docker engine that counts registry queries.
type fakeEngine struct {
	mu         sync.Mutex
	version    dockeredit.VersionInfo
	containers []fakeContainer
	images     map[string]fakeImage // by ID and by reference
	config     RegistryConfig
	queries    []query
	logins     []string // ref|X-Registry-Auth of authenticated queries
	// answer decides a registry query; nil answers digestNew.
	answer  func(ctx context.Context, ref string) (string, error)
	listErr error
	lists   int
	// containerd is the image store, storeErr makes it unclear.
	containerd bool
	storeErr   error
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{version: dockeredit.VersionInfo{APIVersion: "1.45", MinAPIVersion: "1.24"},
		images: map[string]fakeImage{}}
}

// add puts a container that runs image with the given RepoDigests; ref
// points to the same image.
func (e *fakeEngine) add(name, ref, imageID string, repoDigests ...string) {
	id := fmt.Sprintf("%064x", len(e.containers)+1)
	e.containers = append(e.containers, fakeContainer{id: id, name: name, ref: ref, image: imageID})
	img := fakeImage{ID: imageID, RepoDigests: repoDigests}
	e.images[imageID] = img
	full := ref
	if !hasTag(full) {
		full += ":latest"
	}
	if p, code := dockeredit.ParsePullRef(full); code == "" {
		e.images[p.Canonical] = img
	}
}

func (e *fakeEngine) Version(context.Context) (dockeredit.VersionInfo, error) { return e.version, nil }

func (e *fakeEngine) ContainerList(context.Context) ([]dockeredit.ContainerSummary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lists++
	if e.listErr != nil {
		return nil, e.listErr
	}
	var out []dockeredit.ContainerSummary
	for _, c := range e.containers {
		out = append(out, dockeredit.ContainerSummary{ID: c.id})
	}
	return out, nil
}

func (e *fakeEngine) ContainerInspect(_ context.Context, id string, _ bool) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.containers {
		if c.id == id {
			doc := map[string]any{"Id": c.id, "Name": "/" + c.name, "Image": c.image,
				"Config": map[string]any{"Image": c.ref, "Labels": c.labels}}
			if c.state != nil {
				doc["State"] = c.state
			}
			return json.Marshal(doc)
		}
	}
	return nil, dockeredit.ErrNotFound
}

func (e *fakeEngine) ImageInspect(_ context.Context, ref string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	img, ok := e.images[ref]
	if !ok {
		return nil, dockeredit.ErrNotFound
	}
	return json.Marshal(img)
}

func (e *fakeEngine) RegistryInfo(context.Context) (RegistryConfig, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.config, nil
}

func (e *fakeEngine) ContainerdStore(context.Context) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.containerd, e.storeErr
}

func (e *fakeEngine) DistributionInspect(ctx context.Context, ref string, auth registryauth.Secret) (string, error) {
	e.mu.Lock()
	e.queries = append(e.queries, query{ref, time.Now()})
	if v := auth.Reveal(); v != "" {
		e.logins = append(e.logins, ref+"|"+v)
	}
	answer := e.answer
	e.mu.Unlock()
	if answer == nil {
		return digestNew, nil
	}
	return answer(ctx, ref)
}

func (e *fakeEngine) asked() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, q := range e.queries {
		out = append(out, q.ref)
	}
	return out
}

type auditLog struct {
	mu  sync.Mutex
	evs []AuditEvent
}

func (a *auditLog) add(ev AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evs = append(a.evs, ev)
}

func (a *auditLog) last(op string) AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ev := range slices.Backward(a.evs) {
		if ev.Operation == op {
			return ev
		}
	}
	return AuditEvent{}
}

func testPolicy(hours int, registries ...string) *dockeredit.Policy {
	p := &dockeredit.Policy{Registries: &registries}
	if hours > 0 {
		p.UpdateCheck = &dockeredit.UpdateCheckPolicy{IntervalHours: hours}
	}
	return p
}

type env struct {
	*Service
	engine *fakeEngine
	audit  *auditLog
	dir    string
}

func newEnv(t *testing.T, e *fakeEngine, p *dockeredit.Policy, dir string) env {
	t.Helper()
	if dir == "" {
		dir = filepath.Join(t.TempDir(), "state")
	}
	al := &auditLog{}
	s := New(Config{Engine: e, Policy: p, StateDir: dir, Log: slog.New(slog.DiscardHandler), Audit: al.add})
	return env{Service: s, engine: e, audit: al, dir: dir}
}

func defaultPolicy() *dockeredit.Policy { return testPolicy(24, "docker.io", "ghcr.io") }

func (v env) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(v.dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (v env) list(t *testing.T) *List {
	t.Helper()
	l, err := v.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// one returns the list entry of the container name.
func (v env) one(t *testing.T, name string) Container {
	t.Helper()
	for _, c := range v.list(t).Containers {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("container %q not listed", name)
	return Container{}
}

// asked before: only a reference a run has asked is queried for a preview.
func (v env) seed(refs ...string) {
	for _, r := range refs {
		v.store(r, "", CodeTimeout)
	}
}

func errCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}
