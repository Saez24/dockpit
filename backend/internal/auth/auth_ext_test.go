package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const goodLogin = `{"username":"alex","password":"geheim"}`

func TestLoginErrorBodies(t *testing.T) {
	e := setup(t)
	tests := []struct {
		name, body string
		hdr        map[string]string
		code       int
		want       string
	}{
		{"wrong password", `{"username":"alex","password":"x"}`, nil, 401, `{"error":"invalid_credentials"}`},
		{"bad json", `{"username":`, nil, 400, `{"error":"bad_request"}`},
		{"unknown field", `{"username":"alex","password":"x","admin":true}`, nil, 400, `{"error":"bad_request"}`},
		{"wrong content type", goodLogin, map[string]string{"Content-Type": "text/plain"}, 415, `{"error":"unsupported_media_type"}`},
		{"helper down", `{"username":"down","password":"x"}`, nil, 502, `{"error":"helper_unavailable"}`},
		{"foreign origin", goodLogin, map[string]string{"Origin": "https://evil.example"}, 403, `{"error":"forbidden"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := e.do("POST", "/login", tc.body, tc.hdr, nil)
			if w.Code != tc.code || strings.TrimSpace(w.Body.String()) != tc.want {
				t.Errorf("POST /login %s = %d %s, want %d %s", tc.body, w.Code, w.Body, tc.code, tc.want)
			}
		})
	}
}

func TestUsernameValidatedBeforeRateLimit(t *testing.T) {
	e := setup(t)
	for _, u := range []string{"", "-x", "a b", "root\\nx", strings.Repeat("a", 65), "ä", "x;id"} {
		body := fmt.Sprintf(`{"username":%q,"password":"x"}`, u)
		if w := e.do("POST", "/login", body, nil, nil); w.Code != 400 {
			t.Errorf("username %q: %d, want 400", u, w.Code)
		}
	}
	if n := e.m.limit.len(); n != 0 {
		t.Errorf("limiter has %d entries after invalid usernames, want 0", n)
	}
	long := fmt.Sprintf(`{"username":"alex","password":%q}`, strings.Repeat("x", maxPasswordLen+1))
	if w := e.do("POST", "/login", long, nil, nil); w.Code != 400 {
		t.Errorf("overlong password: %d, want 400", w.Code)
	}
}

// Per user only a backoff applies: an attacker rotating IPs cannot lock the admin out.
func TestUserBackoffInsteadOfLockout(t *testing.T) {
	e := setup(t)
	for i := range 5 {
		e.remote = fmt.Sprintf("192.0.2.%d:1", i+1)
		if w := e.do("POST", "/login", `{"username":"alex","password":"x"}`, nil, nil); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	e.remote = "198.51.100.1:1"
	w := e.do("POST", "/login", goodLogin, nil, nil)
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), "rate_limited") {
		t.Fatalf("during backoff: %d Retry-After=%q %s, want 429 1 rate_limited", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	e.now = e.now.Add(time.Second)
	if w := e.do("POST", "/login", goodLogin, nil, nil); w.Code != 200 {
		t.Fatalf("after backoff: %d, want 200", w.Code)
	}
}

func TestUserBackoffGrowsAndIsCapped(t *testing.T) {
	e := setup(t)
	var last string
	for i := range 12 {
		e.remote = fmt.Sprintf("192.0.2.%d:1", i+1)
		w := e.do("POST", "/login", `{"username":"alex","password":"x"}`, nil, nil)
		if w.Code != 401 {
			t.Fatalf("attempt %d: %d %s", i, w.Code, w.Body)
		}
		e.remote = "198.51.100.1:1"
		if w := e.do("POST", "/login", `{"username":"alex","password":"x"}`, nil, nil); i >= 4 {
			last = w.Header().Get("Retry-After")
		}
		e.now = e.now.Add(31 * time.Second) // larger than the cap: next attempt always allowed
	}
	if last != "30" {
		t.Errorf("Retry-After after many failures = %q, want capped 30", last)
	}
}

func TestHelperOutageDoesNotCount(t *testing.T) {
	e := setup(t)
	for range 10 {
		if w := e.do("POST", "/login", `{"username":"down","password":"x"}`, nil, nil); w.Code != 502 {
			t.Fatalf("got %d, want 502", w.Code)
		}
	}
	if n := e.m.limit.len(); n != 0 {
		t.Errorf("limiter has %d entries after outages, want 0", n)
	}
}

// Parallel attempts must not all pass the check before the first failure is recorded.
func TestReservationClosesRace(t *testing.T) {
	l := newLimiter(5, 15*time.Minute, 30*time.Second, 100, 100)
	now := func() time.Time { return time.Unix(0, 0) }
	var mu sync.Mutex
	passed := 0
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if tk, _ := l.reserve(now, "ip", ""); tk != nil {
				mu.Lock()
				passed++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if passed != 5 {
		t.Errorf("%d parallel attempts passed, want 5", passed)
	}
}

func TestLimiterIsBounded(t *testing.T) {
	e := setupCfg(t, Config{MaxLimitIPs: 10, MaxLimitUsers: 10})
	for i := range 100 {
		e.remote = fmt.Sprintf("192.0.2.%d:1", i%250)
		e.do("POST", "/login", fmt.Sprintf(`{"username":"u%d","password":"x"}`, i), nil, nil)
	}
	if n := e.m.limit.len(); n > 20 {
		t.Errorf("limiter has %d entries, want <= 20", n)
	}
}

func TestElevationAbsoluteCap(t *testing.T) {
	e := setup(t)
	c, tok := e.login(t)
	h := map[string]string{"X-CSRF-Token": tok}
	if w := e.do("POST", "/elevate", `{"password":"geheim"}`, h, c); w.Code != 200 {
		t.Fatalf("elevate: %d", w.Code)
	}
	for i := range 5 { // active every 10 minutes: 50 minutes
		e.now = e.now.Add(10 * time.Minute)
		if w := e.do("POST", "/admin", "", h, c); w.Code != 204 {
			t.Fatalf("step %d: %d, want 204", i, w.Code)
		}
	}
	e.now = e.now.Add(9 * time.Minute) // 59 min
	if w := e.do("POST", "/admin", "", h, c); w.Code != 204 {
		t.Fatalf("at 59 min: %d, want 204", w.Code)
	}
	e.now = e.now.Add(2 * time.Minute) // 61 min: cap reached despite activity
	if w := e.do("POST", "/admin", "", h, c); w.Code != 403 {
		t.Fatalf("after 60 min cap: %d, want 403", w.Code)
	}
}

func onlySession(t *testing.T, m *Manager) *session {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.byHash) != 1 {
		t.Fatalf("%d sessions, want 1", len(m.byHash))
	}
	for _, s := range m.byHash {
		return s
	}
	return nil
}

func TestLogoutEndsStreams(t *testing.T) {
	e := setup(t)
	c, tok := e.login(t)
	ctx := context.WithValue(context.Background(), ctxKey{}, onlySession(t, e.m))
	done := e.m.SessionDone(ctx)
	select {
	case <-done:
		t.Fatal("done closed before logout")
	default:
	}
	if w := e.do("POST", "/logout", "", map[string]string{"X-CSRF-Token": tok}, c); w.Code != 204 {
		t.Fatalf("logout: %d", w.Code)
	}
	select {
	case <-done:
	default:
		t.Fatal("logout did not close SessionDone")
	}
	if e.m.SessionValid(ctx) {
		t.Error("SessionValid after logout = true")
	}
}

func TestSessionLimits(t *testing.T) {
	e := setupCfg(t, Config{MaxSessionsPerUser: 2, MaxSessions: 3})
	c1, _ := e.login(t)
	e.now = e.now.Add(time.Second)
	e.login(t)
	e.now = e.now.Add(time.Second)
	e.login(t) // evicts c1 (oldest of this user)
	if w := e.do("GET", "/me", "", nil, c1); w.Code != 401 {
		t.Errorf("oldest session after per-user cap: %d, want 401", w.Code)
	}
	if n := e.m.sessionCount(); n != 2 {
		t.Errorf("%d sessions, want 2", n)
	}
}

func TestHandlersWithoutSession(t *testing.T) {
	m := New(fakeBackend{}, nil, Config{})
	for name, h := range map[string]http.HandlerFunc{"me": m.Me, "elevate": m.Elevate, "drop": m.DropElevation,
		"elevated": m.RequireElevated(http.NotFoundHandler()).ServeHTTP} {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("POST", "/", nil))
		if w.Code != 401 {
			t.Errorf("%s without session: %d, want 401", name, w.Code)
		}
	}
}

func TestJanitorRemovesExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(fakeBackend{}, nil, Config{})
		_, s := m.newSession("alex", false)
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() { m.Run(ctx) })
		time.Sleep(31 * time.Minute)
		synctest.Wait()
		if n := m.sessionCount(); n != 0 {
			t.Errorf("%d sessions after idle timeout, want 0", n)
		}
		select {
		case <-s.done:
		default:
			t.Error("expired session not revoked")
		}
		cancel()
		wg.Wait()
	})
}
