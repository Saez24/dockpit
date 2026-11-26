// Package api stellt die HTTP-API (/api/...) bereit.
package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/sysmon"
	"github.com/Saez24/dockpit/internal/system"
)

var idRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

type Server struct {
	Docker *docker.Client
	Auth   *auth.Manager
	Audit  *audit.Logger
	Helper *helperapi.Client
	Hub    *sysmon.Hub
	static sysmon.Static
	once   sync.Once
}

func (s *Server) Routes() http.Handler {
	pub := http.NewServeMux() // ohne Login erreichbar
	pub.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	pub.HandleFunc("POST /api/auth/login", s.Auth.Login)
	pub.HandleFunc("GET /api/setup/status", s.setupStatus)
	pub.HandleFunc("POST /api/setup", s.setupCreate)

	mux := http.NewServeMux() // alles hier erfordert Session (und CSRF bei POST)
	mux.HandleFunc("POST /api/auth/logout", s.Auth.Logout)
	mux.HandleFunc("GET /api/auth/me", s.Auth.Me)
	mux.HandleFunc("POST /api/auth/elevate", s.Auth.Elevate)
	mux.HandleFunc("POST /api/auth/drop-elevation", s.Auth.DropElevation)

	// System
	mux.HandleFunc("GET /api/system/info", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, system.GetInfo())
	})
	mux.HandleFunc("GET /api/system/metrics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"cpu":    system.GetCPU(),
			"memory": system.GetMemory(),
			"disks":  system.GetDisks(),
			"net":    system.GetNet(),
		})
	})

	// Echtzeit-Systemmonitor (Server-Sent Events) und statische Hardware-Infos
	mux.HandleFunc("GET /api/system/stream", s.systemStream)
	mux.HandleFunc("GET /api/system/static", func(w http.ResponseWriter, _ *http.Request) {
		s.once.Do(func() { s.static = sysmon.ReadStatic(sysmon.Config{}) })
		writeJSON(w, http.StatusOK, s.static)
	})

	// Docker
	mux.HandleFunc("GET /api/docker/containers", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.Docker.Containers(r.Context())
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})
	mux.HandleFunc("GET /api/docker/containers/{id}/stats", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !idRe.MatchString(id) {
			http.Error(w, "ungültige ID", http.StatusBadRequest)
			return
		}
		st, err := s.Docker.ContainerStats(r.Context(), id)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	// Zustandsändernde Aktionen erfordern Verwaltungszugriff.
	mux.Handle("POST /api/docker/containers/{id}/{action}", s.Auth.RequireElevated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !idRe.MatchString(id) {
			http.Error(w, "ungültige ID", http.StatusBadRequest)
			return
		}
		user, action := auth.UserFrom(r.Context()), r.PathValue("action")
		if err := s.Docker.Do(r.Context(), id, docker.Action(action)); err != nil {
			s.Audit.Event(r, user, "docker_"+action+"_failed", id)
			httpError(w, http.StatusBadGateway, err)
			return
		}
		s.Audit.Event(r, user, "docker_"+action, id)
		w.WriteHeader(http.StatusNoContent)
	})))

	pub.Handle("/api/", s.Auth.Require(mux))
	return securityHeaders(pub)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, err error) {
	log.Printf("fehler: %v", err)
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// ---- Ersteinrichtung (öffentlich, solange noch kein Administrator existiert) ----

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	needed, err := s.Helper.SetupNeeded(r.Context())
	if err != nil {
		httpError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"needed": needed})
}

func (s *Server) setupCreate(w http.ResponseWriter, r *http.Request) {
	if !auth.SameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req helperapi.SetupRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	tk, wait := s.Auth.Reserve(r, "setup", "")
	if tk == nil {
		s.Audit.Event(r, req.Username, "setup_blocked", "zu viele Fehlversuche")
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Zu viele Versuche. Bitte später erneut versuchen."})
		return
	}
	err := s.Helper.SetupCreate(r.Context(), req)
	var inv helperapi.InvalidInput
	switch {
	case err == nil:
		tk.Succeeded()
		s.Audit.Event(r, req.Username, "setup_admin_created", "")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case errors.Is(err, helperapi.ErrBadCode):
		tk.Failed()
		s.Audit.Event(r, req.Username, "setup_bad_code", "")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Einrichtungscode ungültig oder abgelaufen"})
	case errors.Is(err, helperapi.ErrAlreadySetup):
		tk.Aborted()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Dockpit ist bereits eingerichtet"})
	case errors.As(err, &inv):
		tk.Aborted()
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": string(inv)})
	default:
		tk.Aborted()
		s.Audit.Event(r, req.Username, "setup_error", err.Error())
		httpError(w, http.StatusBadGateway, err)
	}
}

// systemStream liefert Messwerte als Server-Sent Events. Alle Clients teilen sich einen Sampler,
// der nur läuft, solange mindestens ein Stream offen ist. Query: every=N (nur jedes N-te Bild).
func (s *Server) systemStream(w http.ResponseWriter, r *http.Request) {
	every, _ := strconv.Atoi(r.URL.Query().Get("every"))
	sub, cancel, err := s.Hub.Subscribe(auth.SessionID(r.Context()), every)
	if err != nil {
		http.Error(w, "zu viele gleichzeitige Streams", http.StatusServiceUnavailable)
		return
	}
	defer cancel()
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx: nicht puffern
	write := func(b ...[]byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second)) // WriteTimeout des Servers gilt nicht für Streams
		for _, p := range b {
			if _, err := w.Write(p); err != nil {
				return false
			}
		}
		return rc.Flush() == nil
	}
	if !write([]byte("retry: 3000\n\n")) {
		return
	}
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	check := time.NewTicker(30 * time.Second)
	defer check.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case frame := <-sub.C:
			if !write([]byte("data: "), frame, []byte("\n\n")) {
				return
			}
		case <-ping.C:
			if !write([]byte(": ping\n\n")) {
				return
			}
		case <-check.C:
			if !s.Auth.SessionValid(r.Context()) { // Session abgelaufen: Stream beenden
				write([]byte("event: session\ndata: expired\n\n"))
				return
			}
		}
	}
}
