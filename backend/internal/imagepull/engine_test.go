package imagepull

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// fakeDockerd serves the pull endpoints on a Unix socket and records every
// raw request URI and the headers of the create call.
type fakeDockerd struct {
	mu      sync.Mutex
	uris    []string
	headers []http.Header
	bodies  []int
}

func (d *fakeDockerd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	d.mu.Lock()
	d.uris = append(d.uris, r.Method+" "+r.RequestURI)
	d.headers = append(d.headers, r.Header.Clone())
	d.bodies = append(d.bodies, len(body))
	d.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1.44/images/create":
		if r.URL.Query().Get("fromImage") == "docker.io/library/missing" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"pull access denied for missing"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"status\":\"Pulling from library/alpine\",\"id\":\"3.20\"}\r\n")
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1.44/images/"):
		if strings.Contains(r.URL.Path, "absent") {
			http.Error(w, `{"message":"no such image"}`, http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"Id":"`+testImgID+`","Os":"linux","Architecture":"amd64"}`)
	case r.URL.Path == "/v1.44/version":
		_, _ = io.WriteString(w, `{"ApiVersion":"1.45","MinAPIVersion":"1.24","Os":"linux","Arch":"amd64"}`)
	case r.URL.Path == "/v1.44/info":
		_, _ = io.WriteString(w, `{"DockerRootDir":"/var/lib/docker","DriverStatus":[["driver-type","io.containerd.snapshotter.v1"]],`+
			`"RegistryConfig":{"IndexConfigs":{"docker.io":{"Name":"docker.io","Secure":true}}}}`)
	default:
		http.NotFound(w, r)
	}
}

func startDockerd(t *testing.T) (*fakeDockerd, *HTTPEngine) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDockerd{}
	hs := &http.Server{Handler: d, ReadHeaderTimeout: time.Second}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	return d, NewHTTPEngine(sock)
}

// TestHTTPEngineRequests is P-N3: tag never empty, fromImage without tag
// or digest, no platform, no X-Registry-Auth, empty body, no proxy.
func TestHTTPEngineRequests(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	d, e := startDockerd(t)
	ctx := t.Context()
	for _, tr := range []*http.Client{e.client, e.pull} {
		if tr.Transport.(*http.Transport).Proxy != nil {
			t.Error("transport has a proxy function")
		}
		if tr.CheckRedirect == nil {
			t.Error("redirects not disabled")
		}
	}
	if e.pull.Timeout != 0 || e.pull.Transport.(*http.Transport).ResponseHeaderTimeout != 60*time.Second {
		t.Error("pull client timeouts")
	}
	v, err := e.Version(ctx)
	if err != nil || v.Os != "linux" || v.Arch != "amd64" || !apiOK(v) {
		t.Fatalf("Version = %+v, %v", v, err)
	}
	info, err := e.Info(ctx)
	if err != nil || !info.containerdStore() || !info.RegistryConfig.IndexConfigs["docker.io"].Secure {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, ref := range []string{"nginx:1.27", "ghcr.io/a/b:latest", "nginx:1@" + digest, "a__b/c-d:x_y"} {
		p, vs := dockeredit.NormalizePullRef(ref, defaultRegistries)
		if len(vs) > 0 {
			t.Fatalf("%s: %v", ref, vs)
		}
		body, err := e.ImageCreate(ctx, p.FromImage, p.DockerTag, registryauth.Secret{})
		if err != nil {
			t.Fatalf("ImageCreate(%s): %v", ref, err)
		}
		_, _ = io.Copy(io.Discard, body)
		body.Close()
		if _, err := e.ImageInspect(ctx, p.Canonical); err != nil {
			t.Fatalf("ImageInspect(%s): %v", p.Canonical, err)
		}
	}
	if _, err := e.ImageInspect(ctx, "docker.io/library/absent:1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing image: %v", err)
	}
	_, err = e.ImageCreate(ctx, "docker.io/library/missing", "1", registryauth.Secret{})
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 404 || classify(he.Message) != CodeImageNotFound {
		t.Errorf("create 404: %v", err)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	creates := 0
	for i, uri := range d.uris {
		if !strings.HasPrefix(uri, "POST ") {
			continue
		}
		creates++
		u := strings.TrimPrefix(uri, "POST ")
		_, q, _ := strings.Cut(u, "?")
		params := strings.Split(q, "&")
		if len(params) != 2 || !strings.HasPrefix(params[0], "fromImage=") || !strings.HasPrefix(params[1], "tag=") || params[1] == "tag=" {
			t.Errorf("create query %q", q)
		}
		from := strings.TrimPrefix(params[0], "fromImage=")
		from = strings.ReplaceAll(from, "%2F", "/")
		if strings.ContainsAny(from[strings.LastIndexByte(from, '/')+1:], ":@") || strings.Contains(from, "%3A") || strings.Contains(from, "%40") {
			t.Errorf("fromImage carries a tag or digest: %q", from)
		}
		if d.headers[i].Get("X-Registry-Auth") != "" || d.bodies[i] != 0 || strings.Contains(q, "platform") {
			t.Errorf("create request %q carries auth, platform or a body", uri)
		}
	}
	if creates != 5 {
		t.Errorf("creates = %d", creates)
	}
}

// TestHTTPEngineUnsafeParams is P-N3a: unsafe values never reach dockerd.
func TestHTTPEngineUnsafeParams(t *testing.T) {
	d, e := startDockerd(t)
	ctx := t.Context()
	bad := []string{"", "a?b", "a&b", "a#b", "a%2fb", "a/../b", "a/%2e%2e/b", "a/b..c", "A/b", "a b", "a\nb"}
	for _, v := range bad {
		if _, err := e.ImageCreate(ctx, "docker.io/library/nginx", v, registryauth.Secret{}); !errors.Is(err, ErrUnsafeParam) {
			t.Errorf("ImageCreate tag %q: %v", v, err)
		}
		if _, err := e.ImageCreate(ctx, v, "1", registryauth.Secret{}); !errors.Is(err, ErrUnsafeParam) {
			t.Errorf("ImageCreate fromImage %q: %v", v, err)
		}
		if _, err := e.ImageInspect(ctx, v); !errors.Is(err, ErrUnsafeParam) {
			t.Errorf("ImageInspect %q: %v", v, err)
		}
	}
	if _, err := e.ImageCreate(ctx, "docker.io/library/nginx:1", "1", registryauth.Secret{}); !errors.Is(err, ErrUnsafeParam) {
		t.Errorf("fromImage with tag: %v", err)
	}
	// P-N3a end to end: the service never sends such input either.
	for _, ref := range []string{"nginx:1?x", "nginx:1&a=b", "nginx:1#x", "nginx%2e:1", "ghcr.io/../a:1", "%2e%2e/a:1", "a/../b:1", "nginx:1..2"} {
		if _, vs := dockeredit.NormalizePullRef(ref, defaultRegistries); len(vs) == 0 {
			t.Errorf("NormalizePullRef(%q) accepted", ref)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.uris) != 0 {
		t.Errorf("dockerd received %v", d.uris)
	}
}

func TestHTTPEngineCancelClosesStream(t *testing.T) {
	block := make(chan struct{})
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	hs := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(closed) // the daemon sees the closed connection and aborts the pull
		case <-block:
		}
	})}
	go hs.Serve(ln)
	t.Cleanup(func() { close(block); hs.Close() })
	e := NewHTTPEngine(sock)
	ctx, cancel := context.WithCancel(t.Context())
	body, err := e.ImageCreate(ctx, "docker.io/library/nginx", "1", registryauth.Secret{})
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	cancel()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not close the pull connection")
	}
}

func TestClassify(t *testing.T) {
	// Order matters: rate limit before "denied", not_found before platform.
	tests := map[string]string{
		"TOOMANYREQUESTS":                 CodeRegistryRateLimited,
		"denied: rate limit exceeded":     CodeRegistryRateLimited,
		"unauthorized: authentication":    CodeImageNotFound,
		"image platform not found":        CodeImageNotFound,
		"requested platform unsupported":  CodePlatformUnavailable,
		"tls: failed to verify":           CodeRegistryUnreachable,
		"context deadline exceeded":       CodeRegistryUnreachable,
		"":                                CodePullFailed,
		"no space left on device (write)": CodeInsufficientSpace,
	}
	for in, want := range tests {
		if got := classify(in); got != want {
			t.Errorf("classify(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sanitize("a\x1b[31mbä" + strings.Repeat("x", 600)); len(got) != 512 || strings.ContainsAny(got, "\x1bä") {
		t.Errorf("sanitize = %q", got)
	}
}

// The X-Registry-Auth value goes unchanged with POST /images/create.
func TestHTTPEngineRegistryAuth(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	got := map[string]string{}
	hs := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got[r.URL.Path] = r.Header.Get("X-Registry-Auth")
		_, _ = io.WriteString(w, "{}")
	})}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	e := NewHTTPEngine(sock)
	body, err := e.ImageCreate(t.Context(), "ghcr.io/a/b", "1", registryauth.NewSecret("aGVhZGVy"))
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	if _, err := e.Info(t.Context()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["/v1.44/images/create"] != "aGVhZGVy" || got["/v1.44/info"] != "" {
		t.Errorf("headers = %v", got)
	}
}
