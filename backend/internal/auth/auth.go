// Package auth: Sessions, CSRF-Schutz und Login-Rate-Limit für die Web-API.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/helperapi"
)

const CookieName = "dockpit_session"

// Backend prüft Anmeldedaten (im Betrieb: der Root-Helper über PAM).
type Backend interface {
	Authenticate(ctx context.Context, user, pass string) (*helperapi.AuthResponse, error)
	// Elevate prüft das Passwort erneut und ob der Benutzer Verwaltungszugriff haben darf.
	Elevate(ctx context.Context, user, pass string) error
}

type session struct {
	user          string
	csrf          string
	created       time.Time
	last          time.Time
	canElevate    bool      // darf Verwaltungszugriff anfordern (Info für die UI)
	elevatedUntil time.Time // zero = eingeschränkter Zugriff
}

type Config struct {
	ElevationTTL time.Duration // Verwaltungszugriff, gleitend verlängert; Standard 15 min
	IdleTimeout  time.Duration // Standard 30 min
	MaxLifetime  time.Duration // Standard 12 h
	SecureCookie bool
	MaxFailures  int           // pro Schlüssel (IP bzw. Benutzer), Standard 5
	LockWindow   time.Duration // Standard 15 min
	Now          func() time.Time
}

type Manager struct {
	cfg     Config
	backend Backend
	audit   *audit.Logger
	mu      sync.Mutex
	byHash  map[[32]byte]*session
	fails   map[string]*failEntry
}

type failEntry struct {
	count int
	first time.Time
}

type ctxKey struct{}

func New(b Backend, a *audit.Logger, cfg Config) *Manager {
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 30 * time.Minute
	}
	if cfg.MaxLifetime == 0 {
		cfg.MaxLifetime = 12 * time.Hour
	}
	if cfg.ElevationTTL == 0 {
		cfg.ElevationTTL = 15 * time.Minute
	}
	if cfg.MaxFailures == 0 {
		cfg.MaxFailures = 5
	}
	if cfg.LockWindow == 0 {
		cfg.LockWindow = 15 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Manager{cfg: cfg, backend: b, audit: a, byHash: map[[32]byte]*session{}, fails: map[string]*failEntry{}}
}

// UserFrom liefert den angemeldeten Benutzer aus dem Request-Kontext.
func UserFrom(ctx context.Context) string {
	s, _ := ctx.Value(ctxKey{}).(*session)
	if s == nil {
		return ""
	}
	return s.user
}

// ---- Handler ----

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type meResp struct {
	User          string `json:"user"`
	CSRF          string `json:"csrfToken"`
	CanElevate    bool   `json:"canElevate"`
	Elevated      bool   `json:"elevated"`
	ElevatedUntil int64  `json:"elevatedUntil"` // Unix-Millisekunden, 0 = nicht erhöht
}

// view erzeugt die Antwort für die UI (liest veränderliche Felder unter Lock).
func (m *Manager) view(s *session) meResp {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := meResp{User: s.user, CSRF: s.csrf, CanElevate: s.canElevate}
	if m.cfg.Now().Before(s.elevatedUntil) {
		r.Elevated, r.ElevatedUntil = true, s.elevatedUntil.UnixMilli()
	}
	return r
}

func (m *Manager) Login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req loginReq
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Username == "" || req.Password == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	ukey, ikey := "u:"+strings.ToLower(req.Username), "i:"+ip
	if wait := m.blocked(ukey, ikey); wait > 0 {
		m.audit.Event(r, req.Username, "login_blocked", "zu viele Fehlversuche")
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "zu viele Versuche", http.StatusTooManyRequests)
		return
	}
	res, err := m.backend.Authenticate(r.Context(), req.Username, req.Password)
	if err != nil {
		if errors.Is(err, helperapi.ErrInvalidCredentials) {
			m.recordFail(ukey, ikey)
			m.audit.Event(r, req.Username, "login_failed", "")
			http.Error(w, "Anmeldung fehlgeschlagen", http.StatusUnauthorized)
			return
		}
		m.audit.Event(r, req.Username, "login_error", err.Error())
		http.Error(w, "Anmeldedienst nicht verfügbar", http.StatusBadGateway)
		return
	}
	m.clearFails(ukey, ikey)
	token, s := m.newSession(res.User)
	s.canElevate = res.CanElevate
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/", HttpOnly: true,
		Secure: m.cfg.SecureCookie, SameSite: http.SameSiteStrictMode,
		MaxAge: int(m.cfg.MaxLifetime.Seconds()),
	})
	m.audit.Event(r, res.User, "login_ok", "")
	writeJSON(w, http.StatusOK, m.view(s))
}

func (m *Manager) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil {
		m.mu.Lock()
		delete(m.byHash, hash(c.Value))
		m.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: m.cfg.SecureCookie, SameSite: http.SameSiteStrictMode})
	m.audit.Event(r, UserFrom(r.Context()), "logout", "")
	w.WriteHeader(http.StatusNoContent)
}

func (m *Manager) Me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.view(r.Context().Value(ctxKey{}).(*session)))
}

// Elevate schaltet "Verwaltungszugriff" nach erneuter Passworteingabe frei.
func (m *Manager) Elevate(w http.ResponseWriter, r *http.Request) {
	s := r.Context().Value(ctxKey{}).(*session)
	var req struct {
		Password string `json:"password"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Password == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	ukey, ikey := "e:"+s.user, "ei:"+ip
	if wait := m.blocked(ukey, ikey); wait > 0 {
		m.audit.Event(r, s.user, "elevate_blocked", "zu viele Fehlversuche")
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "zu viele Versuche", http.StatusTooManyRequests)
		return
	}
	if err := m.backend.Elevate(r.Context(), s.user, req.Password); err != nil {
		if errors.Is(err, helperapi.ErrInvalidCredentials) {
			m.recordFail(ukey, ikey)
			m.audit.Event(r, s.user, "elevate_failed", "")
			http.Error(w, "Passwort falsch oder keine Berechtigung", http.StatusUnauthorized)
			return
		}
		m.audit.Event(r, s.user, "elevate_error", err.Error())
		http.Error(w, "Dienst nicht verfügbar", http.StatusBadGateway)
		return
	}
	m.clearFails(ukey, ikey)
	m.mu.Lock()
	s.canElevate = true
	s.elevatedUntil = m.cfg.Now().Add(m.cfg.ElevationTTL)
	m.mu.Unlock()
	m.audit.Event(r, s.user, "elevate_ok", "")
	writeJSON(w, http.StatusOK, m.view(s))
}

// DropElevation beendet den Verwaltungszugriff.
func (m *Manager) DropElevation(w http.ResponseWriter, r *http.Request) {
	s := r.Context().Value(ctxKey{}).(*session)
	m.mu.Lock()
	s.elevatedUntil = time.Time{}
	m.mu.Unlock()
	m.audit.Event(r, s.user, "elevate_dropped", "")
	writeJSON(w, http.StatusOK, m.view(s))
}

// RequireElevated verlangt zusätzlich zum Login den Verwaltungszugriff (gleitende Verlängerung).
// Muss innerhalb von Require verwendet werden.
func (m *Manager) RequireElevated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, _ := r.Context().Value(ctxKey{}).(*session)
		if s == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		now := m.cfg.Now()
		ok := now.Before(s.elevatedUntil)
		if ok {
			s.elevatedUntil = now.Add(m.cfg.ElevationTTL)
		}
		m.mu.Unlock()
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "elevation_required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SessionValid prüft, ob die Session (aus dem Request-Kontext) noch gültig ist - OHNE sie zu verlängern.
// Für lang laufende Streams: Sie sollen die Inaktivitäts-Zeitsperre nicht aushebeln.
func (m *Manager) SessionValid(ctx context.Context) bool {
	s, _ := ctx.Value(ctxKey{}).(*session)
	if s == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.cfg.Now()
	return now.Sub(s.last) <= m.cfg.IdleTimeout && now.Sub(s.created) <= m.cfg.MaxLifetime
}

// Blocked/RecordFail/ClearFails: gemeinsames Rate-Limit auch für andere öffentliche Endpunkte.
func (m *Manager) Blocked(keys ...string) time.Duration { return m.blocked(keys...) }
func (m *Manager) RecordFail(keys ...string)            { m.recordFail(keys...) }
func (m *Manager) ClearFails(keys ...string)            { m.clearFails(keys...) }

// SameOrigin prüft den Origin-Header (für öffentliche schreibende Endpunkte).
func SameOrigin(r *http.Request) bool { return sameOrigin(r) }

// Require schützt Handler: gültige Session, bei schreibenden Methoden CSRF-Token + Origin-Prüfung.
func (m *Manager) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(CookieName)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s := m.lookup(c.Value)
		if s == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !safeMethod(r.Method) {
			if !sameOrigin(r) || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.csrf)) != 1 {
				m.audit.Event(r, s.user, "csrf_rejected", r.Method+" "+r.URL.Path)
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
	})
}

// ---- Sessions ----

func (m *Manager) newSession(user string) (string, *session) {
	token, csrf := randomToken(), randomToken()
	now := m.cfg.Now()
	s := &session{user: user, csrf: csrf, created: now, last: now}
	m.mu.Lock()
	m.byHash[hash(token)] = s
	m.mu.Unlock()
	return token, s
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
	if now.Sub(s.last) > m.cfg.IdleTimeout || now.Sub(s.created) > m.cfg.MaxLifetime {
		delete(m.byHash, h)
		return nil
	}
	s.last = now
	return s
}

// ---- Rate-Limit ----

func (m *Manager) blocked(keys ...string) time.Duration {
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	var wait time.Duration
	for _, k := range keys {
		e := m.fails[k]
		if e == nil {
			continue
		}
		if now.Sub(e.first) > m.cfg.LockWindow {
			delete(m.fails, k)
			continue
		}
		if e.count >= m.cfg.MaxFailures {
			if w := m.cfg.LockWindow - now.Sub(e.first); w > wait {
				wait = w
			}
		}
	}
	return wait
}

func (m *Manager) recordFail(keys ...string) {
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		e := m.fails[k]
		if e == nil || now.Sub(e.first) > m.cfg.LockWindow {
			m.fails[k] = &failEntry{count: 1, first: now}
			continue
		}
		e.count++
	}
}

func (m *Manager) clearFails(keys ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.fails, k)
	}
}

// ---- Helfer ----

func hash(token string) [32]byte { return sha256.Sum256([]byte(token)) }

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// sameOrigin: Ist ein Origin-Header gesetzt, muss er zum Host passen.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true // Same-Origin-Requests ohne Origin; zusätzlich schützt SameSite=Strict
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
