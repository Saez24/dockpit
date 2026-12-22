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
	"strconv"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
)

// ComposeFailure is a classified error answer of a compose route. It never
// carries raw response text. RouteMissing reports a helper without the compose
// routes.
type ComposeFailure struct {
	Status            int
	Code, Reason, Key string
	RetryAfter        int
	RouteMissing      bool
	Findings          []compose.Finding
	Output            string
	// Unknown: the helper cannot tell whether the change happened.
	Unknown bool
}

// Error implements the error interface.
func (e *ComposeFailure) Error() string {
	return fmt.Sprintf("helper compose: HTTP %d (%s)", e.Status, e.Code)
}

// ErrComposeAnswer reports an answer that could not be read or decoded; with
// the success status the operation may have taken effect.
var ErrComposeAnswer = errors.New("helper compose answer rejected")

// Timeouts of the compose requests (spec §4).
const (
	composeListTimeout   = 10 * time.Second
	composeFileTimeout   = 15 * time.Second
	composeVarsTimeout   = 10 * time.Second
	composeRevealTimeout = 5 * time.Second
	// ComposeCheckTimeout bounds a check (spec §4).
	ComposeCheckTimeout = 90 * time.Second
	// ComposeDeployTimeout bounds the synchronous part of a deployment.
	ComposeDeployTimeout = 60 * time.Second
	composeJobTimeout    = 5 * time.Second
	composeCancelTimeout = 15 * time.Second
	composeCreateClient  = 30 * time.Second
)

// ComposeList reads compose.list; it needs no grant.
func (c *Client) ComposeList(ctx context.Context, out *compose.ListResult) error {
	return c.composeRequest(ctx, composeListTimeout, http.MethodGet, "", "", nil, out)
}

// composeNamed sends a request below the stack name.
func (c *Client) composeNamed(ctx context.Context, timeout time.Duration, method, name, sub, token string, in, out any) error {
	if !compose.ValidName(name) {
		return errors.New("invalid stack name")
	}
	return c.composeRequest(ctx, timeout, method, "/"+name+sub, token, in, out)
}

// ComposeGet reads compose.get.
func (c *Client) ComposeGet(ctx context.Context, name, token string, out *compose.GetResult) error {
	return c.composeNamed(ctx, composeFileTimeout, http.MethodGet, name, "", token, nil, out)
}

// ComposeRegister runs compose.register.
func (c *Client) ComposeRegister(ctx context.Context, name, token string, in *compose.RegisterRequest, out *compose.RevisionResult) error {
	return c.composeNamed(ctx, composeFileTimeout, http.MethodPost, name, "", token, in, out)
}

// ComposeSave runs compose.save.
func (c *Client) ComposeSave(ctx context.Context, name, token string, in *compose.SaveRequest, out *compose.RevisionResult) error {
	return c.composeNamed(ctx, composeFileTimeout, http.MethodPut, name, "", token, in, out)
}

// ComposeVarsSave runs compose.vars.save.
func (c *Client) ComposeVarsSave(ctx context.Context, name, token string, in *compose.VarsSaveRequest, out *compose.VarsResult) error {
	return c.composeNamed(ctx, composeVarsTimeout, http.MethodPut, name, "/vars", token, in, out)
}

// ComposeReveal runs compose.vars.reveal.
func (c *Client) ComposeReveal(ctx context.Context, name, token string, in *compose.RevealRequest, out *compose.RevealResult) error {
	return c.composeNamed(ctx, composeRevealTimeout, http.MethodPost, name, "/vars/reveal", token, in, out)
}

// ComposeImport runs compose.vars.import.
func (c *Client) ComposeImport(ctx context.Context, name, token string, in *compose.ImportRequest, out *compose.ImportResult) error {
	return c.composeNamed(ctx, composeFileTimeout, http.MethodPost, name, "/vars/import", token, in, out)
}

// ComposeCheck runs compose.check.
func (c *Client) ComposeCheck(ctx context.Context, name, token string, in *compose.CheckRequest, out *compose.CheckResult) error {
	return c.composeNamed(ctx, ComposeCheckTimeout, http.MethodPost, name, "/check", token, in, out)
}

// ComposeDeploy runs compose.deploy.
func (c *Client) ComposeDeploy(ctx context.Context, name, token string, in *compose.DeployRequest, out *compose.DeployResult) error {
	return c.composeNamed(ctx, ComposeDeployTimeout, http.MethodPost, name, "/deploy", token, in, out)
}

// ComposeNetworkCreate runs compose.network.create.
func (c *Client) ComposeNetworkCreate(ctx context.Context, name, token string, in *compose.NetworkCreateRequest,
	out *compose.NetworkResult) error {
	return c.composeNamed(ctx, composeCreateClient, http.MethodPost, name, "/networks", token, in, out)
}

// ComposeVolumeCreate runs compose.volume.create.
func (c *Client) ComposeVolumeCreate(ctx context.Context, name, token string, in *compose.VolumeCreateRequest,
	out *compose.VolumeResult) error {
	return c.composeNamed(ctx, composeCreateClient, http.MethodPost, name, "/volumes", token, in, out)
}

// ComposeStop runs compose.stop.
func (c *Client) ComposeStop(ctx context.Context, name, token string, out *compose.DeployResult) error {
	return c.composeNamed(ctx, ComposeDeployTimeout, http.MethodPost, name, "/stop", token, struct{}{}, out)
}

// ComposeStart runs compose.start.
func (c *Client) ComposeStart(ctx context.Context, name, token string, out *compose.DeployResult) error {
	return c.composeNamed(ctx, ComposeDeployTimeout, http.MethodPost, name, "/start", token, struct{}{}, out)
}

// ComposeRemovePreview runs compose.remove.preview.
func (c *Client) ComposeRemovePreview(ctx context.Context, name, token string, in *compose.RemovePreviewRequest,
	out *compose.RemovePreview) error {
	return c.composeNamed(ctx, ComposeDeployTimeout, http.MethodPost, name, "/remove/preview", token, in, out)
}

// ComposeRemove runs compose.remove.
func (c *Client) ComposeRemove(ctx context.Context, name, token string, in *compose.RemoveRequest,
	out *compose.DeployResult) error {
	return c.composeNamed(ctx, ComposeDeployTimeout, http.MethodPost, name, "/remove", token, in, out)
}

// ComposeUnregister runs compose.unregister.
func (c *Client) ComposeUnregister(ctx context.Context, name, token string, in *compose.UnregisterRequest,
	out *compose.UnregisterResult) error {
	return c.composeNamed(ctx, composeFileTimeout, http.MethodDelete, name, "", token, in, out)
}

// ComposeJob reads compose.job from line from on.
func (c *Client) ComposeJob(ctx context.Context, jobID, token string, from int64, out *compose.JobStatus) error {
	if !compose.ValidJobID(jobID) || from < 0 {
		return errors.New("invalid job request")
	}
	path := "-jobs/" + jobID + "?from=" + strconv.FormatInt(from, 10)
	return c.composeRequest(ctx, composeJobTimeout, http.MethodGet, path, token, nil, out)
}

// ComposeCancel runs compose.job.cancel.
func (c *Client) ComposeCancel(ctx context.Context, jobID, token string, out *compose.CancelResult) error {
	if !compose.ValidJobID(jobID) {
		return errors.New("invalid job request")
	}
	return c.composeRequest(ctx, composeCancelTimeout, http.MethodPost, "-jobs/"+jobID+"/cancel", token,
		struct{}{}, out)
}

// composeRequest sends one request and decodes a bounded answer strictly.
func (c *Client) composeRequest(ctx context.Context, timeout time.Duration, method, path, token string, in, out any) error {
	var body bytes.Buffer
	if in != nil {
		enc := json.NewEncoder(&body)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(in); err != nil {
			return errors.New("encode helper compose request")
		}
		body.Truncate(body.Len() - 1)
	}
	req, err := newHelperRequest(ctx, method, "http://helper"+composePath+path, &body)
	if err != nil {
		return errors.New("build helper compose request")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cl := *c.http
	cl.Timeout = timeout
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEditUnavailable, err)
	}
	defer resp.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		return &ComposeFailure{Status: resp.StatusCode,
			RouteMissing: resp.StatusCode == http.StatusNotFound && mediaType == "text/plain"}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, compose.MaxResponse+1))
	if err != nil || len(data) > compose.MaxResponse {
		return fmt.Errorf("%w: read", ErrComposeAnswer)
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted {
		if len(data) == 0 || data[0] != '{' || dockeredit.DecodeStrict(bytes.NewReader(data), compose.MaxResponse, out) != nil {
			return fmt.Errorf("%w: decode", ErrComposeAnswer)
		}
		return nil
	}
	var failure composeErrorBody
	if dockeredit.DecodeStrict(bytes.NewReader(data), compose.MaxResponse, &failure) != nil {
		return fmt.Errorf("%w: decode error", ErrComposeAnswer)
	}
	retry, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return &ComposeFailure{Status: resp.StatusCode, Code: failure.Error, Reason: failure.Reason, Key: failure.Key,
		RetryAfter: retry, Findings: failure.Findings, Output: failure.ComposeOutput, Unknown: failure.Unknown}
}
