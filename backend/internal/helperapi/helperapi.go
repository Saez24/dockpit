// Package helperapi definiert die Schnittstelle zwischen dem unprivilegierten
// Web-Dienst (dockpitd) und dem privilegierten Helper (dockpit-helper):
// HTTP über einen Unix-Socket, abgesichert durch Dateirechte und SO_PEERCRED.
package helperapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/Saez24/dockpit/internal/drivesmart"
	"github.com/Saez24/dockpit/internal/rapl"
)

var ErrInvalidCredentials = errors.New("ungültige Anmeldedaten")

type AuthRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type AuthResponse struct {
	OK         bool     `json:"ok"`
	User       string   `json:"user,omitempty"`
	Groups     []string `json:"groups,omitempty"`
	CanElevate bool     `json:"canElevate"` // darf "Verwaltungszugriff" anfordern (sudo/wheel)
}

// Ersteinrichtung
var (
	ErrBadCode      = errors.New("einrichtungscode ungültig")
	ErrAlreadySetup = errors.New("bereits eingerichtet")
)

// InvalidInput ist ein Validierungsfehler mit anzeigbarer Meldung.
type InvalidInput string

func (e InvalidInput) Error() string { return string(e) }

type SetupRequest struct {
	Code     string `json:"code"`
	Username string `json:"username"`
	Password string `json:"password"`
	Sudo     bool   `json:"sudo"`
}

// SetupBackend wird vom Helper implementiert (internal/setup).
type SetupBackend interface {
	Needed() bool
	Create(code, user, pass string, sudo bool) error
}

// ---- Client (Web-Dienst) ----

type Client struct{ http *http.Client }

func NewClient(socket string) *Client {
	return &Client{http: &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}}
}

func (c *Client) Authenticate(ctx context.Context, user, pass string) (*AuthResponse, error) {
	body, _ := json.Marshal(AuthRequest{Username: user, Password: pass})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://helper/v1/auth", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("helper nicht erreichbar: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		var out AuthResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil || !out.OK {
			return nil, ErrInvalidCredentials
		}
		return &out, nil
	case http.StatusUnauthorized:
		return nil, ErrInvalidCredentials
	default:
		return nil, fmt.Errorf("helper: %s", resp.Status)
	}
}

// Elevate prüft das Passwort erneut und ob der Benutzer Verwaltungszugriff haben darf.
func (c *Client) Elevate(ctx context.Context, user, pass string) error {
	body, _ := json.Marshal(AuthRequest{Username: user, Password: pass})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://helper/v1/elevate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("helper nicht erreichbar: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return ErrInvalidCredentials
	default:
		return fmt.Errorf("helper: %s", resp.Status)
	}
}

// PowerCounters liest die RAPL-Energiezähler als root (Zugriff darauf ist für normale Benutzer gesperrt).
func (c *Client) PowerCounters(ctx context.Context) ([]rapl.Counter, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://helper/v1/power", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("helper nicht erreichbar: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("helper: %s", resp.Status)
	}
	var out []rapl.Counter
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// DriveSMART reads a cached SMART snapshot over the privileged Unix socket.
func (c *Client) DriveSMART(ctx context.Context) (map[string]drivesmart.Reading, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://helper/v1/drives/smart", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read drive SMART: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("helper SMART: %s", resp.Status)
	}
	var readings map[string]drivesmart.Reading
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&readings); err != nil {
		return nil, fmt.Errorf("decode SMART readings: %w", err)
	}
	return readings, nil
}

func (c *Client) SetupNeeded(ctx context.Context) (bool, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://helper/v1/setup/status", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return false, fmt.Errorf("helper nicht erreichbar: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Needed bool `json:"needed"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out) != nil {
		return false, fmt.Errorf("helper: %s", resp.Status)
	}
	return out.Needed, nil
}

func (c *Client) SetupCreate(ctx context.Context, sr SetupRequest) error {
	body, _ := json.Marshal(sr)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://helper/v1/setup/create", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("helper nicht erreichbar: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusForbidden:
		return ErrBadCode
	case http.StatusConflict:
		return ErrAlreadySetup
	case http.StatusUnprocessableEntity:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return InvalidInput(strings.TrimSpace(string(b)))
	default:
		return fmt.Errorf("helper: %s", resp.Status)
	}
}

// ---- Server (Helper) ----

type Server struct {
	// Auth prüft das Passwort (PAM).
	Auth func(user, pass string) error
	// Authorize entscheidet NACH erfolgreicher Authentifizierung, ob der Benutzer
	// das Cockpit nutzen darf (z. B. Gruppenmitgliedschaft) und liefert seine Gruppen.
	Authorize func(user string) (groups []string, ok bool)
	// ElevateAuthorize: darf der Benutzer Verwaltungszugriff anfordern (sudo/wheel)?
	ElevateAuthorize func(user string) bool
	// Setup: Ersteinrichtung (optional).
	Setup SetupBackend
	// Power liefert Energiezähler (optional); wird vom Helper mit rapl.Read(sys) belegt.
	Power func() []rapl.Counter
	// SMART provides health readings for locally discovered disks.
	SMART func(context.Context) map[string]drivesmart.Reading
	// ClientUID: nur dieser Unix-Benutzer darf den Helper ansprechen.
	ClientUID uint32
	// FailDelay bremst fehlgeschlagene Versuche (Brute-Force).
	FailDelay time.Duration
}

type ctxKey struct{}

// ConnContext liest per SO_PEERCRED die Identität des Gegenübers.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ctx
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return ctx
	}
	var cred *syscall.Ucred
	_ = raw.Control(func(fd uintptr) {
		cred, _ = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if cred == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, cred)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/auth", s.handleAuth)
	mux.HandleFunc("POST /v1/elevate", s.handleElevate)
	if s.Power != nil {
		mux.HandleFunc("GET /v1/power", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(s.Power())
		})
	}
	if s.SMART != nil {
		mux.HandleFunc("GET /v1/drives/smart", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(s.SMART(r.Context()))
		})
	}
	if s.Setup != nil {
		mux.HandleFunc("GET /v1/setup/status", s.handleSetupStatus)
		mux.HandleFunc("POST /v1/setup/create", s.handleSetupCreate)
	}
	return s.peerCheck(mux)
}

func (s *Server) peerCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cred, _ := r.Context().Value(ctxKey{}).(*syscall.Ucred)
		if cred == nil || cred.Uid != s.ClientUID {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuth(w http.ResponseWriter, r *http.Request) {
	var req AuthRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Username == "" || req.Password == "" ||
		strings.ContainsRune(req.Username, 0) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// Falsches Passwort und fehlende Berechtigung sind von außen nicht unterscheidbar.
	if err := s.Auth(req.Username, req.Password); err != nil {
		s.fail(w)
		return
	}
	groups, ok := s.Authorize(req.Username)
	if !ok {
		s.fail(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(AuthResponse{OK: true, User: req.Username, Groups: groups,
		CanElevate: s.ElevateAuthorize != nil && s.ElevateAuthorize(req.Username)})
}

func (s *Server) handleElevate(w http.ResponseWriter, r *http.Request) {
	var req AuthRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Username == "" || req.Password == "" ||
		strings.ContainsRune(req.Username, 0) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.Auth(req.Username, req.Password); err != nil {
		s.fail(w)
		return
	}
	if _, ok := s.Authorize(req.Username); !ok || s.ElevateAuthorize == nil || !s.ElevateAuthorize(req.Username) {
		s.fail(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(AuthResponse{OK: true, User: req.Username, CanElevate: true})
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"needed": s.Setup.Needed()})
}

func (s *Server) handleSetupCreate(w http.ResponseWriter, r *http.Request) {
	var req SetupRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	err := s.Setup.Create(req.Code, req.Username, req.Password, req.Sudo)
	var inv InvalidInput
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	case errors.Is(err, ErrBadCode):
		time.Sleep(s.FailDelay)
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, ErrAlreadySetup):
		http.Error(w, "conflict", http.StatusConflict)
	case errors.As(err, &inv):
		http.Error(w, string(inv), http.StatusUnprocessableEntity)
	default:
		log.Printf("setup: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *Server) fail(w http.ResponseWriter) {
	time.Sleep(s.FailDelay)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}
