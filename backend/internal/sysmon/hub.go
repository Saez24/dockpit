package sysmon

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Subscription limit errors.
var (
	ErrTooManySubscribers = errors.New("sysmon: too many concurrent streams")
	ErrTooManyForOwner    = errors.New("sysmon: too many concurrent streams for this session")
)

// Hub runs ONE sampler for any number of subscribers. Without subscribers no
// goroutine runs and no files are read. It is safe for concurrent use.
//
// The sampler goroutine is owned by the Hub: it is started by the first
// Subscribe, cancelled by the last unsubscribe and waited for by Close.
type Hub struct {
	cfg         Config
	interval    time.Duration
	maxSubs     int
	maxPerOwner int

	wg sync.WaitGroup

	mu     sync.Mutex
	subs   map[*Sub]struct{}
	owners map[string]int
	ctx    context.Context // context of the running sampler; nil when stopped
	cancel context.CancelFunc
	closed bool
	last   []byte
	lastAt time.Time
}

// Sub is one subscription. Frames arrive on C; slow readers miss frames.
type Sub struct {
	C     chan []byte
	owner string
	every int
	n     int
}

// NewHub returns a Hub. interval is clamped to 250 ms .. 10 s. maxSubs limits all
// streams, maxPerOwner the streams of one owner (session); <= 0 selects 32 and 4.
func NewHub(cfg Config, interval time.Duration, maxSubs, maxPerOwner int) *Hub {
	interval = min(max(interval, 250*time.Millisecond), 10*time.Second)
	if maxSubs <= 0 {
		maxSubs = 32
	}
	if maxPerOwner <= 0 {
		maxPerOwner = 4
	}
	return &Hub{cfg: cfg, interval: interval, maxSubs: maxSubs, maxPerOwner: maxPerOwner,
		subs: map[*Sub]struct{}{}, owners: map[string]int{}}
}

// Interval returns the sampling interval.
func (h *Hub) Interval() time.Duration { return h.interval }

// Subscribe registers a stream of owner. every = deliver only every n-th frame
// (1..60). The last frame is delivered at once if it is younger than two intervals.
// The returned func unsubscribes; it is idempotent.
func (h *Hub) Subscribe(owner string, every int) (*Sub, func(), error) {
	every = min(max(every, 1), 60)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subs) >= h.maxSubs {
		return nil, nil, ErrTooManySubscribers
	}
	if h.owners[owner] >= h.maxPerOwner {
		return nil, nil, ErrTooManyForOwner
	}
	s := &Sub{C: make(chan []byte, 4), owner: owner, every: every}
	if h.last != nil && time.Since(h.lastAt) < 2*h.interval+time.Second {
		s.C <- h.last
	}
	h.subs[s] = struct{}{}
	h.owners[owner]++
	if h.ctx == nil {
		h.ctx, h.cancel = context.WithCancel(context.Background())
		ctx := h.ctx
		h.wg.Go(func() { h.run(ctx) })
	}
	return s, func() { h.unsubscribe(s) }, nil
}

func (h *Hub) unsubscribe(s *Sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; !ok {
		return
	}
	delete(h.subs, s)
	if h.owners[s.owner]--; h.owners[s.owner] <= 0 {
		delete(h.owners, s.owner)
	}
	if len(h.subs) == 0 {
		h.stopLocked()
	}
}

// stopLocked cancels the running sampler. Caller holds mu.
func (h *Hub) stopLocked() {
	if h.cancel != nil {
		h.cancel()
	}
	h.ctx, h.cancel = nil, nil
	h.last = nil
}

// Close stops the sampler, rejects further subscriptions and waits for the
// sampler goroutine to exit.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	h.stopLocked()
	h.mu.Unlock()
	h.wg.Wait()
}

// Subscribers returns the current number of subscriptions (tests/diagnostics).
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func (h *Hub) run(ctx context.Context) {
	col := NewCollector(h.cfg)
	defer col.Close()

	col.Sample(ctx, time.Now()) // baseline; first real frame shortly after
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	sizeHint := 1024
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		start := time.Now()
		f, ok := col.Sample(ctx, start)
		if ok {
			buf := f.AppendJSON(make([]byte, 0, sizeHint+64))
			sizeHint = len(buf)
			h.broadcast(ctx, buf, start)
		}
		// steady tick independent of the sampling duration
		timer.Reset(max(h.interval-time.Since(start), 10*time.Millisecond))
	}
}

// broadcast delivers frame unless the sampler generation identified by ctx has
// been stopped meanwhile. ctx is cancelled under mu, so checking it under mu
// guarantees a stale sampler never delivers to subscribers of a newer one.
func (h *Hub) broadcast(ctx context.Context, frame []byte, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil || h.ctx != ctx {
		return
	}
	h.last, h.lastAt = frame, at
	for s := range h.subs {
		s.n++
		if (s.n-1)%s.every != 0 {
			continue
		}
		select {
		case s.C <- frame:
		default: // subscriber too slow: drop the frame, never block
		}
	}
}
