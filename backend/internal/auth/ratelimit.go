package auth

import (
	"strings"
	"sync"
	"time"
)

// limiter tracks failed attempts. IP keys are locked hard for window after
// maxFail failures. User keys never lock: after maxFail failures every further
// attempt must wait an exponentially growing delay (capped at backoffMax), so an
// attacker cannot lock the administrator out, but guessing stays slow.
//
// Attempts are reserved before the credential check runs, which closes the race
// in which many parallel requests all pass the check before any failure is recorded.
type limiter struct {
	maxFail    int
	window     time.Duration
	backoffMax time.Duration
	maxEntries int

	mu sync.Mutex
	m  map[string]*limitEntry
}

type limitEntry struct {
	user  bool
	count int
	first time.Time
	last  time.Time
	next  time.Time // user keys: earliest time of the next attempt
}

// Ticket is a reserved attempt. Exactly one of Succeeded, Failed or Aborted must be called.
type Ticket struct {
	l        *limiter
	now      func() time.Time
	ipKey    string
	userKey  string
	prevNext time.Time
}

func newLimiter(maxFail int, window, backoffMax time.Duration, maxEntries int) *limiter {
	return &limiter{maxFail: maxFail, window: window, backoffMax: backoffMax, maxEntries: maxEntries,
		m: map[string]*limitEntry{}}
}

func (l *limiter) expired(e *limitEntry, now time.Time) bool {
	if e.user {
		return now.Sub(e.last) > l.window && !now.Before(e.next)
	}
	return now.Sub(e.first) > l.window
}

func (l *limiter) backoff(count int) time.Duration {
	k := min(count-l.maxFail, 30)
	return min(time.Second<<k, l.backoffMax)
}

// reserve checks both keys and, if neither is blocked, counts the attempt.
// userKey may be empty. It returns the wait time when blocked.
func (l *limiter) reserve(now func() time.Time, ipKey, userKey string) (*Ticket, time.Duration) {
	t := now()
	l.mu.Lock()
	defer l.mu.Unlock()

	var wait time.Duration
	if e := l.m[ipKey]; e != nil {
		if l.expired(e, t) {
			delete(l.m, ipKey)
		} else if e.count >= l.maxFail {
			wait = max(wait, l.window-t.Sub(e.first))
		}
	}
	if userKey != "" {
		if e := l.m[userKey]; e != nil {
			if l.expired(e, t) {
				delete(l.m, userKey)
			} else if t.Before(e.next) {
				wait = max(wait, e.next.Sub(t))
			}
		}
	}
	if wait > 0 {
		return nil, wait
	}

	tk := &Ticket{l: l, now: now, ipKey: ipKey, userKey: userKey}
	ip := l.entry(ipKey, false, t)
	ip.count++
	ip.last = t
	if userKey != "" {
		u := l.entry(userKey, true, t)
		tk.prevNext = u.next
		u.count++
		u.last = t
		if u.count >= l.maxFail {
			u.next = t.Add(l.backoff(u.count)) // serialises parallel attempts beyond the free budget
		}
	}
	return tk, 0
}

// entry returns the entry for key, creating it (and making room) if needed. Caller holds mu.
func (l *limiter) entry(key string, user bool, now time.Time) *limitEntry {
	if e := l.m[key]; e != nil {
		return e
	}
	if len(l.m) >= l.maxEntries {
		l.pruneLocked(now)
	}
	if len(l.m) >= l.maxEntries { // still full: evict the least recently used entry
		var oldK string
		var oldT time.Time
		for k, e := range l.m {
			if oldK == "" || e.last.Before(oldT) {
				oldK, oldT = k, e.last
			}
		}
		delete(l.m, oldK)
	}
	e := &limitEntry{user: user, first: now, last: now}
	l.m[key] = e
	return e
}

func (l *limiter) pruneLocked(now time.Time) {
	for k, e := range l.m {
		if l.expired(e, now) {
			delete(l.m, k)
		}
	}
}

func (l *limiter) prune(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(now)
}

func (l *limiter) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}

// Succeeded clears both keys.
func (t *Ticket) Succeeded() {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	delete(t.l.m, t.ipKey)
	if t.userKey != "" {
		delete(t.l.m, t.userKey)
	}
}

// Failed keeps the attempt counted; the user backoff starts at the time of the failure.
func (t *Ticket) Failed() {
	now := t.now()
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	if u := t.l.m[t.userKey]; t.userKey != "" && u != nil {
		u.last = now
		if u.count >= t.l.maxFail {
			u.next = now.Add(t.l.backoff(u.count))
		}
	}
}

// Aborted returns the attempt (e.g. the helper was unreachable), so outages do not lock anyone out.
func (t *Ticket) Aborted() {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	if e := t.l.m[t.ipKey]; e != nil {
		if e.count--; e.count <= 0 {
			delete(t.l.m, t.ipKey)
		}
	}
	if u := t.l.m[t.userKey]; t.userKey != "" && u != nil {
		u.next = t.prevNext
		if u.count--; u.count <= 0 {
			delete(t.l.m, t.userKey)
		}
	}
}

func userLimitKey(scope, user string) string { return scope + "|u|" + strings.ToLower(user) }
func ipLimitKey(scope, ip string) string     { return scope + "|ip|" + ip }
