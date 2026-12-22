package compose

import (
	"sync"
	"time"
)

// Rates per user and minute (spec §4).
const (
	changeRate = 20
	revealRate = 30
	getRate    = 60
)

// limiter allows limit calls per user within a sliding minute. The zero value
// is not usable; set limit.
type limiter struct {
	limit int
	mu    sync.Mutex
	calls map[string][]time.Time
}

// allow records a call of user, or returns the error with the wait.
func (l *limiter) allow(user string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	recent := l.calls[user]
	for len(recent) > 0 && now.Sub(recent[0]) >= time.Minute {
		recent = recent[1:]
	}
	if len(recent) >= l.limit {
		wait := time.Minute - now.Sub(recent[0])
		l.calls[user] = recent
		return &Error{Code: CodeRateLimited, RetryAfter: int(wait/time.Second) + 1}
	}
	if l.calls == nil {
		l.calls = map[string][]time.Time{}
	}
	l.calls[user] = append(recent, now)
	return nil
}
