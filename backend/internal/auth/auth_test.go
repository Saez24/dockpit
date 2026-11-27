package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/helperapi"
)

type fakeBackend struct{}

var errDown = errors.New("helper down")

func (fakeBackend) Authenticate(_ context.Context, u, p string) (*helperapi.AuthResponse, error) {
	if p == "helper-busy" {
		return nil, helperapi.ErrRateLimited
	}
	if u == "down" {
		return nil, errDown
	}
	if u == "alex" && p == "geheim" {
		return &helperapi.AuthResponse{OK: true, User: u, CanElevate: true}, nil
	}
	return nil, helperapi.ErrInvalidCredentials
}

func (fakeBackend) Elevate(_ context.Context, u, p string) (string, error) {
	if p == "helper-busy" {
		return "", helperapi.ErrRateLimited
	}
	if u == "alex" && p == "geheim" {
		return "helper-token", nil
	}
	return "", helperapi.ErrInvalidCredentials
}

func (fakeBackend) DropElevation(context.Context, string) error { return nil }

type env struct {
	m      *Manager
	h      http.Handler
	now    time.Time
	remote string
}

func setup(t *testing.T) *env {
	return setupCfg(t, Config{})
}

func setupCfg(t *testing.T, cfg Config) *env {
	t.Helper()
	e := &env{now: time.Unix(1_700_000_000, 0), remote: "10.0.0.5:4242"}
	cfg.Now = func() time.Time { return e.now }
	e.m = New(fakeBackend{}, audit.New(io.Discard), cfg)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login", e.m.Login)
	prot := http.NewServeMux()
	prot.HandleFunc("GET /me", e.m.Me)
	prot.HandleFunc("POST /act", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	prot.Handle("POST /admin", e.m.RequireElevated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ElevationTokenFrom(r.Context()) != "helper-token" {
			t.Error("missing helper token on elevated request")
		}
		w.WriteHeader(204)
	})))
	prot.HandleFunc("GET /valid", func(w http.ResponseWriter, r *http.Request) {
		if !e.m.SessionValid(r.Context()) {
			w.WriteHeader(410)
		}
	})
	prot.HandleFunc("POST /elevate", e.m.Elevate)
	prot.HandleFunc("POST /drop", e.m.DropElevation)
	prot.HandleFunc("POST /logout", e.m.Logout)
	mux.Handle("/", e.m.Require(prot))
	e.h = mux
	return e
}

func (e *env) do(method, path, body string, hdr map[string]string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = e.remote
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func (e *env) login(t *testing.T) (*http.Cookie, string) {
	w := e.do("POST", "/login", `{"username":"alex","password":"geheim"}`, nil, nil)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	var c *http.Cookie
	for _, x := range w.Result().Cookies() {
		if x.Name == CookieName {
			c = x
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie unsicher: %+v", c)
	}
	var me struct {
		CSRF string `json:"csrfToken"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil || me.CSRF == "" {
		t.Fatalf("csrfToken fehlt: %v %s", err, w.Body)
	}
	return c, me.CSRF
}

func TestLoginAndAccess(t *testing.T) {
	e := setup(t)
	if w := e.do("GET", "/me", "", nil, nil); w.Code != 401 {
		t.Fatalf("ohne Session erwartet 401, war %d", w.Code)
	}
	c, _ := e.login(t)
	if w := e.do("GET", "/me", "", nil, c); w.Code != 200 {
		t.Fatalf("mit Session erwartet 200, war %d", w.Code)
	}
}

func TestWrongPassword(t *testing.T) {
	e := setup(t)
	if w := e.do("POST", "/login", `{"username":"alex","password":"falsch"}`, nil, nil); w.Code != 401 {
		t.Fatalf("erwartet 401, war %d", w.Code)
	}
}

func TestCSRF(t *testing.T) {
	e := setup(t)
	c, tok := e.login(t)
	if w := e.do("POST", "/act", "", nil, c); w.Code != 403 {
		t.Fatalf("ohne CSRF-Token erwartet 403, war %d", w.Code)
	}
	if w := e.do("POST", "/act", "", map[string]string{"X-CSRF-Token": "falsch"}, c); w.Code != 403 {
		t.Fatalf("falsches Token erwartet 403, war %d", w.Code)
	}
	if w := e.do("POST", "/act", "", map[string]string{"X-CSRF-Token": tok, "Origin": "https://evil.example"}, c); w.Code != 403 {
		t.Fatalf("fremder Origin erwartet 403, war %d", w.Code)
	}
	if w := e.do("POST", "/act", "", map[string]string{"X-CSRF-Token": tok}, c); w.Code != 204 {
		t.Fatalf("gültig erwartet 204, war %d", w.Code)
	}
}

func TestLoginOriginCheck(t *testing.T) {
	e := setup(t)
	w := e.do("POST", "/login", `{"username":"alex","password":"geheim"}`, map[string]string{"Origin": "https://evil.example"}, nil)
	if w.Code != 403 {
		t.Fatalf("erwartet 403, war %d", w.Code)
	}
}

func TestRateLimit(t *testing.T) {
	e := setup(t)
	for i := range 5 {
		if w := e.do("POST", "/login", `{"username":"alex","password":"x"}`, nil, nil); w.Code != 401 {
			t.Fatalf("Versuch %d: %d", i, w.Code)
		}
	}
	// Jetzt gesperrt - selbst mit richtigem Passwort.
	w := e.do("POST", "/login", `{"username":"alex","password":"geheim"}`, nil, nil)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("erwartet 429 mit Retry-After, war %d", w.Code)
	}
	e.now = e.now.Add(16 * time.Minute)
	if w := e.do("POST", "/login", `{"username":"alex","password":"geheim"}`, nil, nil); w.Code != 200 {
		t.Fatalf("nach Ablauf erwartet 200, war %d", w.Code)
	}
}

func TestSessionExpiry(t *testing.T) {
	e := setup(t)
	c, _ := e.login(t)
	e.now = e.now.Add(31 * time.Minute) // Idle-Timeout
	if w := e.do("GET", "/me", "", nil, c); w.Code != 401 {
		t.Fatalf("Idle-Timeout erwartet 401, war %d", w.Code)
	}
	c, _ = e.login(t)
	for range 26 { // aktiv bleiben, aber 12h-Maximum überschreiten
		e.now = e.now.Add(29 * time.Minute)
		_ = e.do("GET", "/me", "", nil, c)
	}
	if w := e.do("GET", "/me", "", nil, c); w.Code != 401 {
		t.Fatalf("Max-Lifetime erwartet 401, war %d", w.Code)
	}
}

func TestLogoutInvalidates(t *testing.T) {
	e := setup(t)
	c, tok := e.login(t)
	if w := e.do("POST", "/logout", "", map[string]string{"X-CSRF-Token": tok}, c); w.Code != 204 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := e.do("GET", "/me", "", nil, c); w.Code != 401 {
		t.Fatalf("nach Logout erwartet 401, war %d", w.Code)
	}
}

func TestHelperRateLimit(t *testing.T) {
	e := setup(t)
	assertLimited := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" ||
			!strings.Contains(w.Body.String(), "rate_limited") {
			t.Fatalf("helper busy: status %d, Retry-After %q, body %s", w.Code, w.Header().Get("Retry-After"), w.Body)
		}
	}
	assertLimited(e.do("POST", "/login", `{"username":"alex","password":"helper-busy"}`, nil, nil))
	cookie, csrf := e.login(t)
	headers := map[string]string{"X-CSRF-Token": csrf}
	assertLimited(e.do("POST", "/elevate", `{"password":"helper-busy"}`, headers, cookie))
	if w := e.do("POST", "/elevate", `{"password":"geheim"}`, headers, cookie); w.Code != http.StatusOK {
		t.Fatalf("elevation after helper overload: %d %s", w.Code, w.Body)
	}
}

func TestElevation(t *testing.T) {
	e := setup(t)
	c, tok := e.login(t)
	h := map[string]string{"X-CSRF-Token": tok}
	// ohne Erhöhung: 403 mit klarem Fehlercode
	w := e.do("POST", "/admin", "", h, c)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "elevation_required") {
		t.Fatalf("erwartet 403 elevation_required, war %d %s", w.Code, w.Body)
	}
	// falsches Passwort
	if w := e.do("POST", "/elevate", `{"password":"falsch"}`, h, c); w.Code != 401 {
		t.Fatalf("falsches Passwort erwartet 401, war %d", w.Code)
	}
	if w := e.do("POST", "/admin", "", h, c); w.Code != 403 {
		t.Fatalf("weiterhin 403 erwartet, war %d", w.Code)
	}
	// richtiges Passwort
	w = e.do("POST", "/elevate", `{"password":"geheim"}`, h, c)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"elevated":true`) {
		t.Fatalf("elevate: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/admin", "", h, c); w.Code != 204 {
		t.Fatalf("erhöht erwartet 204, war %d", w.Code)
	}
	// gleitende Verlängerung: aktiv bleiben über die TTL hinaus
	for i := range 4 {
		e.now = e.now.Add(10 * time.Minute)
		if w := e.do("POST", "/admin", "", h, c); w.Code != 204 {
			t.Fatalf("Schritt %d: erwartet 204, war %d", i, w.Code)
		}
	}
	// Inaktivität: nach 16 Minuten wieder eingeschränkt
	e.now = e.now.Add(16 * time.Minute)
	if w := e.do("POST", "/admin", "", h, c); w.Code != 403 {
		t.Fatalf("nach Ablauf erwartet 403, war %d", w.Code)
	}
	// erneut erhöhen und freiwillig abgeben
	e.do("POST", "/elevate", `{"password":"geheim"}`, h, c)
	if w := e.do("POST", "/drop", "", h, c); w.Code != 200 || !strings.Contains(w.Body.String(), `"elevated":false`) {
		t.Fatalf("drop: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/admin", "", h, c); w.Code != 403 {
		t.Fatalf("nach drop erwartet 403, war %d", w.Code)
	}
}

func TestRejectElevationClearsOnlyCurrentToken(t *testing.T) {
	e := setup(t)
	cookie, csrf := e.login(t)
	headers := map[string]string{"X-CSRF-Token": csrf}
	if w := e.do(http.MethodPost, "/elevate", `{"password":"geheim"}`, headers, cookie); w.Code != http.StatusOK {
		t.Fatalf("elevation returned %d", w.Code)
	}
	s := onlySession(t, e.m)
	ctx := context.WithValue(t.Context(), ctxKey{}, s)
	e.m.RejectElevation(context.WithValue(ctx, elevationKey{}, "superseded"))
	if w := e.do(http.MethodPost, "/admin", "", headers, cookie); w.Code != http.StatusNoContent {
		t.Errorf("superseded token rejection returned %d, want 204", w.Code)
	}
	e.m.RejectElevation(context.WithValue(ctx, elevationKey{}, "helper-token"))
	if w := e.do(http.MethodPost, "/admin", "", headers, cookie); w.Code != http.StatusForbidden {
		t.Errorf("current token rejection returned %d, want 403", w.Code)
	}
}

type blockingElevationBackend struct {
	fakeBackend
	started chan struct{}
	release chan struct{}
	dropped chan string
}

func (b *blockingElevationBackend) Elevate(ctx context.Context, user, pass string) (string, error) {
	close(b.started)
	select {
	case <-b.release:
		return b.fakeBackend.Elevate(ctx, user, pass)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (b *blockingElevationBackend) DropElevation(ctx context.Context, token string) error {
	select {
	case b.dropped <- token:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestPendingElevationRevokedOnDropOrLogout(t *testing.T) {
	for path, want := range map[string]int{"/drop": http.StatusOK, "/logout": http.StatusNoContent} {
		t.Run(path, func(t *testing.T) {
			e := setup(t)
			cookie, csrf := e.login(t)
			headers := map[string]string{"X-CSRF-Token": csrf}
			backend := &blockingElevationBackend{
				started: make(chan struct{}),
				release: make(chan struct{}),
				dropped: make(chan string, 1),
			}
			e.m.backend = backend
			done := make(chan int, 1)
			go func() {
				done <- e.do(http.MethodPost, "/elevate", `{"password":"geheim"}`, headers, cookie).Code
			}()
			<-backend.started
			w := e.do(http.MethodPost, path, "", headers, cookie)
			close(backend.release)
			status := <-done

			if w.Code != want {
				t.Errorf("%s returned %d, want %d", path, w.Code, want)
			}
			if status != http.StatusConflict {
				t.Errorf("pending elevation returned %d, want %d", status, http.StatusConflict)
			}
			select {
			case token := <-backend.dropped:
				if token != "helper-token" {
					t.Error("wrong grant revoked")
				}
			default:
				t.Error("helper grant was not revoked")
			}
		})
	}
}

func TestElevateNeedsCSRFAndRateLimit(t *testing.T) {
	e := setup(t)
	c, tok := e.login(t)
	if w := e.do("POST", "/elevate", `{"password":"geheim"}`, nil, c); w.Code != 403 {
		t.Fatalf("ohne CSRF erwartet 403, war %d", w.Code)
	}
	h := map[string]string{"X-CSRF-Token": tok}
	for range 5 {
		e.do("POST", "/elevate", `{"password":"x"}`, h, c)
	}
	if w := e.do("POST", "/elevate", `{"password":"geheim"}`, h, c); w.Code != 429 {
		t.Fatalf("erwartet 429, war %d", w.Code)
	}
}

func TestSessionsAreIndependent(t *testing.T) {
	e := setup(t)
	c1, tok1 := e.login(t)
	c2, tok2 := e.login(t)
	e.do("POST", "/elevate", `{"password":"geheim"}`, map[string]string{"X-CSRF-Token": tok1}, c1)
	if w := e.do("POST", "/admin", "", map[string]string{"X-CSRF-Token": tok2}, c2); w.Code != 403 {
		t.Fatalf("zweite Session darf nicht erhöht sein, war %d", w.Code)
	}
}

// Lang laufende Streams dürfen die Inaktivitäts-Zeitsperre nicht aushebeln.
func TestSessionValidDoesNotExtend(t *testing.T) {
	e := setup(t)
	c, _ := e.login(t)
	e.now = e.now.Add(20 * time.Minute)
	if w := e.do("GET", "/valid", "", nil, c); w.Code != 200 { // Anfrage selbst verlängert beim Verbinden
		t.Fatalf("erwartet gültig, war %d", w.Code)
	}
	// Stream bleibt offen, ohne weitere Anfragen: nach 31 Minuten ist die Session abgelaufen
	// (SessionValid wird hier mit dem Zustand vom letzten Request geprüft - ohne Verlängerung).
	s := e.m.byHash
	for _, sess := range s {
		e.now = e.now.Add(31 * time.Minute)
		ctx := context.WithValue(context.Background(), ctxKey{}, sess)
		if e.m.SessionValid(ctx) {
			t.Fatal("Session muss nach Inaktivität ungültig sein")
		}
		if e.m.SessionValid(context.Background()) {
			t.Fatal("ohne Session im Kontext muss false gelten")
		}
	}
}
