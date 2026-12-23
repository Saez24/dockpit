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

	"github.com/Saez24/dockpit/internal/updatecheck"
)

// maxUpdateResponse bounds every update response of the helper.
const maxUpdateResponse = 1 << 20

// UpdateFailure is a classified helper answer of an update route; it never
// carries raw text.
type UpdateFailure struct {
	Status int
	Code   string
}

func (e *UpdateFailure) Error() string {
	return fmt.Sprintf("helper update: HTTP %d (%s)", e.Status, e.Code)
}

// errBadUpdateResponse reports a helper response outside the update schema.
var errBadUpdateResponse = errors.New("invalid helper update response")

// Updates reads the update status per container. It needs no grant, like the
// container list. The result is checked against the schema.
func (c *Client) Updates(ctx context.Context) (*updatecheck.List, error) {
	var out updatecheck.List
	if err := c.updateRequest(ctx, http.MethodGet, "/v1/docker/updates", "", nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if !out.Valid() {
		return nil, errBadUpdateResponse
	}
	if out.Containers == nil {
		out.Containers = []updatecheck.Container{}
	}
	for i := range out.Containers {
		if out.Containers[i].Hints == nil {
			out.Containers[i].Hints = []string{}
		}
	}
	return &out, nil
}

// UpdateCheck starts a check run.
func (c *Client) UpdateCheck(ctx context.Context, token string) error {
	var out updatecheck.CheckStarted
	return c.updateRequest(ctx, http.MethodPost, "/v1/docker/updates/check", token, nil, &out, http.StatusAccepted)
}

// Settings reads the settings. It needs no grant, like the update list.
func (c *Client) Settings(ctx context.Context) (*updatecheck.Settings, error) {
	return c.settingsRequest(ctx, http.MethodGet, "/v1/settings", "", nil)
}

// SetUpdateInterval stores the check interval and returns the new settings.
func (c *Client) SetUpdateInterval(ctx context.Context, token string, req updatecheck.IntervalRequest) (*updatecheck.Settings, error) {
	return c.settingsRequest(ctx, http.MethodPut, "/v1/settings/updates", token, req)
}

func (c *Client) settingsRequest(ctx context.Context, method, path, token string, in any) (*updatecheck.Settings, error) {
	var out updatecheck.Settings
	if err := c.updateRequest(ctx, method, path, token, in, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if !out.Valid() {
		return nil, errBadUpdateResponse
	}
	if out.Registries == nil {
		out.Registries = []updatecheck.SettingsRegistry{}
	}
	return &out, nil
}

// updateRequest sends one update request and decodes a bounded JSON answer.
func (c *Client) updateRequest(ctx context.Context, method, path, token string, in, out any, ok int) error {
	return c.boundedUpdateRequest(ctx, method, path, token, in, out, ok, maxUpdateResponse)
}

// boundedUpdateRequest is [Client.updateRequest] with its own response limit.
func (c *Client) boundedUpdateRequest(ctx context.Context, method, path, token string, in, out any, ok, limit int) error {
	var body io.Reader = http.NoBody
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode update request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := newHelperRequest(ctx, method, "http://helper"+path, body)
	if err != nil {
		return fmt.Errorf("build update request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEditUnavailable, err)
	}
	defer resp.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		switch resp.StatusCode {
		case http.StatusForbidden:
			return &UpdateFailure{Status: resp.StatusCode, Code: "elevation_required"}
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			// A helper without the update check has no such route.
			return &UpdateFailure{Status: resp.StatusCode, Code: updatecheck.CodeCheckDisabled}
		}
		return &UpdateFailure{Status: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil || len(data) > limit {
		return errBadUpdateResponse
	}
	if resp.StatusCode == ok {
		if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, out) != nil {
			return errBadUpdateResponse
		}
		return nil
	}
	var failure updateErrorBody
	if json.Unmarshal(data, &failure) != nil {
		return errBadUpdateResponse
	}
	return &UpdateFailure{Status: resp.StatusCode, Code: failure.Error}
}
