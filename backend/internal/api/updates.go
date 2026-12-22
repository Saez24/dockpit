// Update check routes (spec docs/specs/container-update.md §7.2) and settings
// (docs/specs/updates-registry-settings.md §8).
package api

import (
	"errors"
	"net/http"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// updateCodes are the codes the update routes forward from the helper, with
// the statuses they may come with. Anything else is internal.
var updateCodes = map[string][]int{
	updatecheck.CodeInvalidInput:      {http.StatusBadRequest, http.StatusUnprocessableEntity},
	updatecheck.CodeCheckDisabled:     {http.StatusUnprocessableEntity, http.StatusNotFound, http.StatusMethodNotAllowed},
	updatecheck.CodeRateLimited:       {http.StatusTooManyRequests},
	updatecheck.CodeDockerUnavailable: {http.StatusServiceUnavailable},
	"elevation_required":              {http.StatusForbidden},
}

// registerUpdateRoutes adds the update check and settings routes. List and
// settings are readable like the container list; check and changes need the
// Verwaltungszugriff, and Require checks CSRF token and origin of every
// changing method.
func (s *Server) registerUpdateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/docker/updates", s.updateList)
	mux.Handle("POST /api/docker/updates/check", s.updateRoute(updatecheck.OpCheckStart, s.updateCheck))
	mux.HandleFunc("GET /api/settings", s.settingsGet)
	mux.Handle("PUT /api/settings/updates", s.updateRoute(updatecheck.OpSettingsUpdate, s.settingsUpdates))
}

type updateHandler func(http.ResponseWriter, *http.Request, *updatecheck.AuditEvent)

// updateRoute applies the elevation gate and audits every outcome.
func (s *Server) updateRoute(op string, handle updateHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := updatecheck.AuditEvent{Operation: op, User: auth.UserFrom(r.Context()), Outcome: "denied"}
		s.auth.RequireElevated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.edit == nil {
				ev.Outcome = updatecheck.CodeCheckDisabled
				httpjson.Error(w, http.StatusUnprocessableEntity, updatecheck.CodeCheckDisabled)
				return
			}
			handle(w, r, &ev)
		})).ServeHTTP(w, r)
		s.audit.Update(r, ev)
	})
}

// updateOff answers the list when there is no helper module.
func updateOff() *updatecheck.List {
	return &updatecheck.List{Reason: updatecheck.ReasonUnavailable, Containers: []updatecheck.Container{}}
}

// updateList serves the typed projection of the helper answer: unknown fields
// are dropped, anything outside the schema fails the request.
func (s *Server) updateList(w http.ResponseWriter, r *http.Request) {
	if s.edit == nil {
		httpjson.Write(w, http.StatusOK, updateOff())
		return
	}
	res, err := s.edit.Updates(r.Context())
	if err != nil {
		var f *helperapi.UpdateFailure
		if errors.As(err, &f) && f.Code == updatecheck.CodeCheckDisabled {
			httpjson.Write(w, http.StatusOK, updateOff())
			return
		}
		s.updateFailure(w, r, nil, err)
		return
	}
	httpjson.Write(w, http.StatusOK, res)
}

// updateCheck starts a run; the body must be empty.
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request, ev *updatecheck.AuditEvent) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
		return
	}
	if err := s.edit.UpdateCheck(r.Context(), auth.ElevationTokenFrom(r.Context())); err != nil {
		s.updateFailure(w, r, ev, err)
		return
	}
	// The helper does not tell a new run from a running one.
	ev.Outcome = "accepted"
	httpjson.Write(w, http.StatusAccepted, updatecheck.CheckStarted{Running: true})
}

// settingsOff answers settings.get when there is no helper module.
func settingsOff() *updatecheck.Settings {
	return &updatecheck.Settings{UpdateIntervalHours: 24, Source: updatecheck.SourceDefault,
		Registries: []updatecheck.SettingsRegistry{}, Reason: updatecheck.ReasonUnavailable}
}

// settingsGet serves the typed projection of the settings.
func (s *Server) settingsGet(w http.ResponseWriter, r *http.Request) {
	if s.edit == nil {
		httpjson.Write(w, http.StatusOK, settingsOff())
		return
	}
	res, err := s.edit.Settings(r.Context())
	if err != nil {
		var f *helperapi.UpdateFailure
		if errors.As(err, &f) && f.Code == updatecheck.CodeCheckDisabled {
			httpjson.Write(w, http.StatusOK, settingsOff())
			return
		}
		s.updateFailure(w, r, nil, err)
		return
	}
	httpjson.Write(w, http.StatusOK, res)
}

// settingsUpdates forwards a strictly decoded {"intervalHours"} as a newly
// serialised request.
func (s *Server) settingsUpdates(w http.ResponseWriter, r *http.Request, ev *updatecheck.AuditEvent) {
	var req updatecheck.IntervalRequest
	if err := httpjson.Decode(w, r, &req, updatecheck.MaxSettingsBody); err != nil {
		ev.Outcome = "invalid"
		if errors.Is(err, httpjson.ErrMediaType) {
			httpjson.Error(w, http.StatusUnsupportedMediaType, httpjson.CodeUnsupportedMedia)
			return
		}
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
		return
	}
	if !req.Valid() {
		ev.Outcome = updatecheck.CodeInvalidInput
		httpjson.Error(w, http.StatusUnprocessableEntity, httpjson.CodeInvalidInput)
		return
	}
	ev.NewHours = req.IntervalHours
	res, err := s.edit.SetUpdateInterval(r.Context(), auth.ElevationTokenFrom(r.Context()), req)
	if err != nil {
		s.updateFailure(w, r, ev, err)
		return
	}
	ev.Outcome = "success"
	httpjson.Write(w, http.StatusOK, res)
}

// updateFailure maps a helper error to the fixed public vocabulary; details
// go to the server log only. ev is nil for the list.
func (s *Server) updateFailure(w http.ResponseWriter, r *http.Request, ev *updatecheck.AuditEvent, err error) {
	if ev == nil {
		ev = &updatecheck.AuditEvent{}
	}
	var f *helperapi.UpdateFailure
	switch {
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = "helper_unavailable"
		s.log.WarnContext(r.Context(), "update helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case !errors.As(err, &f) || !allowedUpdateStatus(f):
		ev.Outcome = "internal"
		s.log.ErrorContext(r.Context(), "update helper response rejected", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, httpjson.CodeInternal)
		return
	}
	ev.Outcome = f.Code
	status := f.Status
	switch f.Code {
	case "elevation_required":
		ev.Outcome = "denied"
		s.auth.RejectElevation(r.Context())
	case updatecheck.CodeRateLimited:
		w.Header().Set("Retry-After", "600")
	case updatecheck.CodeCheckDisabled:
		status = http.StatusUnprocessableEntity // also for a missing route
	}
	httpjson.Error(w, status, httpjson.Code(f.Code))
}

func allowedUpdateStatus(f *helperapi.UpdateFailure) bool {
	for _, st := range updateCodes[f.Code] {
		if st == f.Status {
			return true
		}
	}
	return false
}
