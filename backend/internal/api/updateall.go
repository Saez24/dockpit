// The job "Alle aktualisieren" (docs/specs/updates-registry-settings.md §7,
// §8).
package api

import (
	"errors"
	"mime"
	"net/http"
	"slices"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/updateall"
)

const opUpdateAllStatus = "update_all_status"

// updateAllCodes are the codes these routes forward from the helper, with the
// statuses they may come with. Anything else is internal.
var updateAllCodes = map[string][]int{
	updateall.CodeInvalidInput:      {http.StatusBadRequest, http.StatusUnprocessableEntity},
	updateall.CodeCheckDisabled:     {http.StatusUnprocessableEntity, http.StatusNotFound, http.StatusMethodNotAllowed},
	updateall.CodeRateLimited:       {http.StatusTooManyRequests},
	updateall.CodeDockerUnavailable: {http.StatusServiceUnavailable},
	updateall.CodeBusy:              {http.StatusConflict},
	updateall.CodeAckRequired:       {http.StatusConflict},
	updateall.CodeDenied:            {http.StatusForbidden},
	updateall.CodeNotFound:          {http.StatusNotFound},
	"elevation_required":            {http.StatusForbidden},
}

type updateAllJob struct {
	JobID string `json:"jobId"`
}

// registerUpdateAllRoutes mirrors the helper routes. All need the
// Verwaltungszugriff; reading the status does not extend it, and Require checks
// CSRF token and origin of every changing method.
func (s *Server) registerUpdateAllRoutes(mux *http.ServeMux) {
	const path = "/api/docker/updates/all"
	mux.Handle("POST "+path+"/prepare", s.updateAllRoute(updateall.OpPrepare, s.updateAllPrepare))
	mux.Handle("POST "+path+"/apply", s.updateAllRoute(updateall.OpStart, s.updateAllApply))
	mux.Handle("GET "+path, s.updateAllRoute(opUpdateAllStatus, s.updateAllStatus))
	mux.Handle("GET "+path+"/{jobId}", s.updateAllRoute(opUpdateAllStatus, s.updateAllStatus))
	mux.Handle("POST "+path+"/{jobId}/cancel", s.updateAllRoute(updateall.OpCancel, s.updateAllCancel))
}

type updateAllHandler func(http.ResponseWriter, *http.Request, *updateall.AuditEvent)

// updateAllRoute applies the elevation gate and audits every change and every
// refused read; polling is not audited.
func (s *Server) updateAllRoute(op string, handle updateAllHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := updateall.AuditEvent{Operation: op, User: auth.UserFrom(r.Context()), Outcome: "denied"}
		require := s.auth.RequireElevated
		if op == opUpdateAllStatus {
			require = s.auth.RequireElevatedNoExtend
		}
		require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.edit == nil {
				ev.Outcome = updateall.CodeCheckDisabled
				httpjson.Error(w, http.StatusUnprocessableEntity, updateall.CodeCheckDisabled)
				return
			}
			handle(w, r, &ev)
		})).ServeHTTP(w, r)
		if op != opUpdateAllStatus || ev.Outcome == "denied" {
			s.audit.UpdateAll(r, ev)
		}
	})
}

// emptyUpdateAll refuses a request that carries a body.
func emptyUpdateAll(w http.ResponseWriter, r *http.Request, ev *updateall.AuditEvent) bool {
	if r.ContentLength == 0 && len(r.TransferEncoding) == 0 {
		return true
	}
	ev.Outcome = "invalid"
	httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
	return false
}

func (s *Server) updateAllPrepare(w http.ResponseWriter, r *http.Request, ev *updateall.AuditEvent) {
	if !emptyUpdateAll(w, r, ev) {
		return
	}
	id, err := s.edit.UpdateAllPrepare(r.Context(), auth.ElevationTokenFrom(r.Context()))
	if err != nil {
		s.updateAllFailure(w, r, ev, err)
		return
	}
	ev.Outcome, ev.JobID = "accepted", id
	httpjson.Write(w, http.StatusAccepted, updateAllJob{JobID: id})
}

// updateAllApply forwards a strictly decoded body as a newly serialised
// request.
func (s *Server) updateAllApply(w http.ResponseWriter, r *http.Request, ev *updateall.AuditEvent) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusUnsupportedMediaType, httpjson.CodeUnsupportedMedia)
		return
	}
	req, err := updateall.DecodeApply(largeBody(w, r, updateall.MaxApplyBody+1))
	if err != nil {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
		return
	}
	id, err := s.edit.UpdateAllApply(r.Context(), auth.ElevationTokenFrom(r.Context()), req)
	if err != nil {
		s.updateAllFailure(w, r, ev, err)
		return
	}
	ev.Outcome, ev.JobID = "accepted", id
	httpjson.Write(w, http.StatusAccepted, updateAllJob{JobID: id})
}

func (s *Server) updateAllCancel(w http.ResponseWriter, r *http.Request, ev *updateall.AuditEvent) {
	id := r.PathValue("jobId")
	if !updateall.ValidJobID(id) {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
		return
	}
	ev.JobID = id
	if !emptyUpdateAll(w, r, ev) {
		return
	}
	got, err := s.edit.UpdateAllCancel(r.Context(), auth.ElevationTokenFrom(r.Context()), id)
	if err != nil {
		s.updateAllFailure(w, r, ev, err)
		return
	}
	ev.Outcome = "success"
	httpjson.Write(w, http.StatusOK, updateAllJob{JobID: got})
}

// updateAllStatus serves the typed projection of a run.
func (s *Server) updateAllStatus(w http.ResponseWriter, r *http.Request, ev *updateall.AuditEvent) {
	id := r.PathValue("jobId")
	if id != "" && !updateall.ValidJobID(id) {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
		return
	}
	st, err := s.edit.UpdateAllStatus(r.Context(), auth.ElevationTokenFrom(r.Context()), id)
	if err == nil {
		err = checkUpdateAll(st, id)
	}
	if err != nil {
		s.updateAllFailure(w, r, ev, err)
		return
	}
	ev.Outcome = "success"
	httpjson.Write(w, http.StatusOK, st)
}

// updateAllFailure maps a helper error to the fixed public vocabulary; details
// go to the server log only.
func (s *Server) updateAllFailure(w http.ResponseWriter, r *http.Request, ev *updateall.AuditEvent, err error) {
	var f *helperapi.UpdateFailure
	switch {
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = "helper_unavailable"
		s.log.WarnContext(r.Context(), "update all helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case !errors.As(err, &f) || !slices.Contains(updateAllCodes[f.Code], f.Status):
		ev.Outcome = "internal"
		s.log.ErrorContext(r.Context(), "update all helper response rejected", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, httpjson.CodeInternal)
		return
	}
	ev.Outcome = f.Code
	status := f.Status
	switch f.Code {
	case "elevation_required":
		ev.Outcome = "denied"
		s.auth.RejectElevation(r.Context())
	case updateall.CodeRateLimited:
		w.Header().Set("Retry-After", "600")
	case updateall.CodeBusy:
		w.Header().Set("Retry-After", "5")
	case updateall.CodeCheckDisabled:
		status = http.StatusUnprocessableEntity // also for a missing route
	}
	httpjson.Error(w, status, httpjson.Code(f.Code))
}

var (
	updateAllPhases = setOf(updateall.PhasePreparing, updateall.PhaseReady, updateall.PhaseApplying,
		updateall.PhaseDone)
	updateAllOutcomes = setOf("", updateall.RunCompleted, updateall.RunFailed, updateall.RunCancelled,
		updateall.RunInterrupted)
	unitOutcomes = setOf("", updateall.UnitUpdated, updateall.UnitRolledBack, updateall.UnitFailed,
		updateall.UnitSkipped, updateall.UnitNotRun)
	unitSteps = setOf("", updateall.StepPull, updateall.StepCheck, updateall.StepUpdate)
)

func optionalCode(c string) bool { return c == "" || updateall.ValidCode(c) }

// checkUnit holds one unit to its schema and replaces missing lists by empty
// ones.
func checkUnit(u *updateall.Unit) error {
	stack := u.Kind == updateall.KindStack
	switch {
	case !updateall.ValidUnitID(u.ID), !stack && u.Kind != updateall.KindContainer:
		return updateBad("units.id")
	case stack && !compose.ValidName(u.Name), !stack && !dockerNameRe.MatchString(u.Name):
		return updateBad("units.name")
	case !unitSteps[u.Step], !unitOutcomes[u.Outcome], !optionalCode(u.Reason),
		u.JobID != "" && !updateall.ValidJobID(u.JobID):
		return updateBad("units.state")
	case len(u.Services) > maxJobServices, len(u.StoppedServices) > maxJobServices,
		slices.ContainsFunc(slices.Concat(u.Services, u.StoppedServices), func(s string) bool { return !compose.ValidService(s) }):
		return updateBad("units.services")
	case u.Ref != "" && !dockeredit.ValidImageRef(u.Ref):
		return updateBad("units.ref")
	case u.Changes != nil && !dockeredit.ValidLayerChanges(u.Changes):
		return updateBad("units.changes")
	case len(u.Warnings) > compose.MaxWarnings, len(u.Acknowledge) > maxUpdateWarnings:
		return updateBad("units.warnings")
	}
	known := updateWarnings
	if stack {
		known = composeAcks
	}
	if slices.ContainsFunc(u.Acknowledge, func(c string) bool { return !known[c] }) {
		return updateBad("units.acknowledge")
	}
	for _, w := range u.Warnings {
		if !composeWarningCodes[w.Code] || !composeLevels[w.Level] || w.Line < 0 ||
			!shortText(w.Service, w.Key, w.Value) ||
			w.Changes != nil && !dockeredit.ValidLayerChanges(w.Changes) {
			return updateBad("units.warnings")
		}
	}
	if u.ImageChanges != nil {
		if err := checkImageChanges(u.ImageChanges); err != nil {
			return err
		}
	}
	if t := u.SharedTag; t != nil {
		if len(t.Containers) > maxUpdateImageList || len(t.Stacks) > maxUpdateImageList ||
			slices.ContainsFunc(t.Containers, func(n string) bool { return n == "" || !safeText(n, maxStackNameText) }) ||
			slices.ContainsFunc(t.Stacks, func(n string) bool { return !dockeredit.ValidComposeProject(n) }) {
			return updateBad("units.sharedTag")
		}
		nonNilSlice(&t.Containers)
		nonNilSlice(&t.Stacks)
	}
	nonNilSlice(&u.Services)
	nonNilSlice(&u.StoppedServices)
	nonNilSlice(&u.Acknowledge)
	nonNilSlice(&u.Warnings)
	return nil
}

// checkUpdateAll checks the helper's answer for the run id, "" for any.
func checkUpdateAll(st *updateall.Status, id string) error {
	switch {
	case !updateall.ValidJobID(st.JobID), id != "" && st.JobID != id:
		return updateBad("jobId")
	case !updateAllPhases[st.Phase], !updateAllOutcomes[st.Outcome], !optionalCode(st.Reason):
		return updateBad("phase")
	case !auth.ValidUsername(st.StartedBy), st.StartedAt.IsZero():
		return updateBad("startedBy")
	case st.ConfirmNonce != "" && (!updateall.ValidJobID(st.ConfirmNonce) || st.ExpiresAt == nil):
		return updateBad("confirmNonce")
	case len(st.Units) > updateall.MaxUnits, len(st.Skipped) > updateall.MaxSkipped:
		return updateBad("lists")
	}
	for i := range st.Units {
		if err := checkUnit(&st.Units[i]); err != nil {
			return err
		}
	}
	for _, k := range st.Skipped {
		if k.Kind != updateall.KindStack && k.Kind != updateall.KindContainer || !updateall.ValidCode(k.Reason) ||
			k.Name == "" || !safeText(k.Name, maxStackNameText) || !safeText(k.Stack, maxStackNameText) ||
			!safeText(k.Service, maxStackNameText) {
			return updateBad("skipped")
		}
	}
	nonNilSlice(&st.Units)
	nonNilSlice(&st.Skipped)
	return nil
}
