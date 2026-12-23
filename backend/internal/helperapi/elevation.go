// Elevation grants issued by the helper after PAM verification.
package helperapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	elevationIdle = 15 * time.Minute
	elevationMax  = 60 * time.Minute
)

// dockerFullID is the only accepted container reference for lifecycle and
// edit operations (M5).
var dockerFullID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type elevationGrant struct {
	user      string
	expires   time.Time
	maxExpiry time.Time
}

type elevationGrants struct {
	mu     sync.Mutex
	grants map[[sha256.Size]byte]elevationGrant
}

// issue creates a bounded grant after the caller has verified PAM and group membership.
func (g *elevationGrants) issue(user string, now time.Time) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	perUser := 0
	for key, grant := range g.grants {
		if !now.Before(grant.expires) {
			delete(g.grants, key)
		} else if grant.user == user {
			perUser++
		}
	}
	if perUser >= 4 || len(g.grants) >= 64 {
		return "", false
	}
	if g.grants == nil {
		g.grants = make(map[[sha256.Size]byte]elevationGrant)
	}
	var secret [32]byte
	rand.Read(secret[:])
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	g.grants[sha256.Sum256([]byte(token))] = elevationGrant{
		user: user, expires: now.Add(elevationIdle), maxExpiry: now.Add(elevationMax),
	}
	return token, true
}

// use returns the PAM-authenticated actor and extends the idle deadline.
func (g *elevationGrants) use(token string, now time.Time) string {
	key := sha256.Sum256([]byte(token))
	g.mu.Lock()
	defer g.mu.Unlock()
	grant, ok := g.grants[key]
	if !ok || !now.Before(grant.expires) {
		delete(g.grants, key)
		return ""
	}
	grant.expires = earlier(now.Add(elevationIdle), grant.maxExpiry)
	g.grants[key] = grant
	return grant.user
}

// peek returns the actor of a valid grant WITHOUT extending it (IP-1).
// Read and polling routes (pull, stack and edit job status) use it, so
// polling cannot keep the Verwaltungszugriff open.
func (g *elevationGrants) peek(token string, now time.Time) string {
	key := sha256.Sum256([]byte(token))
	g.mu.Lock()
	defer g.mu.Unlock()
	grant, ok := g.grants[key]
	if !ok || !now.Before(grant.expires) {
		delete(g.grants, key)
		return ""
	}
	return grant.user
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func bearer(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return ""
	}
	return token
}

func (s *Server) handleDropElevation(w http.ResponseWriter, r *http.Request) {
	key := sha256.Sum256([]byte(bearer(r)))
	s.elevations.mu.Lock()
	delete(s.elevations.grants, key)
	s.elevations.mu.Unlock()
	if s.Edit != nil {
		s.Edit.Nonces.DropGrant(key) // confirmations die with their grant
	}
	if s.Folders != nil {
		s.Folders.DropGrant(key)
	}
	if s.Compose != nil {
		s.Compose.DropGrant(key)
	}
	if s.UpdateAll != nil {
		s.UpdateAll.DropGrant(key) // a running apply goes on
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDocker enforces the PAM grant before forwarding any request other than a read.
func (s *Server) handleDocker(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.DockerProxy.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user := s.elevations.use(bearer(r), time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.audit("docker", "denied", "")
		http.Error(w, "elevation required", http.StatusForbidden)
		return
	}
	action := r.PathValue("action")
	switch action {
	case "start", "stop", "restart":
	default:
		http.NotFound(w, r)
		return
	}
	// Start and restart of a container with the Dockpit job label always
	// run the checked start; there is no unchecked path for it (spec §10).
	if action != "stop" && s.startGate(w, r, user, id, action) {
		return
	}
	// A container in an edit job or open journal entry is locked by its
	// full ID (M5, F-2b) and by the job label of a running job or open
	// journal entry, before the journal knows its ID (S-3).
	if s.Edit != nil && s.Edit.LockedContainer(r.Context(), id) {
		if s.DockerAudit != nil {
			s.DockerAudit(action, "locked", user, id)
		}
		http.Error(w, "edit in progress", http.StatusConflict)
		return
	}
	out := &dockerAuditWriter{ResponseWriter: w}
	s.DockerProxy.ServeHTTP(out, r)
	outcome := "failed"
	if out.status == http.StatusNoContent || out.status == http.StatusNotModified {
		outcome = "success"
	}
	if s.DockerAudit != nil {
		s.DockerAudit(action, outcome, user, id)
	}
}

type dockerAuditWriter struct {
	http.ResponseWriter
	status int
}

func (w *dockerAuditWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
