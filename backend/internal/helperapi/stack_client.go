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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// StackClientTimeout bounds every stack request of dockpitd: the preview
// budget of the helper is 25 s (stack spec §15).
const StackClientTimeout = 30 * time.Second

// StackUpdatePreviewClientTimeout bounds the update preview, which asks the
// registry (container-update spec §9).
const StackUpdatePreviewClientTimeout = dockeredit.StackUpdatePreviewBudget + 5*time.Second

// Client-side response limits of the stack routes (stack spec §8,
// ST-16); validate and preview share the helper's constants. Error bodies
// are bounded by maxEditResponse like every helper answer.
const (
	maxStackListResponse = 1 << 20
	maxStackGetResponse  = 1 << 20
	maxStackSaveResponse = 256 << 10
	// maxStackImportResponse adds room for the bounded env file list: a
	// response must not fail after the stack has been stored.
	maxStackImportResponse  = maxStackSaveResponse + 256<<10
	maxStackSmallResponse   = 64 << 10
	maxStackPrepareResponse = dockeredit.MaxStackSaveBody + maxStackSaveResponse
)

// StackFailure is a classified error answer of a stack route. It never
// carries raw response text: Code is the JSON error code and Detail the
// value-free structured part (findings, missing images, service state,
// budget). RouteMissing reports a plain-text 404 of the helper mux, that
// is a helper without the stack routes.
type StackFailure struct {
	Status       int
	Code         string
	Detail       *dockeredit.StackFailure
	RouteMissing bool
}

func (e *StackFailure) Error() string {
	return fmt.Sprintf("helper stack: HTTP %d (%s)", e.Status, e.Code)
}

// StackSaveBody is the body of save as dockpitd forwards it.
type StackSaveBody struct {
	YAML             string  `json:"yaml"`
	BaseRevision     string  `json:"baseRevision"`
	ProjectDirectory *string `json:"projectDirectory,omitempty"`
}

// StackValidateBody is the body of validate as dockpitd forwards it.
type StackValidateBody struct {
	YAML string `json:"yaml"`
	// ProjectDirectory is sent by validate only; import rejects it.
	ProjectDirectory string `json:"projectDirectory,omitempty"`
}

// StackSaveResult is the answer of save.
type StackSaveResult struct {
	Revision          string                    `json:"revision"`
	AvailableProfiles []string                  `json:"availableProfiles,omitempty"`
	Findings          []dockeredit.StackFinding `json:"findings"`
}

// StackPrepareResult contains the canonical YAML and its profile names.
type StackPrepareResult struct {
	YAML              string                    `json:"yaml"`
	AvailableProfiles []string                  `json:"availableProfiles,omitempty"`
	Findings          []dockeredit.StackFinding `json:"findings"`
}

// StackJob is the answer of apply.
type StackJob struct {
	JobID string `json:"jobId"`
}

// StackList reads docker.stack.list (peer only, no grant).
func (c *Client) StackList(ctx context.Context, out *dockeredit.StackList) error {
	return c.stackRequest(ctx, http.MethodGet, "/v1/docker/stacks", "", nil, http.StatusOK, maxStackListResponse, out)
}

// StackStatus reads docker.stack.status of name (peer only, no grant).
func (c *Client) StackStatus(ctx context.Context, name string, out *dockeredit.StackStatus) error {
	return c.stackNamed(ctx, http.MethodGet, name, "/status", "", nil, http.StatusOK, maxStackListResponse, out)
}

// StackGet reads the draft of name (docker.stack.get).
func (c *Client) StackGet(ctx context.Context, name, token string, out *dockeredit.StackDetails) error {
	return c.stackNamed(ctx, http.MethodGet, name, "", token, nil, http.StatusOK, maxStackGetResponse, out)
}

// StackSave saves a draft (docker.stack.save).
func (c *Client) StackSave(ctx context.Context, name, token string, in *StackSaveBody, out *StackSaveResult) error {
	return c.stackNamed(ctx, http.MethodPut, name, "", token, in, http.StatusOK, maxStackSaveResponse, out)
}

// StackPrepare canonicalizes explicit Compose inputs without saving a stack.
func (c *Client) StackPrepare(ctx context.Context, name, token string, in *dockeredit.StackPrepareRequest, out *StackPrepareResult) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/prepare", token, in, http.StatusOK, maxStackPrepareResponse, out)
}

// StackImport stores the uploaded draft and adopts the current Compose project.
func (c *Client) StackImport(ctx context.Context, name, token string, in *StackValidateBody, out *dockeredit.StackImportResult) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/import", token, in, http.StatusOK, maxStackImportResponse, out)
}

// StackValidate checks YAML without saving it (docker.stack.validate).
func (c *Client) StackValidate(ctx context.Context, name, token string, in *StackValidateBody, out *dockeredit.StackValidateResult) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/validate", token, in, http.StatusOK, maxStackValidateResponse, out)
}

// StackPreview plans the saved draft (docker.stack.preview).
func (c *Client) StackPreview(ctx context.Context, name, token string, in *dockeredit.StackPreviewRequest, out *dockeredit.StackPreviewResult) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/preview", token, in, http.StatusOK, maxStackPreviewResponse, out)
}

// StackApply starts an apply job (docker.stack.apply).
func (c *Client) StackApply(ctx context.Context, name, token string, in *dockeredit.ApplyRequest, out *StackJob) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/apply", token, in, http.StatusAccepted, maxStackSmallResponse, out)
}

// StackUpdatePreview checks the selected references of a stack and stores
// the update plan (docker.stack.update.preview).
func (c *Client) StackUpdatePreview(ctx context.Context, name, token string, in *dockeredit.StackUpdatePreviewRequest, out *dockeredit.StackPreviewResult) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/update/preview", token, in, http.StatusOK, maxStackPreviewResponse, out)
}

// StackUpdateApply starts an update job (docker.stack.update.apply).
func (c *Client) StackUpdateApply(ctx context.Context, name, token string, in *dockeredit.UpdateApplyRequest, out *StackJob) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/update/apply", token, in, http.StatusAccepted, maxStackSmallResponse, out)
}

// StackRemovePreview plans the removal of a stack
// (docker.stack.remove.preview).
func (c *Client) StackRemovePreview(ctx context.Context, name, token string, in *dockeredit.StackRemovePreviewRequest, out *dockeredit.StackRemovePreview) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/remove/preview", token, in, http.StatusOK, maxStackPreviewResponse, out)
}

// StackRemove starts a removal job (docker.stack.remove).
func (c *Client) StackRemove(ctx context.Context, name, token string, in *dockeredit.ApplyRequest, out *StackJob) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/remove", token, in, http.StatusAccepted, maxStackSmallResponse, out)
}

// StackDiscardPreview checks a draft for discarding (docker.stack.discard.preview).
// The request has no body.
func (c *Client) StackDiscardPreview(ctx context.Context, name, token string, out *dockeredit.StackDiscardPreview) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/discard/preview", token, nil, http.StatusOK, maxStackSmallResponse, out)
}

// StackDiscard discards a never deployed draft (docker.stack.discard).
// Success is 204 without a body.
func (c *Client) StackDiscard(ctx context.Context, name, token string, in *dockeredit.ApplyRequest) error {
	return c.stackNamed(ctx, http.MethodPost, name, "/discard", token, in, http.StatusNoContent, 0, nil)
}

// StackJobStatus reads a stack job of the grant's user (docker.stack.job).
// The helper reads the grant without extending it.
func (c *Client) StackJobStatus(ctx context.Context, jobID, token string, out *dockeredit.StackJobStatus) error {
	if !reStackJobID.MatchString(jobID) {
		return errors.New("invalid stack job ID")
	}
	return c.stackRequest(ctx, http.MethodGet, "/v1/docker/stack-jobs/"+jobID, token, nil, http.StatusOK, maxEditResponse, out)
}

func (c *Client) stackNamed(ctx context.Context, method, name, suffix, token string, in any, expected int, limit int64, out any) error {
	// The caller validated the name already; checking again keeps every
	// path segment of the helper request under this package's control.
	if !dockeredit.ValidStackName(name) {
		return errors.New("invalid stack name")
	}
	return c.stackRequest(ctx, method, "/v1/docker/stacks/"+name+suffix, token, in, expected, limit, out)
}

// stackRequest sends one stack request on a copy of the helper client
// with [StackClientTimeout]. A request body is serialised anew from in;
// the answer is decoded into out only with the expected status and within
// limit, every other answer becomes a [StackFailure] or a plain error.
func (c *Client) stackRequest(ctx context.Context, method, path, token string, in any, expected int, limit int64, out any) error {
	var body bytes.Buffer
	if in != nil {
		enc := json.NewEncoder(&body)
		// HTML escaping could inflate a maximal draft past the helper limit.
		enc.SetEscapeHTML(false)
		if err := enc.Encode(in); err != nil {
			return errors.New("encode helper stack request")
		}
		body.Truncate(body.Len() - 1)
	}
	req, err := newHelperRequest(ctx, method, "http://helper"+path, &body)
	if err != nil {
		return errors.New("build helper stack request")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cl := *c.http
	cl.Timeout = StackClientTimeout
	if strings.HasSuffix(path, "/update/preview") {
		cl.Timeout = StackUpdatePreviewClientTimeout
	}
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEditUnavailable, err)
	}
	defer resp.Body.Close()
	return decodeStack(resp, expected, limit, out)
}

func decodeStack(resp *http.Response, expected int, limit int64, out any) error {
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode == expected && expected == http.StatusNoContent {
		if n, _ := io.ReadFull(io.LimitReader(resp.Body, 1), make([]byte, 1)); n != 0 {
			return errors.New("helper stack answered 204 with a body")
		}
		return nil
	}
	if mediaType != "application/json" {
		// Only a plain-text 404 of the mux means a missing route; the
		// handlers answer JSON for every other case.
		return &StackFailure{Status: resp.StatusCode, RouteMissing: resp.StatusCode == http.StatusNotFound && mediaType == "text/plain"}
	}
	if resp.StatusCode != expected {
		limit = maxEditResponse
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return errors.New("read bounded helper stack response")
	}
	// encoding/json would replace invalid UTF-8 with U+FFFD, so a
	// manipulated draft could pass the projection as valid text (ST-37).
	if !utf8.Valid(data) {
		return errors.New("helper stack response is not valid UTF-8")
	}
	if resp.StatusCode == expected {
		if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, out) != nil {
			return errors.New("decode helper stack result")
		}
		return nil
	}
	var failure struct {
		Error string `json:"error"`
		dockeredit.StackFailure
	}
	if json.Unmarshal(data, &failure) != nil {
		return errors.New("decode helper stack error")
	}
	f := &StackFailure{Status: resp.StatusCode, Code: failure.Error}
	if d := failure.StackFailure; len(d.Findings) > 0 || len(d.MissingImages) > 0 || d.Service != "" || d.State != "" ||
		d.EstimatedSeconds != 0 || d.BudgetSeconds != 0 || d.Status != "" || d.CheckCode != "" {
		f.Detail = &d
	}
	return f
}
