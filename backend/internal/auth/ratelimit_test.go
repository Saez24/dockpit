package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAbortedAttemptKeepsReplacementEntries(t *testing.T) {
	l := newLimiter(2, time.Minute, 30*time.Second, 10, 10)
	now := time.Now
	old, _ := l.reserve(now, "ip", "user")
	success, _ := l.reserve(now, "ip", "user")
	success.Succeeded()
	current, _ := l.reserve(now, "ip", "user")
	old.Aborted()
	if l.m["ip"] != current.ipEntry || l.m["user"] != current.userEntry ||
		current.ipEntry.count != 1 || current.userEntry.count != 1 {
		t.Fatal("aborting an old attempt changed the replacement entries")
	}
	current.Failed()
}

// failUser records maxFail failed attempts for userKey from distinct IPs, so the
// user entry is in backoff afterwards.
func failUser(t *testing.T, l *limiter, now func() time.Time, userKey string) {
	t.Helper()
	for i := range l.maxFail {
		tk, wait := l.reserve(now, fmt.Sprintf("ip-%s-%d", userKey, i), userKey)
		if tk == nil {
			t.Fatalf("reserve(%s) attempt %d blocked for %v", userKey, i, wait)
		}
		tk.Failed()
	}
}

func TestLimiterEvictionSparesActiveEntries(t *testing.T) {
	l := newLimiter(5, 15*time.Minute, 30*time.Second, 1000, 3)
	at := time.Unix(1_700_000_000, 0)
	now := func() time.Time { return at }
	failUser(t, l, now, "target")

	// A flood of fantasy names must only displace inactive entries.
	for i := range 50 {
		if tk, wait := l.reserve(now, fmt.Sprintf("flood-ip-%d", i), fmt.Sprintf("fake%d", i)); tk == nil {
			t.Fatalf("flood attempt %d blocked for %v, want inactive entries evicted", i, wait)
		}
	}
	if l.nUsers > 3 {
		t.Errorf("limiter tracks %d users, want <= 3", l.nUsers)
	}
	if _, wait := l.reserve(now, "fresh-ip", "target"); wait <= 0 {
		t.Errorf("reserve(target) after flood: wait %v, want backoff to survive", wait)
	}
}

func TestLimiterFullOfActiveEntriesRejectsNewKeys(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	now := func() time.Time { return at }

	t.Run("users", func(t *testing.T) {
		l := newLimiter(5, 15*time.Minute, 30*time.Second, 1000, 2)
		failUser(t, l, now, "a")
		failUser(t, l, now, "b")
		ips := l.nIPs
		tk, wait := l.reserve(now, "new-ip", "c")
		if tk != nil || wait <= 0 {
			t.Fatalf("reserve(new user) on full table = %v, %v; want rejected with wait", tk, wait)
		}
		if l.m["c"] != nil || l.nIPs != ips {
			t.Errorf("rejected attempt left bookkeeping: user=%v ips=%d, want nil %d", l.m["c"], l.nIPs, ips)
		}
		if _, wait := l.reserve(now, "new-ip", "a"); wait <= 0 {
			t.Errorf("reserve(a) on full table: wait %v, want backoff kept", wait)
		}
	})

	t.Run("ips", func(t *testing.T) {
		l := newLimiter(2, 15*time.Minute, 30*time.Second, 2, 1000)
		for _, ip := range []string{"ip1", "ip2"} {
			for range 2 {
				tk, _ := l.reserve(now, ip, "")
				if tk == nil {
					t.Fatalf("reserve(%s) blocked during setup", ip)
				}
				tk.Failed()
			}
		}
		if tk, wait := l.reserve(now, "ip3", ""); tk != nil || wait <= 0 {
			t.Errorf("reserve(new ip) on full table = %v, %v; want rejected with wait", tk, wait)
		}
		if _, wait := l.reserve(now, "ip1", ""); wait <= 0 {
			t.Errorf("reserve(ip1) on full table: wait %v, want lock kept", wait)
		}
		// Once the locks expire the slots become free again.
		at = at.Add(16 * time.Minute)
		if tk, _ := l.reserve(now, "ip3", ""); tk == nil {
			t.Errorf("reserve(new ip) after expiry blocked, want allowed")
		}
	})
}

// End to end: an attacker with many IPs floods the limiter with fantasy names to
// reset the target's backoff. The backoff must survive, and once the user table is
// full of active entries, new names get 429 instead of a free attempt.
func TestLoginTargetBackoffSurvivesFlood(t *testing.T) {
	e := setupCfg(t, Config{MaxLimitIPs: 10000, MaxLimitUsers: 4})
	for i := range 5 {
		e.remote = fmt.Sprintf("192.0.2.%d:1", i+1)
		if w := e.do("POST", "/login", `{"username":"alex","password":"x"}`, nil, nil); w.Code != 401 {
			t.Fatalf("attempt %d: %d, want 401", i, w.Code)
		}
	}
	ip := 0
	nextIP := func() string { ip++; return fmt.Sprintf("10.%d.%d.%d:1", ip>>16&255, ip>>8&255, ip&255) }
	for i := range 200 {
		for range 5 { // drive each fake name into backoff, too
			e.remote = nextIP()
			e.do("POST", "/login", fmt.Sprintf(`{"username":"fake%d","password":"x"}`, i), nil, nil)
		}
	}
	e.remote = nextIP()
	if w := e.do("POST", "/login", goodLogin, nil, nil); w.Code != 429 {
		t.Errorf("target login after flood: %d, want 429 (backoff kept)", w.Code)
	}
	e.remote = nextIP()
	w := e.do("POST", "/login", `{"username":"brandnew","password":"x"}`, nil, nil)
	if w.Code != 429 || !strings.Contains(w.Body.String(), "rate_limited") {
		t.Errorf("new name on full table: %d %s, want 429 rate_limited", w.Code, w.Body)
	}
}
