package helperapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// EditFailure contains only classified helper errors, never raw response text.
type EditFailure struct {
	Status     int
	Code       string
	Violations []dockeredit.Violation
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
	var body bytes.Buffer
	if in != nil {
		enc := json.NewEncoder(&body)
		enc.SetEscapeHTML(false) // HTML escaping could inflate valid requests past the helper limit.
		if err := enc.Encode(in); err != nil {
			return nil, errors.New("encode helper edit request")
		}
		body.Truncate(body.Len() - 1) // drop the encoder's trailing newline
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://helper"+path, &body)
	if err != nil {
		return nil, errors.New("build helper edit request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(editAuditHeader, "1")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEditUnavailable, err)
	}
	defer resp.Body.Close()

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
	return meta.Audit, &EditFailure{Status: resp.StatusCode, Code: failure.Error, Violations: failure.Violations}
}
