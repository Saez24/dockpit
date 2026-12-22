package imagepull

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Saez24/dockpit/internal/registryauth"
)

// Stream fixtures are PRELIMINARY: derived from the API v1.44 definitions,
// not from a VM recording (see testdata/README.md, spec §14).
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const (
	testUser   = "admin"
	testImgID  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testDigest = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	gib        = uint64(1) << 30
)

// fakeEngine is an in-memory Docker engine for pulls.
type fakeEngine struct {
	mu       sync.Mutex
	version  Version
	info     Info
	images   map[string]Image
	pulled   Image // stored under the canonical name when a stream ends
	stream   func(ctx context.Context) (io.ReadCloser, error)
	creates  []string // fromImage|tag
	auths    []string // X-Registry-Auth per create
	inspects []string
	pullCtx  context.Context
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{
		version: Version{APIVersion: "1.45", MinAPIVersion: "1.24", Os: "linux", Arch: "amd64"},
		info:    Info{DockerRootDir: "/var/lib/docker", Driver: "overlay2", RegistryConfig: &RegistryConfig{}},
		images:  map[string]Image{},
		pulled:  Image{ID: testImgID, Os: "linux", Architecture: "amd64"},
	}
}

func (e *fakeEngine) Version(context.Context) (Version, error) { return e.version, nil }
func (e *fakeEngine) Info(context.Context) (Info, error)       { return e.info, nil }

func (e *fakeEngine) ImageInspect(_ context.Context, canonical string) (Image, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.inspects = append(e.inspects, canonical)
	img, ok := e.images[canonical]
	if !ok {
		return Image{}, ErrNotFound
	}
	return img, nil
}

func (e *fakeEngine) ImageCreate(ctx context.Context, fromImage, tag string, auth registryauth.Secret) (io.ReadCloser, error) {
	e.mu.Lock()
	e.auths = append(e.auths, auth.Reveal())
	e.creates = append(e.creates, fromImage+"|"+tag)
	e.pullCtx = ctx
	stream := e.stream
	e.mu.Unlock()
	if stream == nil {
		return io.NopCloser(strings.NewReader("")), nil
	}
	return stream(ctx)
}

func (e *fakeEngine) createCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.creates)
}

// finish stores the pulled image like dockerd at the end of a stream.
func (e *fakeEngine) finish(canonical string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pulled.ID != "" {
		e.images[canonical] = e.pulled
	}
}

// fixedStream returns data as the stream and stores the image at EOF.
func (e *fakeEngine) fixedStream(canonical string, data []byte) {
	e.stream = func(context.Context) (io.ReadCloser, error) {
		return &eofHook{r: bytes.NewReader(data), at: func() { e.finish(canonical) }}, nil
	}
}

type eofHook struct {
	r    io.Reader
	at   func()
	once sync.Once
}

func (h *eofHook) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if err == io.EOF {
		h.once.Do(h.at)
	}
	return n, err
}
func (h *eofHook) Close() error { return nil }

// chanStream delivers lines from a channel until it is closed or ctx ends,
// like a pull connection that closes when the request is cancelled.
type chanStream struct {
	ctx   context.Context
	lines <-chan string
	buf   []byte
}

func (c *chanStream) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		select {
		case <-c.ctx.Done():
			return 0, c.ctx.Err()
		case l, ok := <-c.lines:
			if !ok {
				return 0, io.EOF
			}
			c.buf = []byte(l + "\r\n")
		}
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}
func (c *chanStream) Close() error { return nil }

// fakeSpace is a settable file system per directory.
type fakeSpace struct {
	mu     sync.Mutex
	stats  map[string]FSStat
	opened []string
}

func newFakeSpace() *fakeSpace {
	return &fakeSpace{stats: map[string]FSStat{"/var/lib/docker": {Avail: 100 * gib, Size: 200 * gib}}}
}

func (f *fakeSpace) set(path string, st FSStat) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stats[path] = st
}

func (f *fakeSpace) OpenDir(path string) (Dir, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.stats[path]; !ok {
		return nil, os.ErrNotExist
	}
	f.opened = append(f.opened, path)
	return &fakeDir{f: f, path: path}, nil
}

type fakeDir struct {
	f    *fakeSpace
	path string
}

func (d *fakeDir) Statfs() (FSStat, error) {
	d.f.mu.Lock()
	defer d.f.mu.Unlock()
	return d.f.stats[d.path], nil
}
func (d *fakeDir) Close() error { return nil }

// auditLog records audit events.
type auditLog struct {
	mu  sync.Mutex
	evs []AuditEvent
}

func (a *auditLog) add(ev AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evs = append(a.evs, ev)
}

func (a *auditLog) all() []AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]AuditEvent(nil), a.evs...)
}

func (a *auditLog) last(op string) (AuditEvent, bool) {
	evs := a.all()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Operation == op {
			return evs[i], true
		}
	}
	return AuditEvent{}, false
}

var defaultRegistries = []string{"docker.io", "ghcr.io", "lscr.io", "quay.io"}

// newTestService returns a started service; the returned cancel acts like
// a helper shutdown.
func newTestService(t *testing.T, e *fakeEngine, sp *fakeSpace) (*Service, *auditLog, context.CancelFunc) {
	t.Helper()
	regs := append([]string(nil), defaultRegistries...)
	al := &auditLog{}
	s := &Service{Engine: e, Space: sp, Registries: &regs, Log: slog.New(slog.DiscardHandler), Audit: al.add}
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	t.Cleanup(func() { cancel(); s.Wait() })
	return s, al, cancel
}
