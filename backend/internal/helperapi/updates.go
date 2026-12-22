// Update check operations (spec docs/specs/container-update.md §7.1) and the
// settings (docs/specs/updates-registry-settings.md §8).
package helperapi

import (
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// updateErrorBody is the error response of the update routes.
type updateErrorBody struct {
	Error string `json:"error"`
}

// registerUpdateRoutes adds list, check and the settings.
func (s *Server) registerUpdateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/docker/updates", s.handleUpdateList)
	mux.HandleFunc("POST /v1/docker/updates/check", s.handleUpdateCheck)
	mux.HandleFunc("GET /v1/settings", s.handleSettings)
	mux.HandleFunc("PUT /v1/settings/updates", s.handleUpdateInterval)
}

// updateElevated checks and extends the grant (CU-7); a failed check is
// audited as denied and answered with 403.
func (s *Server) updateElevated(w http.ResponseWriter, r *http.Request, op string) (string, bool) {
	user := s.elevations.use(bearer(r), time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.updateAudit(updatecheck.AuditEvent{Operation: op, Outcome: "denied"})
		http.Error(w, "elevation required", http.StatusForbidden)
		return "", false
	}
	return user, true
}

func (s *Server) updateAudit(ev updatecheck.AuditEvent) {
	if s.UpdateAudit != nil {
		s.UpdateAudit(ev)
	}
}

// handleUpdateList serves GET /v1/docker/updates. Like the container list it
// needs the peer check only and no registry is asked.
func (s *Server) handleUpdateList(w http.ResponseWriter, r *http.Request) {
	res, err := s.Updates.List(r.Context())
	if err != nil {
		updateError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, res)
}

// handleUpdateCheck serves POST /v1/docker/updates/check with an empty body.
func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	user, ok := s.updateElevated(w, r, updatecheck.OpCheckStart)
	if !ok {
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		s.updateAudit(updatecheck.AuditEvent{Operation: updatecheck.OpCheckStart, User: user, Outcome: "invalid"})
		writeEdit(w, http.StatusBadRequest, updateErrorBody{Error: updatecheck.CodeInvalidInput})
		return
	}
	if err := s.Updates.Check(user); err != nil {
		updateError(w, err)
		return
	}
	writeEdit(w, http.StatusAccepted, updatecheck.CheckStarted{Running: true})
}

// handleSettings serves GET /v1/settings; it needs the peer check only.
func (s *Server) handleSettings(w http.ResponseWriter, _ *http.Request) {
	writeEdit(w, http.StatusOK, s.Updates.Settings())
}

// handleUpdateInterval serves PUT /v1/settings/updates: strict
// {"intervalHours"}. The service audits old and new value.
func (s *Server) handleUpdateInterval(w http.ResponseWriter, r *http.Request) {
	user, ok := s.updateElevated(w, r, updatecheck.OpSettingsUpdate)
	if !ok {
		return
	}
	var req updatecheck.IntervalRequest
	if err := httpjson.Decode(w, r, &req, updatecheck.MaxSettingsBody); err != nil {
		s.updateAudit(updatecheck.AuditEvent{Operation: updatecheck.OpSettingsUpdate, Outcome: "invalid", User: user})
		if errors.Is(err, httpjson.ErrMediaType) {
			http.Error(w, "content type", http.StatusUnsupportedMediaType)
			return
		}
		writeEdit(w, http.StatusBadRequest, updateErrorBody{Error: updatecheck.CodeInvalidInput})
		return
	}
	if err := s.Updates.SetInterval(user, req.IntervalHours); err != nil {
		updateError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, s.Updates.Settings())
}

// updateError writes a classified error; details go to the log only.
func updateError(w http.ResponseWriter, err error) {
	var e *updatecheck.Error
	if !errors.As(err, &e) {
		log.Printf("update check: %v", err)
		writeEdit(w, http.StatusInternalServerError, updateErrorBody{Error: "internal"})
		return
	}
	if e.Status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "600")
	}
	writeEdit(w, e.Status, updateErrorBody{Error: e.Code})
}
