package api

import (
	"io"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/httpjson"
)

// Routes and projection of stop, start, remove and unregister
// (docs/specs/stack-compose.md §4, §11).

const (
	maxJobObjects   = 512
	maxRemoveCalls  = 256
	maxRemoveStacks = 64
)

func (s *Server) composeStop(c *composeRequest) error {
	if _, err := composeBody(s, c, compose.MaxSmallBody, composeEmpty); err != nil {
		return err
	}
	return s.composeJobStart(c, func(out *compose.DeployResult) error {
		return s.edit.ComposeStop(c.r.Context(), c.name, c.token, out)
	})
}

func (s *Server) composeStart(c *composeRequest) error {
	if _, err := composeBody(s, c, compose.MaxSmallBody, composeEmpty); err != nil {
		return err
	}
	return s.composeJobStart(c, func(out *compose.DeployResult) error {
		return s.edit.ComposeStart(c.r.Context(), c.name, c.token, out)
	})
}

func composeEmpty(r io.Reader) (struct{}, error) { return struct{}{}, compose.DecodeEmpty(r) }

// composeJobStart answers a request that starts a job with 202.
func (s *Server) composeJobStart(c *composeRequest, start func(*compose.DeployResult) error) error {
	// An unsupported writer keeps the server deadline.
	_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now().Add(composeDeployWrite))
	var out compose.DeployResult
	if err := start(&out); err != nil {
		return err
	}
	if !compose.ValidJobID(out.JobID) {
		return errComposeProjection
	}
	c.ev.JobID = out.JobID
	c.w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(c.w, http.StatusAccepted, out)
	return nil
}

func (s *Server) composeRemovePreview(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxSmallBody, compose.DecodeRemovePreview)
	if err != nil {
		return err
	}
	c.ev.DeleteVolumes = *req.DeleteVolumes
	_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now().Add(composeDeployWrite))
	var out compose.RemovePreview
	if err := s.edit.ComposeRemovePreview(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if err := checkComposeRemovePreview(&out, c.name, *req.DeleteVolumes); err != nil {
		return err
	}
	writeComposeJSON(c.w, out)
	return nil
}

func (s *Server) composeRemove(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxSmallBody, compose.DecodeRemove)
	if err != nil {
		return err
	}
	return s.composeJobStart(c, func(out *compose.DeployResult) error {
		return s.edit.ComposeRemove(c.r.Context(), c.name, c.token, &req, out)
	})
}

func (s *Server) composeUnregister(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxSmallBody, compose.DecodeUnregister)
	if err != nil {
		return err
	}
	var out compose.UnregisterResult
	if err := s.edit.ComposeUnregister(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if out.Name != c.name {
		return errComposeProjection
	}
	writeComposeJSON(c.w, out)
	return nil
}

var (
	reComposeCall = regexp.MustCompile(`^(POST|DELETE) /v\d+\.\d+/(containers|networks|volumes)/[A-Za-z0-9_.-]{1,255}(/stop)?(\?[a-z0-9=&]{1,64})?$`)
	removeClasses = setOf(compose.ClassOwn, compose.ClassConfirmed, compose.ClassForeign, compose.ClassOneoff)
	removeReasons = setOf("", compose.KeepChosen, compose.KeepExternal, compose.KeepInUse, compose.KeepNotOwned,
		compose.KeepUnreadable)
	removeWarnings = setOf(compose.RemoveWarnForeign, compose.RemoveWarnAnonymous, compose.RemoveWarnNetworkNamespace,
		compose.RemoveWarnDataLoss, compose.RemoveWarnReferences, compose.RemoveWarnContainerData)
)

// checkComposeRemovePreview validates the preview of the stack name.
func checkComposeRemovePreview(out *compose.RemovePreview, name string, deleteVolumes bool) error {
	ok := out.Name == name && out.DeleteVolumes == deleteVolumes && out.Containers != nil &&
		len(out.Containers) <= maxJobObjects && out.Networks != nil && out.Volumes != nil &&
		len(out.Networks)+len(out.Volumes) <= maxJobObjects && out.Warnings != nil && out.UncheckedStacks != nil &&
		len(out.UncheckedStacks) <= maxRemoveStacks && out.Calls != nil && len(out.Calls) <= maxRemoveCalls &&
		reNonce.MatchString(out.ConfirmNonce) && !out.ExpiresAt.IsZero()
	ok = ok && !slices.ContainsFunc(out.Warnings, func(w string) bool { return !removeWarnings[w] })
	ok = ok && !slices.ContainsFunc(out.UncheckedStacks, func(n string) bool { return !compose.ValidName(n) })
	ok = ok && !slices.ContainsFunc(out.Calls, func(c string) bool { return !reComposeCall.MatchString(c) })
	ok = ok && !slices.ContainsFunc(out.Containers, func(c compose.RemoveContainer) bool {
		return !shortText(c.Service, c.Name) || !removeClasses[c.Class] ||
			!slices.Contains(dockeredit.StackRemoveStates(), c.State) || c.StopTimeout < 0 || c.StopTimeout > 3600
	})
	for _, r := range slices.Concat(out.Networks, out.Volumes) {
		ok = ok && shortText(r.Name) && removeReasons[r.Reason] && r.Remove == (r.Reason == "")
	}
	if !ok {
		return errComposeProjection
	}
	return nil
}

var (
	jobKinds     = setOf(compose.KindDeploy, compose.KindStop, compose.KindStart, compose.KindRemove)
	objectKinds  = setOf(compose.ObjectContainer, compose.ObjectNetwork, compose.ObjectVolume)
	objectResult = setOf("", compose.ResultStopped, compose.ResultStarted, compose.ResultUnchanged, compose.ResultRemoved,
		compose.ResultAlreadyGone, compose.ResultKept, compose.ResultFailed)
	jobNotes = setOf(compose.NoteNetworkKept, compose.NoteVolumeKept, compose.NoteRestartFailed)
)

// validJobObjects checks the fields of a job beyond those of a deployment.
func validJobObjects(out *compose.JobStatus) bool {
	return jobKinds[out.Kind] && out.Objects != nil && len(out.Objects) <= maxJobObjects && out.Notes != nil &&
		len(out.Notes) <= maxJobObjects &&
		!slices.ContainsFunc(out.Notes, func(n string) bool { return !jobNotes[n] }) &&
		!slices.ContainsFunc(out.Objects, func(o compose.JobObject) bool {
			return !objectKinds[o.Kind] || !shortText(o.Name) || !objectResult[o.Result]
		})
}
