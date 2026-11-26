package sysmon

import (
	"context"
	"errors"
	"sync"
	"time"
)

var ErrTooManySubscribers = errors.New("zu viele gleichzeitige Streams")

// Hub betreibt EINEN Sampler für beliebig viele Abonnenten. Ohne Abonnenten läuft
// keine Goroutine und es werden keine Dateien gelesen (Eigenverbrauch ~0).
type Hub struct {
	cfg      Config
	interval time.Duration
	maxSubs  int

	mu     sync.Mutex
	subs   map[*Sub]struct{}
	stop   chan struct{}
	last   []byte
	lastAt time.Time
}

type Sub struct {
	C     chan []byte
	every int
	n     int
}

// NewHub: interval wird auf 250 ms .. 10 s begrenzt.
func NewHub(cfg Config, interval time.Duration, maxSubs int) *Hub {
	interval = min(max(interval, 250*time.Millisecond), 10*time.Second)
	if maxSubs <= 0 {
		maxSubs = 32
	}
	return &Hub{cfg: cfg, interval: interval, maxSubs: maxSubs, subs: map[*Sub]struct{}{}}
}

func (h *Hub) Interval() time.Duration { return h.interval }

// Subscribe: every = nur jedes n-te Frame zustellen (1..60). Das zuletzt gemessene Frame
// wird sofort geliefert, wenn es jünger als 2 Intervalle ist.
func (h *Hub) Subscribe(every int) (*Sub, func(), error) {
	every = min(max(every, 1), 60)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= h.maxSubs {
		return nil, nil, ErrTooManySubscribers
	}
	s := &Sub{C: make(chan []byte, 4), every: every}
	if h.last != nil && time.Since(h.lastAt) < 2*h.interval+time.Second {
		s.C <- h.last
	}
	h.subs[s] = struct{}{}
	if len(h.subs) == 1 {
		h.stop = make(chan struct{})
		go h.run(h.stop)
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
	if len(h.subs) == 0 {
		close(h.stop) // Sampler beendet sich, Dateien werden geschlossen
		h.last = nil
	}
}

// Subscribers liefert die aktuelle Anzahl (für Tests/Diagnose).
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func (h *Hub) run(stop chan struct{}) {
	col := NewCollector(h.cfg)
	defer col.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-stop; cancel() }()

	col.Sample(ctx, time.Now()) // Basiswerte; erste echte Messung nach kurzer Zeit
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	sizeHint := 1024
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
		}
		start := time.Now()
		f, ok := col.Sample(ctx, start)
		if ok {
			buf := f.AppendJSON(make([]byte, 0, sizeHint+64))
			sizeHint = len(buf)
			h.broadcast(buf, start)
		}
		// Gleichmäßiger Takt unabhängig von der Messdauer
		timer.Reset(max(h.interval-time.Since(start), 10*time.Millisecond))
	}
}

func (h *Hub) broadcast(frame []byte, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last, h.lastAt = frame, at
	for s := range h.subs {
		s.n++
		if (s.n-1)%s.every != 0 {
			continue
		}
		select {
		case s.C <- frame:
		default: // Abonnent zu langsam: Frame verwerfen, nie blockieren
		}
	}
}
