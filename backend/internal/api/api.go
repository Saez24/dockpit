// Package api provides the Dockpit HTTP API (/api/...) and serves the web UI.
package api

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/reqinfo"
	"github.com/Saez24/dockpit/internal/sysmon"
)

// containerIDRe accepts Docker container IDs and names.
var containerIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// SetupHelper is the part of the root helper used by the setup endpoints.
type SetupHelper interface {
	SetupNeeded(ctx context.Context) (bool, error)
	SetupCreate(ctx context.Context, req helperapi.SetupRequest) error
}

// Deps are the dependencies of a Server.
type Deps struct {
	Docker  *docker.Client
	Auth    *auth.Manager
	Audit   *audit.Logger
	Helper  SetupHelper
	Edit    *helperapi.Client
	Hub     *sysmon.Hub
	Disks   *sysmon.DiskReader
	Sysmon  sysmon.Config   // paths for /api/system/static
	Logger  *slog.Logger    // required
	Proxies reqinfo.Proxies // trusted reverse proxies (zero value: none)
	Web     fs.FS           // built frontend, e.g. os.Root.FS(); nil = API only
}

// Server is the HTTP API. Create it with New.
type Server struct {
	docker  *docker.Client
	auth    *auth.Manager
	audit   *audit.Logger
	helper  SetupHelper
	edit    *helperapi.Client
	hub     *sysmon.Hub
	disks   *sysmon.DiskReader
	sysCfg  sysmon.Config
	log     *slog.Logger
	proxies reqinfo.Proxies
	web     fs.FS

	static      func() sysmon.Static
	pullStreams pullStreamGate
	pullPoll    time.Duration // status poll interval of pull streams (1 s)
	removeWait  time.Duration // deadline of a remove request (removeDeadline)
	// resolve looks up a registry name before a credential is stored.
	resolve     func(context.Context, string) ([]netip.Addr, error)
	stackBodies chan struct{} // large-body slots of save and validate (ST-37)
	stackEnds   stackEnds     // jobs whose apply_end dockpitd audited
	closeOnce   sync.Once
	shutdownCh  chan struct{}
}

// New returns a Server.
func New(d Deps) *Server {
	s := &Server{docker: d.Docker, auth: d.Auth, audit: d.Audit, helper: d.Helper, edit: d.Edit, hub: d.Hub,
		disks: d.Disks, sysCfg: d.Sysmon, log: d.Logger, proxies: d.Proxies, web: d.Web,
		shutdownCh: make(chan struct{}), pullPoll: time.Second, removeWait: removeDeadline, resolve: resolveHost,
		stackBodies: make(chan struct{}, stackLargeBodies)}
	s.static = sync.OnceValue(func() sysmon.Static { return sysmon.ReadStatic(s.sysCfg) })
	return s
}

// CloseStreams ends all running SSE streams (http.Server.Shutdown does not wait
// for them to finish on their own). Safe to call more than once.
func (s *Server) CloseStreams() { s.closeOnce.Do(func() { close(s.shutdownCh) }) }

// Handler returns the complete handler chain:
// request ID → recover/access log → security headers → cross-origin protection →
// global body limit (4 KiB) → routes.
func (s *Server) Handler() http.Handler {
	protected := http.NewServeMux() // session required (plus CSRF token for non-GET)
	protected.HandleFunc("POST /api/auth/logout", s.auth.Logout)
	protected.HandleFunc("GET /api/auth/me", s.auth.Me)
	protected.HandleFunc("POST /api/auth/elevate", s.auth.Elevate)
	protected.HandleFunc("POST /api/auth/drop-elevation", s.auth.DropElevation)

	protected.HandleFunc("GET /api/system/static", s.systemStatic)
	protected.HandleFunc("GET /api/system/stream", s.systemStream)
	protected.HandleFunc("GET /api/system/disks", s.systemDisks)
	protected.HandleFunc("GET /api/system/drives", s.systemDrives)

	protected.HandleFunc("GET /api/docker/summary", s.dockerSummary)
	protected.HandleFunc("GET /api/docker/containers", s.dockerContainers)
	protected.HandleFunc("GET /api/docker/containers/{id}/stats", s.dockerStats)
	protected.HandleFunc("GET /api/docker/networks", s.dockerNetworks)
	for _, a := range []docker.Action{docker.Start, docker.Stop, docker.Restart} {
		protected.Handle("POST /api/docker/containers/{id}/"+string(a), s.auth.RequireElevated(s.containerAction(a)))
	}

	s.registerEditRoutes(protected)
	s.registerPullRoutes(protected)
	s.registerUpdateRoutes(protected)
	s.registerUpdateAllRoutes(protected)
	s.registerRegistryRoutes(protected)
	s.registerStackRoutes(protected)
	s.registerFolderRoutes(protected)
	s.registerComposeRoutes(protected)

	root := http.NewServeMux()
	root.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		httpjson.Write(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.HandleFunc("POST /api/auth/login", s.auth.Login)
	root.HandleFunc("GET /api/setup/status", s.setupStatus)
	root.HandleFunc("POST /api/setup", s.setupCreate)
	root.Handle("/api/", s.auth.Require(jsonFallback(protected)))
	if s.web != nil {
		root.Handle("/", newWeb(s, s.web))
	} else {
		root.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
		})
	}

	return withRequestInfo(s.proxies, observe(s.log, securityHeaders(crossOrigin(s.log, limitBodies(root)))))
}

// ---- System ----

func (s *Server) systemStatic(w http.ResponseWriter, _ *http.Request) {
	httpjson.Write(w, http.StatusOK, s.static())
}

func (s *Server) systemDisks(w http.ResponseWriter, r *http.Request) {
	disks, err := s.disks.Disks(r.Context())
	if err != nil {
		s.log.ErrorContext(r.Context(), "list disks", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, httpjson.CodeInternal)
		return
	}
	httpjson.Write(w, http.StatusOK, disks)
}

// systemDrives returns whole block devices and available hardware measurements.
func (s *Server) systemDrives(w http.ResponseWriter, r *http.Request) {
	drives, err := s.disks.Drives(r.Context(), s.sysCfg)
	if err != nil {
		s.log.ErrorContext(r.Context(), "list drives", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, httpjson.CodeInternal)
		return
	}
	httpjson.Write(w, http.StatusOK, drives)
}

// ---- Docker ----

// dockerError maps Docker client errors to API errors; details go to the log only.
func (s *Server) dockerError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, docker.ErrElevationRequired):
		httpjson.Error(w, http.StatusForbidden, httpjson.CodeElevationRequired)
	case errors.Is(err, docker.ErrNotFound):
		httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
	case errors.Is(err, docker.ErrUnavailable):
		s.log.WarnContext(r.Context(), "docker unavailable", "err", err)
		httpjson.Error(w, http.StatusServiceUnavailable, httpjson.CodeDockerUnavailable)
	default:
		s.log.ErrorContext(r.Context(), "docker error", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
	}
}

func (s *Server) dockerSummary(w http.ResponseWriter, r *http.Request) {
	sum, err := s.docker.Summary(r.Context())
	if err != nil {
		s.dockerError(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, sum)
}

func (s *Server) dockerContainers(w http.ResponseWriter, r *http.Request) {
	list, err := s.docker.Containers(r.Context())
	if err != nil {
		s.dockerError(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, list)
}

// dockerNetworks lists the Docker networks for the edit form (read-only,
// session like the container list).
func (s *Server) dockerNetworks(w http.ResponseWriter, r *http.Request) {
	list, err := s.docker.Networks(r.Context())
	if err != nil {
		s.dockerError(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, list)
}

func (s *Server) dockerStats(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !containerIDRe.MatchString(id) {
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}
	st, err := s.docker.ContainerStats(r.Context(), id)
	if err != nil {
		s.dockerError(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, st)
}

// containerAction handles one fixed lifecycle action. The action comes from the
// route, never from the request, and the ID is validated before audit and Docker.
func (s *Server) containerAction(a docker.Action) http.Handler {
	event := "docker_" + string(a)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !containerIDRe.MatchString(id) {
			httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
			return
		}
		user := auth.UserFrom(r.Context())
		// The helper accepts lifecycle actions only by full ID (M5).
		full, err := s.docker.ResolveID(r.Context(), id)
		if err != nil {
			s.audit.Event(r, user, event+"_failed", id)
			s.dockerError(w, r, err)
			return
		}
		id = full
		result, err := s.docker.Do(r.Context(), id, a, auth.ElevationTokenFrom(r.Context()))
		if err != nil {
			s.audit.Event(r, user, event+"_failed", id)
			if ce, ok := errors.AsType[*docker.CheckError](err); ok {
				s.checkedStartRefused(w, r, user, id, string(a), ce)
				return
			}
			if errors.Is(err, docker.ErrEditInProgress) {
				s.audit.Edit(r, dockeredit.AuditEvent{Operation: "locked", Outcome: "locked", User: user, ContainerID: id})
				httpjson.Error(w, http.StatusConflict, "edit_in_progress")
				return
			}
			if errors.Is(err, docker.ErrElevationRequired) {
				s.auth.RejectElevation(r.Context())
			}
			s.dockerError(w, r, err)
			return
		}
		if result == docker.Unverified {
			// Started, but it exited before the helper could check its
			// mounts (image-pull spec §10.2 step 10, IP-7).
			s.audit.Event(r, user, event+"_unverified", id)
			httpjson.Write(w, http.StatusOK, map[string]string{"result": string(docker.Unverified)})
			return
		}
		s.audit.Event(r, user, event, id)
		w.WriteHeader(http.StatusNoContent)
	})
}

// checkedStartBody is the client body of a refused checked start.
type checkedStartBody struct {
	httpjson.Body
	Violations []docker.Violation `json:"violations"`
}

// checkedStartRefused answers a refused checked start of a Dockpit
// container with its fixed code and findings (image-pull spec §10.2).
func (s *Server) checkedStartRefused(w http.ResponseWriter, r *http.Request, user, id, action string, ce *docker.CheckError) {
	ev := dockeredit.AuditEvent{Operation: "checked_start", Outcome: ce.Code, User: user, ContainerID: id, Action: action}
	for _, v := range ce.Violations {
		ev.Codes = append(ev.Codes, v.Code)
	}
	s.audit.Edit(r, ev)
	if ce.Code == "busy" {
		w.Header().Set("Retry-After", "2")
	}
	httpjson.Write(w, ce.Status, checkedStartBody{Body: httpjson.Body{Error: httpjson.Code(ce.Code)}, Violations: ce.Violations})
}

// ---- Setup (public while no administrator exists) ----

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	needed, err := s.helper.SetupNeeded(r.Context())
	if err != nil {
		s.log.ErrorContext(r.Context(), "setup status", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]bool{"needed": needed})
}

func (s *Server) setupCreate(w http.ResponseWriter, r *http.Request) {
	if !auth.SameOrigin(r) {
		httpjson.Error(w, http.StatusForbidden, httpjson.CodeForbidden)
		return
	}
	var req helperapi.SetupRequest
	if err := httpjson.Decode(w, r, &req, 4096); err != nil {
		httpjson.DecodeError(w, err)
		return
	}
	// The helper validates the name only after the code check, so the audit
	// record must not carry the raw request value.
	auditUser := req.Username
	if !auth.ValidUsername(auditUser) {
		auditUser = "<invalid>"
	}
	tk, wait := s.auth.Reserve(r, "setup", "", auditUser)
	if tk == nil {
		httpjson.RateLimited(w, wait)
		return
	}
	err := s.helper.SetupCreate(r.Context(), req)
	switch {
	case err == nil:
		tk.Succeeded()
		s.audit.Event(r, auditUser, "setup_admin_created", "")
		httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
	case errors.Is(err, helperapi.ErrBadCode):
		tk.Failed()
		s.audit.Event(r, auditUser, "setup_bad_code", "")
		httpjson.Error(w, http.StatusForbidden, httpjson.CodeInvalidSetupCode)
	case errors.Is(err, helperapi.ErrAlreadySetup):
		tk.Aborted()
		httpjson.Error(w, http.StatusConflict, httpjson.CodeAlreadySetUp)
	default:
		if inv, ok := errors.AsType[helperapi.InvalidInput](err); ok {
			tk.Aborted()
			// The helper's validation messages are fixed, user-facing strings.
			httpjson.ErrorMessage(w, http.StatusUnprocessableEntity, httpjson.CodeInvalidInput, string(inv))
			return
		}
		tk.Aborted()
		s.log.ErrorContext(r.Context(), "setup create", "err", err)
		s.audit.Event(r, auditUser, "setup_error", "helper_unavailable")
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
	}
}
