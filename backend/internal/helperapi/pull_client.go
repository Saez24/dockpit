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
	"github.com/Saez24/dockpit/internal/imagepull"
)

// maxPullRegistries bounds the effective registry list: 16 of the policy and
// 16 with a credential.
const maxPullRegistries = 32

// maxPullResponse bounds every pull response of the helper.
const maxPullResponse = 64 << 10

// PullFailure is a classified helper answer of a pull route; it never
// carries raw text.
type PullFailure struct {
	Status     int
	Code       string
	Violations []dockeredit.Violation
	ImageID    string
}

func (e *PullFailure) Error() string {
	return fmt.Sprintf("helper pull: HTTP %d (%s)", e.Status, e.Code)
}

// errBadPullResponse reports a helper response outside the pull schema.
var errBadPullResponse = errors.New("invalid helper pull response")

// PullConfig reads whether pulling is enabled (peek, no extension).
func (c *Client) PullConfig(ctx context.Context, token string) (*imagepull.Config, error) {
	var out imagepull.Config
	if _, err := c.pullRequest(ctx, http.MethodGet, "/v1/docker/images/pull/config", token, nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if len(out.Registries) > maxPullRegistries || (out.Reason != "" && out.Reason != imagepull.ReasonNotConfigured &&
		out.Reason != imagepull.ReasonEmpty && out.Reason != imagepull.ReasonUnavailable) {
		return nil, errBadPullResponse
	}
	for _, r := range out.Registries {
		if !dockeredit.SafeDockerParam(r) {
			return nil, errBadPullResponse
		}
	}
	if out.Registries == nil {
		out.Registries = []string{}
	}
	return &out, nil
}

// PullStart starts a pull; created is false when the helper returned the
// running pull of the same user and reference.
func (c *Client) PullStart(ctx context.Context, token, ref string) (res *imagepull.Started, created bool, err error) {
	var out imagepull.Started
	status, err := c.pullRequest(ctx, http.MethodPost, "/v1/docker/images/pull", token, imagepull.Request{Ref: ref}, &out,
		http.StatusAccepted, http.StatusOK)
	if err != nil {
		return nil, false, err
	}
	if !imagepull.ReJobID.MatchString(out.JobID) || !dockeredit.SafeDockerParam(out.Ref) {
		return nil, false, errBadPullResponse
	}
	return &out, status == http.StatusAccepted, nil
}

// PullStatus reads the status of a job of the grant's user (peek, no
// extension). The result is checked against the status schema.
func (c *Client) PullStatus(ctx context.Context, token, jobID string) (*imagepull.Status, error) {
	var out imagepull.Status
	if _, err := c.pullRequest(ctx, http.MethodGet, "/v1/docker/image-pulls/"+jobID, token, nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if !out.Valid(jobID) {
		return nil, errBadPullResponse
	}
	return &out, nil
}

// PullCancel cancels a job of the grant's user.
func (c *Client) PullCancel(ctx context.Context, token, jobID string) error {
	var out struct{}
	_, err := c.pullRequest(ctx, http.MethodPost, "/v1/docker/image-pulls/"+jobID+"/cancel", token, nil, &out, http.StatusAccepted)
	return err
}

// pullRequest sends one pull request with the bearer of the caller's
// session and decodes a bounded JSON answer. jobID values are validated
// by the callers before they reach a path.
func (c *Client) pullRequest(ctx context.Context, method, path, token string, in, out any, ok ...int) (int, error) {
	var body io.Reader = http.NoBody
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, fmt.Errorf("encode pull request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := newHelperRequest(ctx, method, "http://helper"+path, body)
	if err != nil {
		return 0, fmt.Errorf("build pull request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrEditUnavailable, err)
	}
	defer resp.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		switch resp.StatusCode {
		case http.StatusForbidden:
			return 0, &PullFailure{Status: resp.StatusCode, Code: "elevation_required"}
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			// A helper without the pull module has no such route.
			return 0, &PullFailure{Status: resp.StatusCode, Code: imagepull.CodePullUnsupported}
		}
		return 0, &PullFailure{Status: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPullResponse+1))
	if err != nil || len(data) > maxPullResponse {
		return 0, errBadPullResponse
	}
	for _, s := range ok {
		if resp.StatusCode == s {
			if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, out) != nil {
				return 0, errBadPullResponse
			}
			return resp.StatusCode, nil
		}
	}
	var failure pullErrorBody
	if json.Unmarshal(data, &failure) != nil {
		return 0, errBadPullResponse
	}
	return 0, &PullFailure{Status: resp.StatusCode, Code: failure.Error, Violations: failure.Violations, ImageID: failure.ImageID}
}
