package dockeredit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
)

// reContainerName accepts an edit name or its backup name (spec §6.2).
var reContainerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}(-dockpit-bak-[0-9a-f]{8})?$`)

// restartPolicies is the closed set of restart policy names (spec §4).
var restartPolicies = map[string]bool{"": true, "no": true, "always": true, "unless-stopped": true, "on-failure": true}

// validRestart reports whether p may be sent to /update.
func validRestart(p DockerRestartPolicy) bool {
	return restartPolicies[p.Name] && p.MaximumRetryCount >= 0 && p.MaximumRetryCount <= 1000
}

// send performs a mutating request against APIPrefix+path. Every path and
// query value is built from validated input by the caller. Status 404 maps
// to ErrNotFound, any status outside ok to ErrEngine; the response body is
// read up to 64 KiB.
func (e *HTTPEngine) send(ctx context.Context, method, path string, q url.Values, body []byte, ok ...int) ([]byte, error) {
	u := "http://docker" + APIPrefix + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.write.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %s %s: %w", ErrEngine, method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrEngine, path, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s %s", ErrNotFound, method, path)
	}
	if resp.StatusCode == http.StatusConflict && !slices.Contains(ok, http.StatusConflict) {
		return nil, fmt.Errorf("%w: %w: %s %s", ErrConflict, ErrEngine, method, path)
	}
	for _, s := range ok {
		if resp.StatusCode == s {
			return data, nil
		}
	}
	return nil, fmt.Errorf("%w: %s %s: status %d", ErrEngine, method, path, resp.StatusCode)
}

func checkID(id string) error {
	if !reHex64.MatchString(id) {
		return fmt.Errorf("%w: invalid container id", ErrEngine)
	}
	return nil
}

// ContainersByJob implements Engine.
func (e *HTTPEngine) ContainersByJob(ctx context.Context, jobID string) ([]ContainerSummary, error) {
	if !reJobID.MatchString(jobID) {
		return nil, fmt.Errorf("%w: invalid job id", ErrEngine)
	}
	filter, err := json.Marshal(map[string][]string{"label": {JobLabel + "=" + jobID}})
	if err != nil {
		return nil, fmt.Errorf("encode filter: %w", err)
	}
	q := url.Values{"all": {"true"}, "filters": {string(filter)}}
	b, err := e.get(ctx, "/containers/json?"+q.Encode(), 1<<20)
	if err != nil {
		return nil, err
	}
	var out []ContainerSummary
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%w: decode container list: %w", ErrEngine, err)
	}
	return out, nil
}

// ContainerSetRestart implements Engine. The body holds only RestartPolicy.
func (e *HTTPEngine) ContainerSetRestart(ctx context.Context, id string, p DockerRestartPolicy) error {
	if err := checkID(id); err != nil {
		return err
	}
	if !validRestart(p) {
		return fmt.Errorf("%w: invalid restart policy", ErrEngine)
	}
	body, err := json.Marshal(struct {
		RestartPolicy DockerRestartPolicy `json:"RestartPolicy"`
	}{p})
	if err != nil {
		return fmt.Errorf("encode update: %w", err)
	}
	_, err = e.send(ctx, http.MethodPost, "/containers/"+id+"/update", nil, body, http.StatusOK)
	return err
}

// ContainerStop implements Engine.
func (e *HTTPEngine) ContainerStop(ctx context.Context, id string, t int) error {
	if err := checkID(id); err != nil {
		return err
	}
	if t < 0 || t > 300 {
		return fmt.Errorf("%w: invalid stop timeout", ErrEngine)
	}
	_, err := e.send(ctx, http.MethodPost, "/containers/"+id+"/stop", url.Values{"t": {strconv.Itoa(t)}}, nil,
		http.StatusNoContent, http.StatusNotModified)
	return err
}

// ContainerRename implements Engine.
func (e *HTTPEngine) ContainerRename(ctx context.Context, id, name string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if !reContainerName.MatchString(name) {
		return fmt.Errorf("%w: invalid container name", ErrEngine)
	}
	_, err := e.send(ctx, http.MethodPost, "/containers/"+id+"/rename", url.Values{"name": {name}}, nil, http.StatusNoContent)
	return err
}

// ContainerCreate implements Engine. body must come from [Build].
func (e *HTTPEngine) ContainerCreate(ctx context.Context, name string, body []byte) (string, error) {
	if !reName.MatchString(name) || ReservedName(name) {
		return "", fmt.Errorf("%w: invalid container name", ErrEngine)
	}
	data, err := e.send(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, http.StatusCreated)
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(data, &out); err != nil || !reHex64.MatchString(out.ID) {
		return "", fmt.Errorf("%w: create returned no usable id", ErrEngine)
	}
	return out.ID, nil
}

// ContainerStart implements Engine.
func (e *HTTPEngine) ContainerStart(ctx context.Context, id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	_, err := e.send(ctx, http.MethodPost, "/containers/"+id+"/start", nil, nil, http.StatusNoContent, http.StatusNotModified)
	return err
}

// ContainerRestart implements Engine.
func (e *HTTPEngine) ContainerRestart(ctx context.Context, id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	_, err := e.send(ctx, http.MethodPost, "/containers/"+id+"/restart", nil, nil, http.StatusNoContent)
	return err
}

// ContainerRemove implements Engine; v is always false.
func (e *HTTPEngine) ContainerRemove(ctx context.Context, id string, force bool) error {
	if err := checkID(id); err != nil {
		return err
	}
	q := url.Values{"v": {"false"}, "force": {strconv.FormatBool(force)}}
	_, err := e.send(ctx, http.MethodDelete, "/containers/"+id, q, nil, http.StatusNoContent)
	return err
}
