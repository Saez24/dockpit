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
	"slices"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// maxRegistryResponse bounds the list: 16 entries with 50 container names.
const maxRegistryResponse = 256 << 10

// RegistryFailure is a classified helper answer of a registry route.
type RegistryFailure struct {
	Status int
	Code   string
}

func (e *RegistryFailure) Error() string {
	return fmt.Sprintf("helper registry: HTTP %d (%s)", e.Status, e.Code)
}

var errBadRegistryResponse = errors.New("invalid helper registry response")

// RegistryList reads the stored credentials without tokens (peek, no
// extension). The answer is checked against the schema.
func (c *Client) RegistryList(ctx context.Context, token string) ([]registryauth.Entry, error) {
	var out []registryauth.Entry
	if err := c.registryRequest(ctx, http.MethodGet, "/v1/registries", token, nil, &out); err != nil {
		return nil, err
	}
	if len(out) > 16 || slices.ContainsFunc(out, func(e registryauth.Entry) bool { return !validRegistryEntry(e) }) {
		return nil, errBadRegistryResponse
	}
	if out == nil {
		out = []registryauth.Entry{}
	}
	return out, nil
}

func validRegistryEntry(e registryauth.Entry) bool {
	switch e.LastError {
	case "", registryauth.CodeRegistryAuthFailed, registryauth.CodeMirror:
	default:
		return false
	}
	return registryauth.ValidRegistry(e.Registry) && len(e.Username) <= 255 && dockeredit.ValidActor(e.UpdatedBy) &&
		e.UsedBy.Names != nil && len(e.UsedBy.Names) <= registryauth.MaxUsedBy && e.UsedBy.Count >= len(e.UsedBy.Names) &&
		!slices.ContainsFunc(e.UsedBy.Names, func(n string) bool { return len(n) > 128 })
}

// RegistrySet stores a credential; req carries the addresses dockpitd
// resolved. registry must be validated by the caller.
func (c *Client) RegistrySet(ctx context.Context, token, registry string, req registryauth.SetRequest) (*registryauth.SetResult, error) {
	// The wire form carries the token value; Secret would marshal as "***".
	// HTML escaping is off so the body stays within the helper limit.
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Username  string   `json:"username"`
		Token     string   `json:"token"`
		Addresses []string `json:"addresses"`
	}{req.Username, req.Token.Reveal(), req.Addresses}); err != nil {
		return nil, errors.New("encode registry request")
	}
	var out registryauth.SetResult
	if err := c.registryRequest(ctx, http.MethodPut, "/v1/registries/"+registry, token, body.Bytes(), &out); err != nil {
		return nil, err
	}
	if out.Registry != registry || (out.Result != registryauth.ResultCreated && out.Result != registryauth.ResultReplaced) {
		return nil, errBadRegistryResponse
	}
	return &out, nil
}

// RegistryDelete removes a credential. registry must be validated by the
// caller.
func (c *Client) RegistryDelete(ctx context.Context, token, registry, confirmName string) error {
	body, err := json.Marshal(registryauth.DeleteRequest{ConfirmName: confirmName})
	if err != nil {
		return errors.New("encode registry request")
	}
	var out struct{}
	return c.registryRequest(ctx, http.MethodDelete, "/v1/registries/"+registry, token, body, &out)
}

func (c *Client) registryRequest(ctx context.Context, method, path, token string, in []byte, out any) error {
	var body io.Reader = http.NoBody
	if in != nil {
		body = bytes.NewReader(in)
	}
	req, err := newHelperRequest(ctx, method, "http://helper"+path, body)
	if err != nil {
		return fmt.Errorf("build registry request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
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
		code := ""
		switch resp.StatusCode {
		case http.StatusForbidden:
			code = "elevation_required"
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			code = registryauth.CodeCredentialsUnavailable // helper without the module
		}
		return &RegistryFailure{Status: resp.StatusCode, Code: code}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistryResponse+1))
	if err != nil || len(data) > maxRegistryResponse {
		return errBadRegistryResponse
	}
	if resp.StatusCode == http.StatusOK {
		if json.Unmarshal(data, out) != nil {
			return errBadRegistryResponse
		}
		return nil
	}
	var failure registryErrorBody
	if json.Unmarshal(data, &failure) != nil {
		return errBadRegistryResponse
	}
	return &RegistryFailure{Status: resp.StatusCode, Code: failure.Error}
}
