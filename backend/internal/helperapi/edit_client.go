package helperapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// EditFailure contains only classified helper errors, never raw response text.
type EditFailure struct {
	Status     int
	Code       string
	Violations []dockeredit.Violation
	// State is the blocking state of container_not_stopped (remove).
	State string
	// ContainerStatus, CheckCode and PullRef detail update preview refusals.
	ContainerStatus string
	CheckCode       string
	PullRef         string
}

func (e *EditFailure) Error() string {
	return fmt.Sprintf("helper edit: HTTP %d (%s)", e.Status, e.Code)
}

// ErrEditUnavailable indicates a socket failure.
var ErrEditUnavailable = errors.New("helper edit unavailable")

// InspectEdit loads the editable container configuration.
func (c *Client) InspectEdit(ctx context.Context, id, token string, out *dockeredit.InspectResult) (*dockeredit.AuditEvent, error) {
	return c.editRequest(ctx, http.MethodGet, "/v1/docker/containers/"+id+"/edit", token, nil, http.StatusOK, out)
}

// PreviewEdit asks the helper to validate and preview a typed specification.
func (c *Client) PreviewEdit(ctx context.Context, id, token string, req *dockeredit.PreviewRequest, out *dockeredit.PreviewResult) (*dockeredit.AuditEvent, error) {
	return c.editRequest(ctx, http.MethodPost, "/v1/docker/containers/"+id+"/edit/preview", token, req, http.StatusOK, out)
}

// UpdatePreviewClientTimeout bounds [Client.PreviewUpdate]: the helper asks
// the registry (30 s) within a budget of 45 s.
const UpdatePreviewClientTimeout = 55 * time.Second

// UpdateApplyClientTimeout bounds [Client.ApplyUpdate]: the helper reads the
// change list of the container, at most 10 s, before it starts the job.
const UpdateApplyClientTimeout = 30 * time.Second

// PreviewUpdate asks the helper to check and preview the update of a
// container (container-update spec §7.1).
func (c *Client) PreviewUpdate(ctx context.Context, id, token string, req *dockeredit.UpdatePreviewRequest, out *dockeredit.UpdatePreviewResult) (*dockeredit.AuditEvent, error) {
	client := *c.http
	client.Timeout = UpdatePreviewClientTimeout
	resp, err := c.doEdit(ctx, &client, http.MethodPost, "/v1/docker/containers/"+id+"/update/preview", token, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return decodeEdit(resp, http.StatusOK, out)
}

// ApplyUpdate starts an update job.
func (c *Client) ApplyUpdate(ctx context.Context, id, token string, req *dockeredit.UpdateApplyRequest, out *EditJob) (*dockeredit.AuditEvent, error) {
	client := *c.http
	client.Timeout = UpdateApplyClientTimeout
	resp, err := c.doEdit(ctx, &client, http.MethodPost, "/v1/docker/containers/"+id+"/update/apply", token, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return decodeEdit(resp, http.StatusAccepted, out)
}

// EditJob is the response for an accepted apply request.
type EditJob struct {
	JobID string `json:"jobId"`
}

// ApplyEdit starts a replacement job.
func (c *Client) ApplyEdit(ctx context.Context, id, token string, req *dockeredit.ApplyRequest, out *EditJob) (*dockeredit.AuditEvent, error) {
	return c.editRequest(ctx, http.MethodPost, "/v1/docker/containers/"+id+"/edit/apply", token, req, http.StatusAccepted, out)
}

// PreviewCreate asks the helper to check a new container and preview its
// creation (container-create spec §4.1).
func (c *Client) PreviewCreate(ctx context.Context, token string, req *dockeredit.CreatePreviewRequest, out *dockeredit.CreatePreviewResult) (*dockeredit.AuditEvent, error) {
	return c.editRequest(ctx, http.MethodPost, "/v1/docker/containers/create/preview", token, req, http.StatusOK, out)
}

// ApplyCreate starts a create job. The request type has no duplicateOf, so
// the claim of dockpitd never reaches the helper (S-1).
func (c *Client) ApplyCreate(ctx context.Context, token string, req *dockeredit.ApplyRequest, out *EditJob) (*dockeredit.AuditEvent, error) {
	return c.editRequest(ctx, http.MethodPost, "/v1/docker/containers/create/apply", token, req, http.StatusAccepted, out)
}

// EditStatus reads a job owned by the grant's user.
func (c *Client) EditStatus(ctx context.Context, id, token string, out *dockeredit.JobStatus) error {
	_, err := c.editRequest(ctx, http.MethodGet, "/v1/docker/edit-jobs/"+id, token, nil, http.StatusOK, out)
	return err
}

const editAuditHeader = "X-Dockpit-Edit-Audit"

type editEnvelope struct {
	Result json.RawMessage        `json:"result"`
	Audit  *dockeredit.AuditEvent `json:"audit"`
}

func (c *Client) editRequest(ctx context.Context, method, path, token string, in any, expected int, out any) (*dockeredit.AuditEvent, error) {
	resp, err := c.doEdit(ctx, c.http, method, path, token, in)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return decodeEdit(resp, expected, out)
}

// doEdit sends an edit request with the elevation token on client.
func (c *Client) doEdit(ctx context.Context, client *http.Client, method, path, token string, in any) (*http.Response, error) {
	var body bytes.Buffer
	if in != nil {
		enc := json.NewEncoder(&body)
		enc.SetEscapeHTML(false) // HTML escaping could inflate valid requests past the helper limit.
		if err := enc.Encode(in); err != nil {
			return nil, errors.New("encode helper edit request")
		}
		body.Truncate(body.Len() - 1) // drop the encoder's trailing newline
	}
	req, err := newHelperRequest(ctx, method, "http://helper"+path, &body)
	if err != nil {
		return nil, errors.New("build helper edit request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(editAuditHeader, "1")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cl := *client
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEditUnavailable, err)
	}
	return resp, nil
}

// decodeEdit reads an edit response: the result into out when the status
// is expected, otherwise a classified EditFailure.
func decodeEdit(resp *http.Response, expected int, out any) (*dockeredit.AuditEvent, error) {
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		code := ""
		switch resp.StatusCode {
		case http.StatusForbidden:
			code = "elevation_required"
		case http.StatusNotFound:
			if mediaType == "text/plain" {
				code = "edit_unsupported"
			}
		}
		return nil, &EditFailure{Status: resp.StatusCode, Code: code}
	}
	const maxEnvelope = 2 * maxEditResponse
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxEnvelope+1))
	if err != nil || len(data) > maxEnvelope {
		return nil, errors.New("read bounded helper edit response")
	}
	var meta editEnvelope
	if json.Unmarshal(data, &meta) != nil {
		return nil, errors.New("decode helper edit response")
	}
	if len(meta.Result) > 0 {
		data = meta.Result
	}
	if len(data) > maxEditResponse {
		return nil, errors.New("helper edit result exceeds response limit")
	}
	if resp.StatusCode == expected {
		if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, out) != nil {
			return nil, errors.New("decode helper edit result")
		}
		return meta.Audit, nil
	}
	var failure editErrorBody
	if json.Unmarshal(data, &failure) != nil {
		return nil, errors.New("decode helper edit error")
	}
	return meta.Audit, &EditFailure{Status: resp.StatusCode, Code: failure.Error, Violations: failure.Violations, State: failure.State,
		ContainerStatus: failure.Status, CheckCode: failure.Code, PullRef: failure.PullRef}
}

// RemoveClientTimeout bounds [Client.RemoveContainer]. It exceeds
// [dockeredit.RemoveBudget] and stays below the 58 s deadline of the
// dockpitd handler (container-remove spec §8, RM-5).
const RemoveClientTimeout = 55 * time.Second

// RemovePreview asks the helper to check the container with the full ID id
// for removal (container-remove spec §4.1). The request has no body.
func (c *Client) RemovePreview(ctx context.Context, id, token string, out *dockeredit.RemovePreviewResult) (*dockeredit.AuditEvent, error) {
	return c.editRequest(ctx, http.MethodPost, "/v1/docker/containers/"+id+"/remove/preview", token, nil, http.StatusOK, out)
}

// RemoveContainer removes the container with the full ID id after the
// confirmation req, on a client with [RemoveClientTimeout] (RM-6). Success
// is 204 without a body; its audit event comes in removeAuditHeader and is
// nil when missing or unusable.
func (c *Client) RemoveContainer(ctx context.Context, token, id string, req *dockeredit.ApplyRequest) (*dockeredit.AuditEvent, error) {
	client := *c.http
	client.Timeout = RemoveClientTimeout
	resp, err := c.doEdit(ctx, &client, http.MethodPost, "/v1/docker/containers/"+id+"/remove", token, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return decodeEdit(resp, http.StatusNoContent, &struct{}{})
	}
	if n, _ := io.ReadFull(io.LimitReader(resp.Body, 1), make([]byte, 1)); n != 0 {
		return nil, errors.New("helper remove answered 204 with a body")
	}
	return removeAuditEvent(resp.Header.Get(removeAuditHeader)), nil
}

// removeAuditEvent decodes the audit header of a successful remove; nil
// when it is missing or unusable.
func removeAuditEvent(v string) *dockeredit.AuditEvent {
	if v == "" || len(v) > maxRemoveAuditHeader {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return nil
	}
	var ev dockeredit.AuditEvent
	if json.Unmarshal(b, &ev) != nil {
		return nil
	}
	return &ev
}
