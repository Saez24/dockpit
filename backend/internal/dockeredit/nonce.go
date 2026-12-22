package dockeredit

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

// Nonce limits (spec §3).
const (
	NonceTTL       = 2 * time.Minute
	noncePerUser   = 4
	nonceTotal     = 32
	nonceRawLength = 16 // 22 base64url characters
)

// Nonce errors.
var (
	ErrNonceLimit   = errors.New("too many open confirmations")
	ErrNonceInvalid = errors.New("confirmation invalid")
)

// Plan is the checked result of a preview, stored under its nonce. apply
// (phase 2b) works only from the plan, never from new client input.
type Plan struct {
	// Kind is KindEdit or KindCreate; a nonce of one kind is never valid
	// for the apply of the other (container-create spec §4.3).
	Kind        string
	User        string
	GrantHash   [sha256.Size]byte
	ContainerID string
	Name        string
	Revision    string
	PlanHash    [sha256.Size]byte
	KeepBackup  bool
	// Start is the create option "start after create" (create only).
	Start       bool
	WaitSeconds int
	JobID       string
	BackupName  string
	// Request is the validated spec as sent; apply re-runs every check on
	// it (§6.1). Spec is the same spec with expanded devices.
	Request    *EditSpec
	Spec       *EditSpec
	ImageID    string
	NetworkIDs map[string]string
	Volumes    []PlannedVolume
	Binds      map[string]Identity
	CreateBody []byte
	// Stack is the checked stack plan (Kind stack only). ContainerID and
	// Name hold the stack name, PlanHash its digest (stack spec §10.2).
	Stack *stackPlan
	// Compose is the checked state of a stack check (compose package), opaque
	// here.
	Compose any
	// Removal is the request of a stack removal (Kind stack_remove); PlanHash
	// binds its plan.
	Removal *removeRequest
	// FolderCreate and FolderFix are the request of a secret folder apply;
	// Name holds the path, PlanHash binds the plan (stack folders spec SF-23).
	FolderCreate bool
	FolderFix    string
	// Update holds what a container update binds in addition to ImageID, its
	// new image (Kind update only, container-update spec CU-7).
	Update *updatePlan
}

// PlannedVolume records a named volume as seen in the preview (M4).
type PlannedVolume struct {
	Name        string
	Exists      bool
	Driver      string
	OptionsHash string
}

type nonceEntry struct {
	plan    *Plan
	expires time.Time
}

// NonceStore keeps previewed plans under SHA-256 of their nonce (§9.4). It
// is safe for concurrent use; the zero value is ready.
type NonceStore struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]nonceEntry
}

func (s *NonceStore) expire(now time.Time) {
	for k, e := range s.entries {
		if !now.Before(e.expires) {
			delete(s.entries, k)
		}
	}
}

// Issue stores plan and returns a fresh nonce and its expiry.
func (s *NonceStore) Issue(plan *Plan, now time.Time) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire(now)
	perUser := 0
	for _, e := range s.entries {
		if e.plan.User == plan.User {
			perUser++
		}
	}
	if perUser >= noncePerUser || len(s.entries) >= nonceTotal {
		return "", time.Time{}, ErrNonceLimit
	}
	if s.entries == nil {
		s.entries = map[[sha256.Size]byte]nonceEntry{}
	}
	var raw [nonceRawLength]byte
	rand.Read(raw[:]) // never fails (crypto/rand, Go 1.24+)
	nonce := base64.RawURLEncoding.EncodeToString(raw[:])
	exp := now.Add(NonceTTL)
	s.entries[sha256.Sum256([]byte(nonce))] = nonceEntry{plan: plan, expires: exp}
	return nonce, exp, nil
}

// Take consumes the nonce first and only then compares the bound values
// (user, grant, kind and container ID, "" for create), so every attempt
// uses it up, even a failing one (§6.1, §9.4; create spec §4.3).
func (s *NonceStore) Take(nonce, user string, grantHash [sha256.Size]byte, kind, containerID string, now time.Time) (*Plan, error) {
	key := sha256.Sum256([]byte(nonce))
	s.mu.Lock()
	e, ok := s.entries[key]
	delete(s.entries, key)
	s.mu.Unlock()
	if !ok || !now.Before(e.expires) {
		return nil, ErrNonceInvalid
	}
	p := e.plan
	if subtle.ConstantTimeCompare(p.GrantHash[:], grantHash[:]) != 1 || p.User != user || p.Kind != kind || p.ContainerID != containerID {
		return nil, ErrNonceInvalid
	}
	return p, nil
}

// Peek is [NonceStore.Take] without using the nonce up, for a step that
// prepares what the confirmation was issued for.
func (s *NonceStore) Peek(nonce, user string, grantHash [sha256.Size]byte, kind, containerID string, now time.Time) (*Plan, error) {
	s.mu.Lock()
	e, ok := s.entries[sha256.Sum256([]byte(nonce))]
	s.mu.Unlock()
	if !ok || !now.Before(e.expires) {
		return nil, ErrNonceInvalid
	}
	p := e.plan
	if subtle.ConstantTimeCompare(p.GrantHash[:], grantHash[:]) != 1 || p.User != user || p.Kind != kind || p.ContainerID != containerID {
		return nil, ErrNonceInvalid
	}
	return p, nil
}

// Drop invalidates all nonces whose plan matches, for a newer preview of the
// same object by the same user.
func (s *NonceStore) Drop(match func(*Plan) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.entries {
		if match(e.plan) {
			delete(s.entries, k)
		}
	}
}

// DropGrant invalidates all nonces bound to an elevation grant (on
// elevate/drop and grant expiry).
func (s *NonceStore) DropGrant(grantHash [sha256.Size]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.entries {
		if subtle.ConstantTimeCompare(e.plan.GrantHash[:], grantHash[:]) == 1 {
			delete(s.entries, k)
		}
	}
}

// Preview limits (M6).
const (
	previewPerUser  = 1
	previewGlobal   = 2
	previewPerMin   = 6
	previewInterval = time.Minute / previewPerMin
)

// ErrPreviewBusy / ErrPreviewRate map to 429 with Retry-After: 2.
var (
	ErrPreviewBusy = errors.New("preview concurrency limit")
	ErrPreviewRate = errors.New("preview rate limit")
)

// previewGate bounds concurrent previews and their rate per user with a
// token bucket (6 per minute, burst 6).
type previewGate struct {
	mu      sync.Mutex
	active  map[string]int
	total   int
	buckets map[string]bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

// PreviewGate bounds concurrent previews (1 per user, 2 in all) and their rate
// (6 per minute and user). The zero value is ready.
type PreviewGate struct{ gate previewGate }

// Acquire returns a release function, [ErrPreviewBusy] or [ErrPreviewRate].
func (g *PreviewGate) Acquire(user string, now time.Time) (func(), error) {
	return g.gate.acquire(user, now)
}

// acquire returns a release function or an error.
func (g *previewGate) acquire(user string, now time.Time) (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active == nil {
		g.active, g.buckets = map[string]int{}, map[string]bucket{}
	}
	if g.active[user] >= previewPerUser || g.total >= previewGlobal {
		return nil, ErrPreviewBusy
	}
	b, ok := g.buckets[user]
	if !ok {
		b = bucket{tokens: previewPerMin, last: now}
	}
	b.tokens = min(previewPerMin, b.tokens+now.Sub(b.last).Seconds()/previewInterval.Seconds())
	b.last = now
	if b.tokens < 1 {
		g.buckets[user] = b
		return nil, ErrPreviewRate
	}
	b.tokens--
	g.buckets[user] = b
	// Drop full, idle buckets so the map does not grow without bound.
	for u, ob := range g.buckets {
		if g.active[u] == 0 && u != user && ob.tokens+now.Sub(ob.last).Seconds()/previewInterval.Seconds() >= previewPerMin {
			delete(g.buckets, u)
		}
	}
	g.active[user]++
	g.total++
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.active[user]--
		if g.active[user] == 0 {
			delete(g.active, user)
		}
		g.total--
	}, nil
}
