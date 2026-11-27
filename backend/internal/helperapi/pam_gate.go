package helperapi

import (
	"sync"
	"time"
)

const (
	maxPAMConcurrent     = 4
	pamRequestsPerSecond = 8
	pamBurst             = 16
)

// pamGate applies one process-wide token bucket and a cap on concurrent PAM requests.
type pamGate struct {
	mu        sync.Mutex
	active    int
	tokens    float64
	updated   time.Time
	deniedLog time.Time
}

func (p *pamGate) acquire(now time.Time) (allowed, report bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.updated.IsZero() {
		p.tokens = pamBurst
	} else {
		p.tokens = min(pamBurst, p.tokens+now.Sub(p.updated).Seconds()*pamRequestsPerSecond)
	}
	p.updated = now
	if p.active >= maxPAMConcurrent || p.tokens < 1 {
		if !now.Before(p.deniedLog) {
			p.deniedLog = now.Add(time.Second)
			return false, true
		}
		return false, false
	}
	p.active++
	p.tokens--
	return true, false
}

func (p *pamGate) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active--
}
