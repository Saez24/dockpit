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
//
// IP and user entries have separate caps, so a flood of one kind cannot push out
// the other. Entries that currently block (active, see [limiter.active]) are never
// evicted: if a kind is full of active entries, new keys of that kind are rejected
// (fail closed) instead of resetting someone's backoff or lock.
type limiter struct {
	maxFail    int
	window     time.Duration
	backoffMax time.Duration
	maxIPs     int
	maxUsers   int

	mu     sync.Mutex
	m      map[string]*limitEntry
	nIPs   int
	nUsers int

	// full throttles the records of a full table per scope; the scopes are a
	// small fixed set, so the map stays bounded.
	full map[string]*fullReport
}

// fullReport is the throttle state of one scope.
type fullReport struct {
	at         time.Time // last record of a full table
	suppressed int       // rejections since then without a record
}

type limitEntry struct {
	user         bool
	count        int
	first        time.Time
	last         time.Time
	next         time.Time // user keys: earliest time of the next attempt
	nextRevision uint64
}

// fullReportInterval is the minimum distance between two records of a full
// table, so that a flood cannot turn the rejections into a log flood.
const fullReportInterval = time.Minute

// Ticket is a reserved attempt. Exactly one of Succeeded, Failed or Aborted must be called.
type Ticket struct {
	l                  *limiter
	now                func() time.Time
	ipKey              string
	userKey            string
	prevNext           time.Time
	ipEntry, userEntry *limitEntry
	nextRevision       uint64
}

func newLimiter(maxFail int, window, backoffMax time.Duration, maxIPs, maxUsers int) *limiter {
	return &limiter{maxFail: maxFail, window: window, backoffMax: backoffMax,
		maxIPs: maxIPs, maxUsers: maxUsers, m: map[string]*limitEntry{}}
}

func (l *limiter) expired(e *limitEntry, now time.Time) bool {
	if e.user {
		return now.Sub(e.last) > l.window && !now.Before(e.next)
	}
	return now.Sub(e.first) > l.window
}

// active reports whether e carries a lock or backoff and therefore must not be evicted.
func (l *limiter) active(e *limitEntry, now time.Time) bool {
	return e.count >= l.maxFail || now.Before(e.next)
}

func (l *limiter) backoff(count int) time.Duration {
	k := min(count-l.maxFail, 30)
	return min(time.Second<<k, l.backoffMax)
}

// fullWait is the Retry-After for attempts rejected because the table is full.
func (l *limiter) fullWait() time.Duration { return max(l.backoffMax, time.Second) }

// reportFull counts one rejection of scope because of a full table. report is
// true at most once per [fullReportInterval] and scope; suppressed is then the
// number of rejections since the previous report that were not recorded.
func (l *limiter) reportFull(scope string, now time.Time) (suppressed int, report bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.full[scope]
	if f == nil {
		if l.full == nil {
			l.full = map[string]*fullReport{}
		}
		l.full[scope] = &fullReport{at: now}
		return 0, true
	}
	if now.Sub(f.at) < fullReportInterval {
		f.suppressed++
		return 0, false
	}
	suppressed, f.suppressed, f.at = f.suppressed, 0, now
	return suppressed, true
}

// flushFull returns, per scope, the rejections that are still unrecorded once
// the interval has passed, so that the end of a flood does not lose them.
func (l *limiter) flushFull(now time.Time) map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out map[string]int
	for scope, f := range l.full {
		if f.suppressed == 0 || now.Sub(f.at) < fullReportInterval {
			continue
		}
		if out == nil {
			out = map[string]int{}
		}
		out[scope], f.suppressed, f.at = f.suppressed, 0, now
	}
	return out
}

// reserve checks both keys and, if neither is blocked, counts the attempt.
// userKey may be empty. It returns the wait time when blocked. An attempt whose
// key is new is also blocked when no slot for that key kind can be freed.
func (l *limiter) reserve(now func() time.Time, ipKey, userKey string) (*Ticket, time.Duration) {
	tk, wait, _ := l.reserveChecked(now, ipKey, userKey)
	return tk, wait
}

// reserveChecked is [limiter.reserve] that also reports whether the attempt was
// rejected because the table is full rather than because of its own history.
func (l *limiter) reserveChecked(now func() time.Time, ipKey, userKey string) (tk *Ticket, wait time.Duration, full bool) {
	t := now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if e := l.m[ipKey]; e != nil {
		if l.expired(e, t) {
			l.deleteLocked(ipKey)
		} else if e.count >= l.maxFail {
			wait = max(wait, l.window-t.Sub(e.first))
		}
	}
	if userKey != "" {
		if e := l.m[userKey]; e != nil {
			if l.expired(e, t) {
				l.deleteLocked(userKey)
			} else if t.Before(e.next) {
				wait = max(wait, e.next.Sub(t))
			}
		}
	}
	if wait > 0 {
		return nil, wait, false
	}
	// Make room for both new keys before changing anything, so a rejected
	// attempt leaves no partial bookkeeping behind.
	if !l.roomLocked(ipKey, false, t) || (userKey != "" && !l.roomLocked(userKey, true, t)) {
		return nil, l.fullWait(), true
	}

	tk = &Ticket{l: l, now: now, ipKey: ipKey, userKey: userKey}
	ip := l.entry(ipKey, false, t)
	tk.ipEntry = ip
	ip.count++
	ip.last = t
	if userKey != "" {
		u := l.entry(userKey, true, t)
		tk.userEntry = u
		tk.prevNext = u.next
		u.count++
		u.last = t
		if u.count >= l.maxFail {
			u.next = t.Add(l.backoff(u.count)) // serialises parallel attempts beyond the free budget
			u.nextRevision++
			tk.nextRevision = u.nextRevision
		}
	}
	return tk, 0, false
}

// roomLocked reports whether key exists or a slot of its kind is free, evicting
// expired entries and then the least recently used inactive entry of that kind
// if needed. Caller holds mu.
func (l *limiter) roomLocked(key string, user bool, now time.Time) bool {
	if l.m[key] != nil {
		return true
	}
	if !l.fullLocked(user) {
		return true
	}
	l.pruneLocked(now)
	if !l.fullLocked(user) {
		return true
	}
	var oldK string
	var oldT time.Time
	for k, e := range l.m {
		if e.user != user || l.active(e, now) {
			continue
		}
		if oldK == "" || e.last.Before(oldT) {
			oldK, oldT = k, e.last
		}
	}
	if oldK == "" {
		return false // every entry of this kind blocks someone: fail closed
	}
	l.deleteLocked(oldK)
	return true
}

func (l *limiter) fullLocked(user bool) bool {
	if user {
		return l.nUsers >= l.maxUsers
	}
	return l.nIPs >= l.maxIPs
}

// entry returns the entry for key, creating it if needed. The caller holds mu
// and has made room with roomLocked.
func (l *limiter) entry(key string, user bool, now time.Time) *limitEntry {
	if e := l.m[key]; e != nil {
		return e
	}
	e := &limitEntry{user: user, first: now, last: now}
	l.m[key] = e
	if user {
		l.nUsers++
	} else {
		l.nIPs++
	}
	return e
}

// deleteLocked removes key and keeps the per-kind counters in sync. Caller holds mu.
func (l *limiter) deleteLocked(key string) {
	e := l.m[key]
	if e == nil {
		return
	}
	delete(l.m, key)
	if e.user {
		l.nUsers--
	} else {
		l.nIPs--
	}
}

func (l *limiter) pruneLocked(now time.Time) {
	for k, e := range l.m {
		if l.expired(e, now) {
			l.deleteLocked(k)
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

// Succeeded clears the entries this attempt reserved.
func (t *Ticket) Succeeded() {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	if t.l.m[t.ipKey] == t.ipEntry {
		t.l.deleteLocked(t.ipKey)
	}
	if t.userEntry != nil && t.l.m[t.userKey] == t.userEntry {
		t.l.deleteLocked(t.userKey)
	}
}

// Failed keeps the attempt counted; the user backoff starts at the time of the failure.
func (t *Ticket) Failed() {
	now := t.now()
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	if u := t.l.m[t.userKey]; u != nil && u == t.userEntry {
		u.last = now
		if u.count >= t.l.maxFail {
			u.next = now.Add(t.l.backoff(u.count))
			u.nextRevision++
		}
	}
}

// Aborted returns the attempt (e.g. the helper was unreachable), so outages do not lock anyone out.
func (t *Ticket) Aborted() {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	if e := t.l.m[t.ipKey]; e != nil && e == t.ipEntry {
		if e.count--; e.count <= 0 {
			t.l.deleteLocked(t.ipKey)
		}
	}
	if u := t.l.m[t.userKey]; u != nil && u == t.userEntry {
		if t.nextRevision != 0 && u.nextRevision == t.nextRevision {
			u.next = t.prevNext
			u.nextRevision++
		}
		if u.count--; u.count <= 0 {
			t.l.deleteLocked(t.userKey)
		}
	}
}

func userLimitKey(scope, user string) string { return scope + "|u|" + strings.ToLower(user) }
func ipLimitKey(scope, ip string) string     { return scope + "|ip|" + ip }
