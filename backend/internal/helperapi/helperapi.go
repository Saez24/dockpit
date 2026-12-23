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
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/drivesmart"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/rapl"
	"github.com/Saez24/dockpit/internal/registryauth"
	"github.com/Saez24/dockpit/internal/reqinfo"
	"github.com/Saez24/dockpit/internal/secretfolder"
	"github.com/Saez24/dockpit/internal/updateall"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

var ErrInvalidCredentials = errors.New("ungültige Anmeldedaten")
var ErrRateLimited = errors.New("PAM-Limit des Helpers erreicht")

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

// clientMaxResponseHeader bounds the response headers the client accepts
// from the helper (RC-2). It must hold the audit header of a successful
// remove (maxRemoveAuditHeader) plus the ordinary headers.
const clientMaxResponseHeader = 128 << 10

func NewClient(socket string) *Client {
	return &Client{http: &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
			MaxResponseHeaderBytes: clientMaxResponseHeader,
		},
	}}
}

func newHelperRequest(ctx context.Context, method, url string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	reqinfo.ForwardID(req)
	return req, nil
}

func (c *Client) Authenticate(ctx context.Context, user, pass string) (*AuthResponse, error) {
	body, _ := json.Marshal(AuthRequest{Username: user, Password: pass})
	req, _ := newHelperRequest(ctx, http.MethodPost, "http://helper/v1/auth", bytes.NewReader(body))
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
	case http.StatusTooManyRequests:
		return nil, ErrRateLimited
	default:
		return nil, fmt.Errorf("helper: %s", resp.Status)
	}
}

// Elevate prüft das Passwort erneut und ob der Benutzer Verwaltungszugriff haben darf.
func (c *Client) Elevate(ctx context.Context, user, pass string) (string, error) {
	body, _ := json.Marshal(AuthRequest{Username: user, Password: pass})
	req, _ := newHelperRequest(ctx, http.MethodPost, "http://helper/v1/elevate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("helper nicht erreichbar: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		var out struct{ Token string }
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out); err != nil || out.Token == "" {
			return "", errors.New("helper: ungültige verwaltungsfreigabe")
		}
		return out.Token, nil
	case http.StatusUnauthorized:
		return "", ErrInvalidCredentials
	case http.StatusTooManyRequests:
		return "", ErrRateLimited
	default:
		return "", fmt.Errorf("helper: %s", resp.Status)
	}
}

// DropElevation revokes a helper grant.
func (c *Client) DropElevation(ctx context.Context, token string) error {
	req, err := newHelperRequest(ctx, http.MethodPost, "http://helper/v1/elevate/drop", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("revoke helper grant: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("revoke helper grant: %s", resp.Status)
	}
	return nil
}

// PowerCounters liest die RAPL-Energiezähler als root (Zugriff darauf ist für normale Benutzer gesperrt).
func (c *Client) PowerCounters(ctx context.Context) ([]rapl.Counter, error) {
	req, _ := newHelperRequest(ctx, http.MethodGet, "http://helper/v1/power", nil)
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
	req, _ := newHelperRequest(ctx, http.MethodGet, "http://helper/v1/drives/smart", nil)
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
	req, _ := newHelperRequest(ctx, http.MethodGet, "http://helper/v1/setup/status", nil)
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
	req, _ := newHelperRequest(ctx, http.MethodPost, "http://helper/v1/setup/create", bytes.NewReader(body))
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
	// DockerProxy exposes the fixed Docker operation catalog (optional).
	DockerProxy http.Handler
	// StackParse is provided by the helper binary so dockpitd's socket
	// client never links the YAML decoder.
	StackParse func(context.Context, []byte, string) ([]dockeredit.StackFinding, bool)
	// StackPrepare resolves Compose inputs in memory in the helper binary.
	StackPrepare func([]byte, string, string, map[string]string) ([]byte, []dockeredit.StackFinding)
	// DockerAudit receives the authenticated actor, validated container and outcome.
	DockerAudit func(action, outcome, user, container string)
	// Edit implements the container edit operations (optional; nil keeps
	// the edit routes off, e.g. when the policy failed to load).
	Edit *dockeredit.Service
	// EditAudit receives structured edit audit events (M3).
	EditAudit func(dockeredit.AuditEvent)
	// Folders implements the secret folder operations (optional).
	Folders *secretfolder.Service
	// FolderAudit receives their audit events.
	FolderAudit func(secretfolder.AuditEvent)
	// Compose implements the stacks with Docker Compose (optional).
	Compose *compose.Service
	// ComposeAudit receives their audit events, ComposeAuditSync those that
	// must be written before the answer.
	ComposeAudit     func(compose.AuditEvent)
	ComposeAuditSync func(compose.AuditEvent) error
	// StartProbe reads container labels for the checked start (IP-6). Nil
	// refuses start and restart of every container (fail closed).
	StartProbe LabelProbe
	// Pull implements docker.image.pull (optional; nil keeps the pull
	// routes off).
	Pull *imagepull.Service
	// PullAudit receives the audit events of the pull routes that the
	// service does not record itself (denied, invalid body).
	PullAudit func(imagepull.AuditEvent)
	// Updates implements the image update check (optional; nil keeps the
	// update routes off).
	Updates *updatecheck.Service
	// UpdateAudit receives the audit events of the update routes that the
	// service does not record itself (denied, invalid body).
	UpdateAudit func(updatecheck.AuditEvent)
	// UpdateAll implements the job "Alle aktualisieren" (optional; nil keeps
	// its routes off).
	UpdateAll *updateall.Service
	// UpdateAllAudit receives the audit events of those routes that the job
	// does not record itself (denied, invalid body).
	UpdateAllAudit func(updateall.AuditEvent)
	// Registry implements the registry credential operations (optional; nil
	// keeps the routes off).
	Registry *registryauth.Service
	// ClientUID: nur dieser Unix-Benutzer darf den Helper ansprechen.
	ClientUID uint32
	// FailDelay bremst fehlgeschlagene Versuche (Brute-Force).
	FailDelay time.Duration
	// Audit receives a fixed operation/outcome and an authenticated username (when available).
	Audit      func(operation, outcome, user string)
	pamGate    pamGate
	elevations elevationGrants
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
	mux.HandleFunc("POST /v1/elevate/drop", s.handleDropElevation)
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
	if s.DockerProxy != nil {
		s.registerStackRoutes(mux)
		mux.HandleFunc("GET /containers/", s.handleDocker)
		mux.HandleFunc("POST /containers/{id}/{action}", s.handleDocker)
		// Remove routes exist with the Docker proxy even when the edit
		// module is off; they answer 503 remove_unavailable then instead
		// of a mux 404 (container-remove spec §4, RM-1).
		mux.HandleFunc("POST /v1/docker/containers/{id}/remove/preview", s.handleRemovePreview)
		mux.HandleFunc("POST /v1/docker/containers/{id}/remove", s.handleRemove)
	}
	if s.Pull != nil {
		s.registerPullRoutes(mux)
	}
	if s.Updates != nil {
		s.registerUpdateRoutes(mux)
	}
	if s.UpdateAll != nil {
		s.registerUpdateAllRoutes(mux)
	}
	if s.Registry != nil {
		s.registerRegistryRoutes(mux)
	}
	if s.Folders != nil {
		s.registerFolderRoutes(mux)
	}
	if s.Compose != nil {
		s.registerComposeRoutes(mux)
	}
	if s.Edit != nil {
		mux.HandleFunc("GET /v1/docker/containers/{id}/edit", s.handleEditInspect)
		mux.HandleFunc("POST /v1/docker/containers/{id}/edit/preview", s.handleEditPreview)
		mux.HandleFunc("POST /v1/docker/containers/{id}/edit/apply", s.handleEditApply)
		mux.HandleFunc("GET /v1/docker/edit-jobs/{jobId}", s.handleEditStatus)
		// The job of an update is read through edit-jobs as well.
		mux.HandleFunc("POST /v1/docker/containers/{id}/update/preview", s.handleUpdatePreview)
		mux.HandleFunc("POST /v1/docker/containers/{id}/update/apply", s.handleUpdateApply)
		// "create" is a fixed segment; the edit routes take full IDs only
		// and differ in segment count (container-create spec §4).
		mux.HandleFunc("POST /v1/docker/containers/create/preview", s.handleCreatePreview)
		mux.HandleFunc("POST /v1/docker/containers/create/apply", s.handleCreateApply)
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
		id := reqinfo.FromHelperHeader(r.Header)
		r.Header.Del(reqinfo.Header)
		next.ServeHTTP(w, r.WithContext(reqinfo.With(r.Context(), id, netip.Addr{})))
	})
}

func (s *Server) handleAuth(w http.ResponseWriter, r *http.Request) {
	const op = "auth"
	var req AuthRequest
	if err := httpjson.Decode(w, r, &req, 4096); err != nil || req.Username == "" || req.Password == "" ||
		strings.ContainsRune(req.Username, 0) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !s.beginPAM(w, op) {
		return
	}
	defer s.pamGate.release()
	// Falsches Passwort und fehlende Berechtigung sind von außen nicht unterscheidbar.
	if err := s.Auth(req.Username, req.Password); err != nil {
		s.audit(op, "denied", "")
		s.fail(w)
		return
	}
	groups, ok := s.Authorize(req.Username)
	if !ok {
		s.audit(op, "denied", "")
		s.fail(w)
		return
	}
	s.audit(op, "success", req.Username)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(AuthResponse{OK: true, User: req.Username, Groups: groups,
		CanElevate: s.ElevateAuthorize != nil && s.ElevateAuthorize(req.Username)})
}

func (s *Server) handleElevate(w http.ResponseWriter, r *http.Request) {
	const op = "elevate"
	var req AuthRequest
	if err := httpjson.Decode(w, r, &req, 4096); err != nil || req.Username == "" || req.Password == "" ||
		strings.ContainsRune(req.Username, 0) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !s.beginPAM(w, op) {
		return
	}
	defer s.pamGate.release()
	if err := s.Auth(req.Username, req.Password); err != nil {
		s.audit(op, "denied", "")
		s.fail(w)
		return
	}
	if _, ok := s.Authorize(req.Username); !ok || s.ElevateAuthorize == nil || !s.ElevateAuthorize(req.Username) {
		s.audit(op, "denied", "")
		s.fail(w)
		return
	}
	token, ok := s.elevations.issue(req.Username, time.Now())
	if !ok {
		s.audit(op, "limited", req.Username)
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many grants", http.StatusTooManyRequests)
		return
	}
	s.audit(op, "success", req.Username)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"needed": s.Setup.Needed()})
}

func (s *Server) handleSetupCreate(w http.ResponseWriter, r *http.Request) {
	var req SetupRequest
	if err := httpjson.Decode(w, r, &req, 4096); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	err := s.Setup.Create(req.Code, req.Username, req.Password, req.Sudo)
	var inv InvalidInput
	switch {
	case err == nil:
		s.audit("setup", "success", req.Username)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	case errors.Is(err, ErrBadCode):
		s.audit("setup", "denied", "")
		time.Sleep(s.FailDelay)
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, ErrAlreadySetup):
		http.Error(w, "conflict", http.StatusConflict)
	case errors.As(err, &inv):
		http.Error(w, string(inv), http.StatusUnprocessableEntity)
	default:
		s.audit("setup", "error", "")
		log.Print("Setup command failed.")
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *Server) audit(operation, outcome, user string) {
	if s.Audit != nil {
		s.Audit(operation, outcome, user)
	}
}

func (s *Server) beginPAM(w http.ResponseWriter, operation string) bool {
	allowed, report := s.pamGate.acquire(time.Now())
	if allowed {
		return true
	}
	if report {
		s.audit(operation, "rate_limited", "")
	}
	w.Header().Set("Retry-After", "1")
	http.Error(w, "rate limited", http.StatusTooManyRequests)
	return false
}

func (s *Server) fail(w http.ResponseWriter) {
	time.Sleep(s.FailDelay)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}
