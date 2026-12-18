// Package auth implements sessions, CSRF protection, login rate limiting and the
// elevated "Verwaltungszugriff" for the Dockpit web API.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/reqinfo"
)

// CookieName is the name of the session cookie.
const CookieName = "dockpit_session"

// usernameRe is the whitelist for login names checked before any rate-limit
// bookkeeping (keeps junk out of the limiter map) and before PAM is called.
var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]{0,63}$`)

const maxPasswordLen = 1024

// ValidUsername reports whether name passes the login-name whitelist. Callers use
// it to keep unchecked input out of audit records.
func ValidUsername(name string) bool { return usernameRe.MatchString(name) }

// Backend checks credentials (in production: the root helper via PAM).
type Backend interface {
	Authenticate(ctx context.Context, user, pass string) (*helperapi.AuthResponse, error)
	// Elevate re-checks the password and returns the helper's Verwaltungszugriff token.
	Elevate(ctx context.Context, user, pass string) (string, error)
	// DropElevation revokes a helper-issued token.
	DropElevation(ctx context.Context, token string) error
}

type session struct {
	id                string   // non-secret identifier (per-session limits, logs)
	hash              [32]byte // map key: SHA-256 of the cookie token
	user              string
	csrf              string
	created           time.Time
	last              time.Time
	canElevate        bool      // may request Verwaltungszugriff (UI hint)
	elevatedAt        time.Time // start of the current elevation
	elevatedUntil     time.Time // zero = restricted access
	elevationToken    string
	elevationRevision uint64 // guards against revocation during the PAM check
	done              chan struct{}
}

// Config configures a Manager. Zero values select the documented defaults.
type Config struct {
	ElevationTTL       time.Duration // sliding Verwaltungszugriff; default 15 min
	ElevationMax       time.Duration // absolute cap of one elevation; default 60 min
	IdleTimeout        time.Duration // default 30 min
	MaxLifetime        time.Duration // default 12 h
	SecureCookie       bool
	MaxFailures        int           // per IP (hard lock) and per user (start of backoff); default 5
	LockWindow         time.Duration // IP lock / failure memory; default 15 min
	UserBackoffMax     time.Duration // cap of the per-user delay; default 30 s
	MaxSessions        int           // default 1024
	MaxSessionsPerUser int           // default 16
	MaxLimitIPs        int           // cap of tracked client IPs; default 10000
	MaxLimitUsers      int           // cap of tracked user names; default 10000
	JanitorInterval    time.Duration // default 1 min
	Logger             *slog.Logger  // default: discard
	Now                func() time.Time
}

// Manager holds all sessions in memory. It is safe for concurrent use.
type Manager struct {
	cfg     Config
	backend Backend
	audit   *audit.Logger
	log     *slog.Logger
	limit   *limiter

	mu     sync.Mutex
	byHash map[[32]byte]*session
}

type ctxKey struct{}
type elevationKey struct{}

// ElevationTokenFrom returns the server-side helper token set by RequireElevated.
func ElevationTokenFrom(ctx context.Context) string {
	token, _ := ctx.Value(elevationKey{}).(string)
	return token
}

// New returns a Manager. Call Run to start the janitor.
func New(b Backend, a *audit.Logger, cfg Config) *Manager {
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&cfg.IdleTimeout, 30*time.Minute)
	def(&cfg.MaxLifetime, 12*time.Hour)
	def(&cfg.ElevationTTL, 15*time.Minute)
	def(&cfg.ElevationMax, 60*time.Minute)
	def(&cfg.LockWindow, 15*time.Minute)
	def(&cfg.UserBackoffMax, 30*time.Second)
	def(&cfg.JanitorInterval, time.Minute)
	if cfg.MaxFailures == 0 {
		cfg.MaxFailures = 5
	}
	if cfg.MaxSessions == 0 {
		cfg.MaxSessions = 1024
	}
	if cfg.MaxSessionsPerUser == 0 {
		cfg.MaxSessionsPerUser = 16
	}
	if cfg.MaxLimitIPs == 0 {
		cfg.MaxLimitIPs = 10000
	}
	if cfg.MaxLimitUsers == 0 {
		cfg.MaxLimitUsers = 10000
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Manager{
		cfg: cfg, backend: b, audit: a, log: cfg.Logger,
		limit:  newLimiter(cfg.MaxFailures, cfg.LockWindow, cfg.UserBackoffMax, cfg.MaxLimitIPs, cfg.MaxLimitUsers),
		byHash: map[[32]byte]*session{},
	}
}

// Run removes expired sessions and rate-limit entries until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(m.cfg.JanitorInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.prune()
		}
	}
}

func (m *Manager) prune() {
	now := m.cfg.Now()
	m.mu.Lock()
	for _, s := range m.byHash {
		if m.expired(s, now) {
			m.revokeLocked(s)
		}
	}
	m.mu.Unlock()
	m.limit.prune(now)
	for scope, n := range m.limit.flushFull(now) {
		m.recordTableFull(nil, scope, "", n)
	}
}

func sessionFrom(ctx context.Context) (*session, bool) {
	s, ok := ctx.Value(ctxKey{}).(*session)
	return s, ok && s != nil
}

// UserFrom returns the logged-in user from the request context, or "".
func UserFrom(ctx context.Context) string {
	if s, ok := sessionFrom(ctx); ok {
		return s.user
	}
	return ""
}

// SessionID returns a non-secret identifier of the session in ctx, or "".
func SessionID(ctx context.Context) string {
	if s, ok := sessionFrom(ctx); ok {
		return s.id
	}
	return ""
}

var closedCh = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// SessionDone returns a channel that is closed when the session in ctx is revoked
// (logout, expiry found by the janitor, eviction). Without a session it is closed.
func (m *Manager) SessionDone(ctx context.Context) <-chan struct{} {
	if s, ok := sessionFrom(ctx); ok {
		return s.done
	}
	return closedCh
}

// ---- Handlers ----

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type meResp struct {
	User          string `json:"user"`
	CSRF          string `json:"csrfToken"`
	CanElevate    bool   `json:"canElevate"`
	Elevated      bool   `json:"elevated"`
	ElevatedUntil int64  `json:"elevatedUntil"` // Unix ms, 0 = not elevated
}

// view builds the UI response (reads mutable fields under the lock).
func (m *Manager) view(s *session) meResp {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := meResp{User: s.user, CSRF: s.csrf, CanElevate: s.canElevate}
	if m.cfg.Now().Before(s.elevatedUntil) {
		r.Elevated, r.ElevatedUntil = true, s.elevatedUntil.UnixMilli()
	}
	return r
}

func validPassword(p string) bool {
	return p != "" && len(p) <= maxPasswordLen && !strings.ContainsRune(p, 0)
}

// Reserve reserves a rate-limited attempt for scope ("login", "elevate" or
// "setup") from the client of r, optionally also for user. If the attempt is
// blocked, it returns nil and the time to wait and records <scope>_blocked for
// auditUser. A rejection because the table is full has the reason
// limit_table_full and is recorded at most once per minute and scope, with an
// alarm in the server log; the client sees no difference.
func (m *Manager) Reserve(r *http.Request, scope, user, auditUser string) (*Ticket, time.Duration) {
	ukey := ""
	if user != "" {
		ukey = userLimitKey(scope, user)
	}
	tk, wait, full := m.limit.reserveChecked(m.cfg.Now, ipLimitKey(scope, reqinfo.LimitKey(reqinfo.ClientIP(r))), ukey)
	switch {
	case tk != nil:
	case !full:
		m.audit.Event(r, auditUser, scope+"_blocked", "rate limit")
	default:
		if n, report := m.limit.reportFull(scope, m.cfg.Now()); report {
			m.recordTableFull(r, scope, auditUser, n)
		}
	}
	return tk, wait
}

// recordTableFull writes the audit record and the alarm for a full rate limit
// table. r is nil for the summary written by the janitor.
func (m *Manager) recordTableFull(r *http.Request, scope, user string, suppressed int) {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	m.audit.Event(r, user, scope+"_blocked", fmt.Sprintf("limit_table_full suppressed=%d", suppressed))
	m.log.ErrorContext(ctx, "ALARM: rate limit table full, new clients are rejected; possible attack",
		"reason", "limit_table_full", "scope", scope, "suppressed", suppressed)
}

// Login handles POST /api/auth/login.
func (m *Manager) Login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		httpjson.Error(w, http.StatusForbidden, httpjson.CodeForbidden)
		return
	}
	var req loginReq
	if err := httpjson.Decode(w, r, &req, 4096); err != nil {
		httpjson.DecodeError(w, err)
		return
	}
	if !usernameRe.MatchString(req.Username) || !validPassword(req.Password) {
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}
	tk, wait := m.Reserve(r, "login", req.Username, req.Username)
	if tk == nil {
		httpjson.RateLimited(w, wait)
		return
	}
	res, err := m.backend.Authenticate(r.Context(), req.Username, req.Password)
	if err != nil {
		if errors.Is(err, helperapi.ErrInvalidCredentials) {
			tk.Failed()
			m.audit.Event(r, req.Username, "login_failed", "")
			httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeInvalidCredentials)
			return
		}
		tk.Aborted()
		if errors.Is(err, helperapi.ErrRateLimited) {
			m.audit.Event(r, req.Username, "login_blocked", "helper rate limit")
			httpjson.RateLimited(w, time.Second)
			return
		}
		m.log.ErrorContext(r.Context(), "login: auth backend", "err", err)
		m.audit.Event(r, req.Username, "login_error", "helper_unavailable")
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	}
	tk.Succeeded()
	token, s := m.newSession(res.User, res.CanElevate)
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/", HttpOnly: true,
		Secure: m.cfg.SecureCookie, SameSite: http.SameSiteStrictMode,
		MaxAge: int(m.cfg.MaxLifetime.Seconds()),
	})
	m.audit.Event(r, res.User, "login_ok", "")
	httpjson.Write(w, http.StatusOK, m.view(s))
}

// Logout handles POST /api/auth/logout: the session is revoked server-side and
// running streams of this session end.
func (m *Manager) Logout(w http.ResponseWriter, r *http.Request) {
	if s, ok := sessionFrom(r.Context()); ok {
		m.mu.Lock()
		token := s.clearElevationLocked()
		m.revokeLocked(s)
		m.mu.Unlock()
		m.dropHelperElevation(r.Context(), token)
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: m.cfg.SecureCookie, SameSite: http.SameSiteStrictMode})
	m.audit.Event(r, UserFrom(r.Context()), "logout", "")
	w.WriteHeader(http.StatusNoContent)
}

// Me handles GET /api/auth/me.
func (m *Manager) Me(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r.Context())
	if !ok {
		httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
		return
	}
	httpjson.Write(w, http.StatusOK, m.view(s))
}

// Elevate grants Verwaltungszugriff after the password was entered again.
func (m *Manager) Elevate(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r.Context())
	if !ok {
		httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
		return
	}
	m.mu.Lock()
	revision := s.elevationRevision
	m.mu.Unlock()
	var req struct {
		Password string `json:"password"`
	}
	if err := httpjson.Decode(w, r, &req, 4096); err != nil {
		httpjson.DecodeError(w, err)
		return
	}
	if !validPassword(req.Password) {
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}
	tk, wait := m.Reserve(r, "elevate", s.user, s.user)
	if tk == nil {
		httpjson.RateLimited(w, wait)
		return
	}
	token, err := m.backend.Elevate(r.Context(), s.user, req.Password)
	if err == nil && token == "" {
		err = errors.New("helper returned no elevation token")
	}
	if err != nil {
		if errors.Is(err, helperapi.ErrInvalidCredentials) {
			tk.Failed()
			m.audit.Event(r, s.user, "elevate_failed", "")
			httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeInvalidCredentials)
			return
		}
		tk.Aborted()
		if errors.Is(err, helperapi.ErrRateLimited) {
			m.audit.Event(r, s.user, "elevate_blocked", "helper rate limit")
			httpjson.RateLimited(w, time.Second)
			return
		}
		m.log.ErrorContext(r.Context(), "elevate: auth backend", "err", err)
		m.audit.Event(r, s.user, "elevate_error", "helper_unavailable")
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	}
	tk.Succeeded()
	m.mu.Lock()
	now := m.cfg.Now()
	if m.byHash[s.hash] != s || m.expired(s, now) || s.elevationRevision != revision {
		m.mu.Unlock()
		m.dropHelperElevation(r.Context(), token)
		httpjson.Error(w, http.StatusConflict, httpjson.CodeElevationRequired)
		return
	}
	priorToken := s.elevationToken
	s.elevationRevision++
	s.elevationToken = token
	s.canElevate = true
	s.elevatedAt = now
	s.elevatedUntil = now.Add(min(m.cfg.ElevationTTL, m.cfg.ElevationMax))
	m.mu.Unlock()
	m.dropHelperElevation(r.Context(), priorToken)
	m.audit.Event(r, s.user, "elevate_ok", "")
	httpjson.Write(w, http.StatusOK, m.view(s))
}

// DropElevation ends Verwaltungszugriff.
func (m *Manager) DropElevation(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r.Context())
	if !ok {
		httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
		return
	}
	m.mu.Lock()
	token := s.clearElevationLocked()
	m.mu.Unlock()
	m.dropHelperElevation(r.Context(), token)
	m.audit.Event(r, s.user, "elevate_dropped", "")
	httpjson.Write(w, http.StatusOK, m.view(s))
}

// RejectElevation clears the local grant if the helper rejected the current token.
func (m *Manager) RejectElevation(ctx context.Context) {
	s, ok := sessionFrom(ctx)
	token := ElevationTokenFrom(ctx)
	if !ok || token == "" {
		return
	}
	m.mu.Lock()
	if s.elevationToken == token {
		s.clearElevationLocked()
	}
	m.mu.Unlock()
}

// clearElevationLocked clears the web grant before removal of the helper grant.
func (s *session) clearElevationLocked() string {
	token := s.elevationToken
	s.elevationRevision++
	s.elevationToken = ""
	s.elevatedUntil = time.Time{}
	return token
}

// dropHelperElevation attempts revocation even if the browser disconnects.
// If the helper cannot be reached, its expiry still limits the grant.
func (m *Manager) dropHelperElevation(ctx context.Context, token string) {
	if token == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := m.backend.DropElevation(ctx, token); err != nil {
		m.log.WarnContext(ctx, "could not revoke helper elevation", "err", err)
	}
}

// RequireElevated additionally requires Verwaltungszugriff. Every use extends it
// by ElevationTTL, but never beyond ElevationMax after it was granted.
// Must be used inside Require.
func (m *Manager) RequireElevated(next http.Handler) http.Handler {
	return m.requireElevated(next, true)
}

// RequireElevatedNoExtend requires Verwaltungszugriff like RequireElevated
// but never extends it. Polling routes (image pull config, status and
// stream) use it, so polling cannot keep the elevation open (image-pull
// spec §5, IP-1). Must be used inside Require.
func (m *Manager) RequireElevatedNoExtend(next http.Handler) http.Handler {
	return m.requireElevated(next, false)
}

func (m *Manager) requireElevated(next http.Handler, extend bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := sessionFrom(r.Context())
		if !ok {
			httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
			return
		}
		m.mu.Lock()
		now := m.cfg.Now()
		token := s.elevationToken
		elevated := m.byHash[s.hash] == s && !m.expired(s, now) && token != "" && now.Before(s.elevatedUntil)
		if elevated && extend {
			s.elevatedUntil = minTime(now.Add(m.cfg.ElevationTTL), s.elevatedAt.Add(m.cfg.ElevationMax))
		}
		m.mu.Unlock()
		if !elevated {
			httpjson.Error(w, http.StatusForbidden, httpjson.CodeElevationRequired)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), elevationKey{}, token)))
	})
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// SessionValid reports whether the session in ctx is still valid WITHOUT extending
// it. Long-running streams use it so they cannot defeat the idle timeout.
func (m *Manager) SessionValid(ctx context.Context) bool {
	s, ok := sessionFrom(ctx)
	if !ok {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byHash[s.hash] == s && !m.expired(s, m.cfg.Now())
}

// ElevationValid reports whether the session in ctx is still valid and
// still elevated with the helper token that RequireElevated(NoExtend) put
// into ctx, WITHOUT extending session or elevation. Long-running streams
// check it before every helper poll (image-pull spec §8, IP-1).
func (m *Manager) ElevationValid(ctx context.Context) bool {
	s, ok := sessionFrom(ctx)
	token := ElevationTokenFrom(ctx)
	if !ok || token == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.cfg.Now()
	return m.byHash[s.hash] == s && !m.expired(s, now) && s.elevationToken == token && now.Before(s.elevatedUntil)
}

// SameOrigin reports whether a present Origin header matches the Host (for public
// state-changing endpoints).
func SameOrigin(r *http.Request) bool { return sameOrigin(r) }

// Require protects handlers: valid session; for state-changing methods also the
// CSRF token (header X-CSRF-Token) and the Origin check.
func (m *Manager) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(CookieName)
		if err != nil {
			httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
			return
		}
		s := m.lookup(c.Value)
		if s == nil {
			httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
			return
		}
		if !safeMethod(r.Method) {
			if !sameOrigin(r) || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.csrf)) != 1 {
				m.audit.Event(r, s.user, "csrf_rejected", r.Method+" "+r.URL.Path)
				httpjson.Error(w, http.StatusForbidden, httpjson.CodeForbidden)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
	})
}

// ---- Sessions ----

func (m *Manager) expired(s *session, now time.Time) bool {
	return now.Sub(s.last) > m.cfg.IdleTimeout || now.Sub(s.created) > m.cfg.MaxLifetime
}

// revokeLocked removes s and closes its done channel. Caller holds mu.
func (m *Manager) revokeLocked(s *session) {
	if m.byHash[s.hash] != s {
		return // already revoked
	}
	delete(m.byHash, s.hash)
	close(s.done)
}

func (m *Manager) newSession(user string, canElevate bool) (string, *session) {
	token := rand.Text()
	now := m.cfg.Now()
	s := &session{id: rand.Text(), hash: hash(token), user: user, csrf: rand.Text(),
		created: now, last: now, canElevate: canElevate, done: make(chan struct{})}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.makeRoomLocked(user, now)
	m.byHash[s.hash] = s
	return token, s
}

// makeRoomLocked enforces MaxSessions and MaxSessionsPerUser by dropping expired
// sessions first and then the least recently used ones.
func (m *Manager) makeRoomLocked(user string, now time.Time) {
	var oldestAll, oldestUser *session
	perUser := 0
	for _, s := range m.byHash {
		if m.expired(s, now) {
			m.revokeLocked(s)
			continue
		}
		if oldestAll == nil || s.last.Before(oldestAll.last) {
			oldestAll = s
		}
		if s.user == user {
			perUser++
			if oldestUser == nil || s.last.Before(oldestUser.last) {
				oldestUser = s
			}
		}
	}
	if perUser >= m.cfg.MaxSessionsPerUser {
		m.revokeLocked(oldestUser)
	} else if len(m.byHash) >= m.cfg.MaxSessions {
		m.revokeLocked(oldestAll)
	}
}

func (m *Manager) lookup(token string) *session {
	h := hash(token)
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byHash[h]
	if s == nil {
		return nil
	}
	if m.expired(s, now) {
		m.revokeLocked(s)
		return nil
	}
	s.last = now
	return s
}

func (m *Manager) sessionCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.byHash)
}

// ---- Helpers ----

func hash(token string) [32]byte { return sha256.Sum256([]byte(token)) }

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// sameOrigin: if an Origin header is present it must match the Host.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true // same-origin requests without Origin; SameSite=Strict and CrossOriginProtection also apply
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}
