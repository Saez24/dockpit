package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/helperapi"
)

const pullJob = "PPPPPPPPPPPPPPPPPPPPPP"

// fakeClock is a settable clock for auth.Config.Now.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// userBackend accepts alex and bob and issues one grant per user, so the
// fake helper can tell the sessions apart by their bearer (IP-2).
type userBackend struct{}

func (userBackend) Authenticate(_ context.Context, u, p string) (*helperapi.AuthResponse, error) {
	if (u == "alex" || u == "bob") && p == "geheim" {
		return &helperapi.AuthResponse{OK: true, User: u, CanElevate: true}, nil
	}
	return nil, helperapi.ErrInvalidCredentials
}

func (userBackend) Elevate(_ context.Context, u, p string) (string, error) {
	if (u == "alex" || u == "bob") && p == "geheim" {
		return "grant-" + u, nil
	}
	return "", helperapi.ErrInvalidCredentials
}

func (userBackend) DropElevation(context.Context, string) error { return nil }

func runningStatus(id string) string {
	return `{"jobId":"` + id + `","kind":"pull","ref":"docker.io/library/nginx:1","pinnedByDigest":false,"phase":"downloading",` +
		`"outcome":null,"code":"","message":"Image wird geladen.","bytes":{"current":1,"total":2},` +
		`"layers":{"total":1,"done":0,"cached":0},"imageId":null,"repoDigest":null,` +
		`"startedAt":"2026-11-28T14:00:00Z","updatedAt":"2026-11-28T14:00:00Z"}`
}

func doneStatus(id string) string {
	return strings.Replace(strings.Replace(runningStatus(id), `"outcome":null`, `"outcome":"pulled"`, 1), `"phase":"downloading"`, `"phase":"done"`, 1)
}

// pullEnv is an API env with a fake clock, two users and a fake helper.
type pullEnv struct {
	*env
	clock *fakeClock
	logs  *bytes.Buffer
}

func newPullEnv(t *testing.T, helper http.HandlerFunc) *pullEnv {
	t.Helper()
	e := newEnv(t, fakeSetup{})
	clock := &fakeClock{now: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC)}
	logs := &bytes.Buffer{}
	e.srv.audit = audit.New(logs)
	e.srv.auth = auth.New(userBackend{}, e.srv.audit, auth.Config{SecureCookie: true, Now: clock.Now})
	e.srv.edit = helperapi.NewClient(editTestSocket(t, helper))
	e.srv.pullPoll = time.Millisecond
	e.h = e.srv.Handler()
	return &pullEnv{env: e, clock: clock, logs: logs}
}

func (e *pullEnv) loginAs(t *testing.T, user string) *session {
	t.Helper()
	w := e.do("POST", "/api/auth/login", `{"username":"`+user+`","password":"geheim"}`, nil, nil)
	if w.Code != 200 {
		t.Fatalf("login %s: %d", user, w.Code)
	}
	var csrf string
	if i := strings.Index(w.Body.String(), `"csrfToken":"`); i >= 0 {
		csrf = w.Body.String()[i+13:]
		csrf = csrf[:strings.IndexByte(csrf, '"')]
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.CookieName {
			s := &session{cookie: c, csrf: csrf}
			if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
				t.Fatalf("elevate %s: %d", user, w.Code)
			}
			return s
		}
	}
	t.Fatal("no cookie")
	return nil
}

func TestPullRoutes(t *testing.T) {
	var helperCalls []string
	var mu sync.Mutex
	e := newPullEnv(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		helperCalls = append(helperCalls, r.Method+" "+r.URL.Path+" "+string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/docker/images/pull/config":
			io.WriteString(w, `{"enabled":true,"registries":["docker.io","ghcr.io"]}`)
		case "POST /v1/docker/images/pull":
			switch {
			case strings.Contains(string(raw), `"nginx"}`):
				w.WriteHeader(422)
				io.WriteString(w, `{"error":"invalid_input","violations":[{"code":"ref_tag_required","path":"ref"},{"code":"evil","path":"x"}]}`)
			case strings.Contains(string(raw), "Foo"):
				w.WriteHeader(422)
				io.WriteString(w, `{"error":"invalid_input","violations":[{"code":"ref_invalid","path":"ref"}]}`)
			case strings.Contains(string(raw), "present"):
				w.WriteHeader(409)
				io.WriteString(w, `{"error":"image_present","imageId":"sha256:`+strings.Repeat("1", 64)+`"}`)
			case strings.Contains(string(raw), "limited"):
				w.WriteHeader(429)
				io.WriteString(w, `{"error":"rate_limited"}`)
			case strings.Contains(string(raw), "weird"):
				w.WriteHeader(418)
				io.WriteString(w, `{"error":"registry said <script>"}`)
			default:
				w.WriteHeader(202)
				io.WriteString(w, `{"jobId":"`+pullJob+`","ref":"docker.io/library/nginx:1","pinnedByDigest":false}`)
			}
		case "GET /v1/docker/image-pulls/" + pullJob:
			io.WriteString(w, runningStatus(pullJob))
		case "POST /v1/docker/image-pulls/" + pullJob + "/cancel":
			w.WriteHeader(202)
			io.WriteString(w, `{}`)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not_found"}`)
		}
	})
	check := func(method, path, body string, hdr map[string]string, s *session, want int, code string) string {
		t.Helper()
		w := e.do(method, path, body, hdr, s)
		if w.Code != want || (code != "" && errCode(t, w) != code) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: %d %s, want %d %s", method, path, w.Code, w.Body, want, code)
		}
		return w.Body.String()
	}
	const pull = "/api/docker/images/pull"
	plain := e.login(t) // alex without elevation (fakeBackend replaced: login works for alex)
	check("GET", pull+"/config", "", nil, nil, 401, "unauthorized")
	check("GET", pull+"/config", "", nil, plain, 403, "elevation_required")
	s := e.loginAs(t, "alex")
	if b := check("GET", pull+"/config", "", nil, s, 200, ""); !strings.Contains(b, `"enabled":true`) {
		t.Errorf("config = %s", b)
	}
	check("POST", pull, `{"ref":"nginx:1"}`, map[string]string{"X-CSRF-Token": ""}, s, 403, "forbidden")
	check("POST", pull, `{"ref":"nginx:1"}`, map[string]string{"Origin": "https://evil.example"}, s, 403, "forbidden")
	// P-N12 and strict decoding.
	for _, body := range []string{`{"ref":"nginx:1","platform":"x"}`, `{"ref":"nginx:1","auth":"x"}`, `{"ref":"nginx:1","tag":"x"}`,
		`{"ref":"a"}{}`, `{"ref":"` + strings.Repeat("a", 1100) + `"}`} {
		check("POST", pull, body, nil, s, 400, "invalid_input")
	}
	check("POST", pull, `{"ref":"nginx:1"}`, map[string]string{"Content-Type": "text/plain"}, s, 415, "unsupported_media_type")
	if b := check("POST", pull, `{"ref":"nginx"}`, nil, s, 422, "invalid_input"); !strings.Contains(b, "ref_tag_required") || strings.Contains(b, "evil") {
		t.Errorf("violations = %s", b)
	}
	check("POST", pull, `{"ref":"Foo/x:1"}`, nil, s, 422, "invalid_input")
	if b := check("POST", pull, `{"ref":"present:1"}`, nil, s, 409, "image_present"); !strings.Contains(b, `"imageId":"sha256:111`) {
		t.Errorf("image_present = %s", b)
	}
	w := e.do("POST", pull, `{"ref":"limited:1"}`, nil, s)
	if w.Code != 429 || w.Header().Get("Retry-After") != "10" {
		t.Errorf("rate limited: %d %v", w.Code, w.Header())
	}
	if b := check("POST", pull, `{"ref":"weird:1"}`, nil, s, 500, "internal"); strings.Contains(b, "script") {
		t.Errorf("raw helper code leaked: %s", b)
	}
	if b := check("POST", pull, `{"ref":"nginx:1"}`, nil, s, 202, ""); !strings.Contains(b, pullJob) {
		t.Errorf("start = %s", b)
	}
	check("GET", pull+"/"+pullJob, "", nil, s, 200, "")
	check("GET", pull+"/bad", "", nil, s, 400, "bad_request")
	check("POST", pull+"/"+pullJob+"/cancel", "x", nil, s, 400, "invalid_input")
	check("POST", pull+"/"+pullJob+"/cancel", "", nil, s, 202, "")

	logs := e.logs.String()
	for _, want := range []string{`"audit":"docker_image_pull_start","user":"alex"`, `"outcome":"started"`,
		`"ref":"docker.io/library/nginx:1"`, `"audit":"docker_image_pull_cancel"`, `"audit":"docker_image_pull_config","user":"alex"`,
		`"code":"ref_tag_required"`, `"ref":"nginx"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit lacks %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "Foo") || strings.Contains(logs, "grant-") {
		t.Errorf("raw input or bearer in audit:\n%s", logs)
	}
	// The helper received a newly serialised body.
	mu.Lock()
	defer mu.Unlock()
	for _, c := range helperCalls {
		if strings.HasPrefix(c, "POST /v1/docker/images/pull ") && !strings.HasPrefix(strings.TrimPrefix(c, "POST /v1/docker/images/pull "), `{"ref":`) {
			t.Errorf("helper body %q", c)
		}
	}
}

// TestPullPollingExpires is P-N13 in dockpitd: status polls and a stream
// every second never extend the elevation; after 15 min the status route
// answers 403 and the stream ends with event error elevation_required,
// while pull keeps extending it.
func TestPullPollingExpires(t *testing.T) {
	var clockRef atomic.Pointer[fakeClock]
	e := newPullEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/docker/images/pull" {
			w.WriteHeader(202)
			io.WriteString(w, `{"jobId":"`+pullJob+`","ref":"docker.io/library/nginx:1","pinnedByDigest":false}`)
			return
		}
		if c := clockRef.Load(); c != nil {
			c.add(time.Second) // one poll per second
		}
		io.WriteString(w, runningStatus(pullJob))
	})
	s := e.loginAs(t, "alex")
	status := "/api/docker/images/pull/" + pullJob
	for i := 1; i <= 16*60; i++ {
		e.clock.add(time.Second)
		w := e.do("GET", status, "", nil, s)
		expired := time.Duration(i)*time.Second >= 15*time.Minute
		if expired != (w.Code == 403) {
			t.Fatalf("after %ds: status %d", i, w.Code)
		}
	}
	// Pull extends: elevate again, start a pull after 14 min, still elevated 14 min later.
	s = e.loginAs(t, "alex")
	e.clock.add(14 * time.Minute)
	if w := e.do("POST", "/api/docker/images/pull", `{"ref":"nginx:1"}`, nil, s); w.Code != 202 {
		t.Fatalf("pull: %d", w.Code)
	}
	e.clock.add(14 * time.Minute)
	if w := e.do("GET", status, "", nil, s); w.Code != 200 {
		t.Fatalf("status after extension by pull: %d", w.Code)
	}
	// Stream: the fake helper advances the clock one second per poll.
	s = e.loginAs(t, "alex")
	clockRef.Store(e.clock)
	w := e.do("GET", status+"/stream", "", nil, s)
	body := w.Body.String()
	if w.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(body, "event: status\n") ||
		!strings.HasSuffix(body, "event: error\ndata: {\"error\":\"elevation_required\"}\n\n") {
		t.Fatalf("stream = %.300s ... %s", body, body[max(0, len(body)-200):])
	}
	if n := strings.Count(body, "event: status"); n != 1 {
		t.Errorf("status events = %d, want 1 (only on change)", n)
	}
}

// TestPullStreamOwnBearer is P-N14 (IP-2): two sessions of different
// users stream the same job; each poll carries the bearer of its own
// session and only the starter receives the status.
func TestPullStreamOwnBearer(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]int{}
	polls := 0
	e := newPullEnv(t, func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		seen[token]++
		polls++
		n := polls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if token != "grant-alex" {
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not_found"}`)
			return
		}
		if n >= 3 {
			io.WriteString(w, doneStatus(pullJob))
			return
		}
		io.WriteString(w, runningStatus(pullJob))
	})
	alex, bob := e.loginAs(t, "alex"), e.loginAs(t, "bob")
	path := "/api/docker/images/pull/" + pullJob + "/stream"
	a := e.do("GET", path, "", nil, alex).Body.String()
	b := e.do("GET", path, "", nil, bob).Body.String()
	if !strings.Contains(a, "event: status\n") || !strings.Contains(a, "event: done\n") || !strings.Contains(a, `"outcome":"pulled"`) {
		t.Errorf("starter stream = %s", a)
	}
	if strings.Contains(b, "event: status") || !strings.Contains(b, `event: error`+"\n"+`data: {"error":"not_found"}`) {
		t.Errorf("foreign stream = %s", b)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen["grant-alex"] == 0 || seen["grant-bob"] != 1 {
		t.Errorf("bearers seen = %v", seen)
	}
}

func TestPullStreamLimits(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	e := newPullEnv(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, runningStatus(pullJob))
	})
	s := e.loginAs(t, "alex")
	var releases []func()
	for range pullStreamsPerSession {
		rel, ok := e.srv.pullStreams.acquire(auth.SessionID(context.Background()) + "x")
		if !ok {
			t.Fatal("acquire")
		}
		releases = append(releases, rel)
	}
	if _, ok := e.srv.pullStreams.acquire("x"); ok {
		t.Error("third stream of a session accepted")
	}
	for _, r := range releases {
		r()
	}
	for i := range pullStreamsTotal {
		if _, ok := e.srv.pullStreams.acquire(string(rune('a' + i))); !ok {
			t.Fatalf("stream %d refused", i)
		}
	}
	w := e.do("GET", "/api/docker/images/pull/"+pullJob+"/stream", "", nil, s)
	if w.Code != 503 || errCode(t, w) != "too_many_streams" {
		t.Errorf("ninth stream: %d %s", w.Code, w.Body)
	}
}
