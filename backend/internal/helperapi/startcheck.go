// Checked start of labelled containers (image-pull spec part B, §10).
package helperapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// labelInspectTimeout bounds the label inspect before start and restart
// (spec §10.2 step 1); it is part of [dockeredit.CheckedStartBudget].
const labelInspectTimeout = dockeredit.LabelInspectTimeout

// ServerWriteTimeout is the WriteTimeout of the helper's HTTP server. It
// must exceed [dockeredit.CheckedStartBudget].
const ServerWriteTimeout = 60 * time.Second

// ErrContainerNotFound reports that Docker does not know the container.
var ErrContainerNotFound = errors.New("container not found")

// LabelProbe reads the labels of a container by its full ID. It exists
// independently of the edit module, so a container carrying the Dockpit
// job label is recognised even when the edit module is off (IP-6).
type LabelProbe interface {
	ContainerLabels(ctx context.Context, id string) (map[string]string, error)
}

// HTTPLabelProbe is the narrow Docker access of the label check: only
// GET /v1.44/containers/{id}/json, reading only Config.Labels and State.
type HTTPLabelProbe struct {
	client *http.Client
}

// NewLabelProbe returns a probe for the Docker Unix socket.
func NewLabelProbe(socket string) *HTTPLabelProbe {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	return &HTTPLabelProbe{client: &http.Client{
		Timeout:       labelInspectTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
			ResponseHeaderTimeout:  labelInspectTimeout,
			MaxResponseHeaderBytes: 16 << 10,
			MaxIdleConns:           2,
			IdleConnTimeout:        60 * time.Second,
		},
	}}
}

// ContainerLabels implements LabelProbe.
func (p *HTTPLabelProbe) ContainerLabels(ctx context.Context, id string) (map[string]string, error) {
	if !dockerFullID.MatchString(id) {
		return nil, ErrContainerNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+dockeredit.APIPrefix+"/containers/"+id+"/json", nil)
	if err != nil {
		return nil, fmt.Errorf("build label inspect: %w", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("label inspect: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrContainerNotFound
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("label inspect: status %d", resp.StatusCode)
	}
	var doc struct {
		ID     string `json:"Id"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		State struct {
			Status string `json:"Status"`
		} `json:"State"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, dockeredit.MaxInspectSize)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode label inspect: %w", err)
	}
	if doc.ID != id {
		return nil, errors.New("label inspect returned another container")
	}
	return doc.Config.Labels, nil
}

// checkedStartBody is the error body of a refused checked start.
type checkedStartBody struct {
	Error      string                 `json:"error"`
	Violations []dockeredit.Violation `json:"violations,omitempty"`
}

// startGate runs spec §10.2 steps 1-3 and, for a labelled container, the
// checked start. It reports whether it answered the request; false means
// the container has no job label and the proxy path continues as before.
func (s *Server) startGate(w http.ResponseWriter, r *http.Request, user, id, action string) bool {
	ev := dockeredit.AuditEvent{Operation: "checked_start", User: user, ContainerID: id, Action: action}
	unavailable := func(err error) bool {
		if err != nil {
			s.logStart("checked start unavailable", id, err)
		}
		ev.Outcome = "unavailable"
		s.editAudit(ev)
		s.dockerAudit(action, "unavailable", user, id)
		writeEdit(w, http.StatusServiceUnavailable, checkedStartBody{Error: dockeredit.ErrCodeStartUnavailable})
		return true
	}
	if s.StartProbe == nil {
		return unavailable(errors.New("no label probe configured"))
	}
	// 1: label detection independent of the edit module; no proxy fallback.
	ctx, cancel := context.WithTimeout(r.Context(), labelInspectTimeout)
	labels, err := s.StartProbe.ContainerLabels(ctx, id)
	timedOut := ctx.Err() != nil
	cancel()
	switch {
	case errors.Is(err, ErrContainerNotFound):
		s.dockerAudit(action, "failed", user, id)
		http.Error(w, "not found", http.StatusNotFound)
		return true
	case err != nil && timedOut:
		// A hanging daemon counts as locked (like LockedContainer).
		s.logStart("checked start: label inspect timed out", id, err)
		ev.Outcome = "locked"
		s.editAudit(ev)
		s.dockerAudit(action, "locked", user, id)
		http.Error(w, "edit in progress", http.StatusConflict)
		return true
	case err != nil:
		return unavailable(err)
	}
	// 2: without the label the proxy path stays as it was.
	if _, labelled := labels[dockeredit.JobLabel]; !labelled {
		return false
	}
	// 3: labelled and edit module off: never start (E-6).
	if s.Edit == nil {
		return unavailable(errors.New("edit module off"))
	}
	if s.Edit.LockedContainer(r.Context(), id) {
		ev.Outcome = "locked"
		s.editAudit(ev)
		s.dockerAudit(action, "locked", user, id)
		http.Error(w, "edit in progress", http.StatusConflict)
		return true
	}
	result, aev, err := s.Edit.CheckedStart(r.Context(), user, id, action)
	if aev != nil {
		s.editAudit(*aev)
	}
	if err != nil {
		s.dockerAudit(action, "failed", user, id)
		s.checkedStartError(w, err)
		return true
	}
	s.dockerAudit(action, "success", user, id)
	switch result {
	case dockeredit.StartNotModified:
		w.WriteHeader(http.StatusNotModified)
	case dockeredit.StartUnverified:
		writeEdit(w, http.StatusOK, map[string]string{"result": dockeredit.StartUnverified})
	default:
		w.WriteHeader(http.StatusNoContent)
	}
	return true
}

// checkedStartError maps a refused checked start to status and fixed code.
func (s *Server) checkedStartError(w http.ResponseWriter, err error) {
	var e *dockeredit.Error
	if !errors.As(err, &e) {
		s.logStart("checked start failed", "", err)
		writeEdit(w, http.StatusBadGateway, checkedStartBody{Error: "docker_error"})
		return
	}
	if e.Err != nil {
		s.logStart("checked start "+e.Code, "", e.Err)
	}
	status := http.StatusBadGateway
	switch e.Code {
	case dockeredit.ErrCodeNotFound:
		status = http.StatusNotFound
	case dockeredit.ErrCodeBusy:
		status = http.StatusConflict
	case dockeredit.ErrCodePolicy, dockeredit.ErrCodeUnsupported:
		status = http.StatusUnprocessableEntity
	case dockeredit.ErrCodeStartUnavailable:
		status = http.StatusServiceUnavailable
	default:
		e = &dockeredit.Error{Code: "docker_error"}
	}
	writeEdit(w, status, checkedStartBody{Error: e.Code, Violations: e.Violations})
}

func (s *Server) dockerAudit(action, outcome, user, id string) {
	if s.DockerAudit != nil {
		s.DockerAudit(action, outcome, user, id)
	}
}

// logStart writes the details of a refused checked start to the helper log.
func (s *Server) logStart(msg, id string, err error) {
	log.Printf("%s: container %q: %v", msg, id, err)
}
