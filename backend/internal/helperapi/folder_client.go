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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/secretfolder"
)

// FolderFailure is a classified error answer of a folder route. It never
// carries raw response text. RouteMissing reports a helper without the
// folder routes.
type FolderFailure struct {
	Status             int
	Code               string
	Reason             string
	Findings           []secretfolder.Finding
	RolledBack         *bool
	ChangesUnavailable bool
	RouteMissing       bool
	// Create, Fix and UndoCommands belong to secret_folder_apply_failed.
	Create       *bool
	Fix          string
	UndoCommands []string
}

// Error implements the error interface.
func (e *FolderFailure) Error() string {
	return fmt.Sprintf("helper stack folders: HTTP %d (%s)", e.Status, e.Code)
}

const folderPath = "/v1/docker/stack-folders"

// ErrFolderAnswer reports an answer with the success status that could not be
// read or decoded: the operation may have taken effect.
var ErrFolderAnswer = errors.New("helper folder success answer rejected")

// FolderApplyTimeout bounds an apply, every other folder request has
// [StackClientTimeout]. It is above the apply budget of the helper (45 s) and
// below the 60 s WriteTimeout of dockpitd (stack folders spec §7.6).
const FolderApplyTimeout = 55 * time.Second

// FolderList reads docker.stack.folder.list; the helper does not extend the
// grant.
func (c *Client) FolderList(ctx context.Context, token string, out *secretfolder.ListResult) error {
	_, err := c.folderRequest(ctx, http.MethodGet, folderPath, token, nil, http.StatusOK, out)
	return err
}

// FolderPreview checks a folder (docker.stack.folder.preview).
func (c *Client) FolderPreview(ctx context.Context, token string, in *secretfolder.PreviewRequest, out *secretfolder.PreviewResult) error {
	_, err := c.folderRequest(ctx, http.MethodPost, folderPath+"/preview", token, in, http.StatusOK, out)
	return err
}

// FolderApply releases a checked folder (docker.stack.folder.apply).
func (c *Client) FolderApply(ctx context.Context, token string, in *secretfolder.ConfirmRequest, out *secretfolder.ApplyResult) error {
	_, err := c.folderRequest(ctx, http.MethodPost, folderPath+"/apply", token, in, http.StatusOK, out)
	return err
}

// FolderRevokePreview reads what a revoke removes.
func (c *Client) FolderRevokePreview(ctx context.Context, id, token string, out *secretfolder.RevokePreviewResult) error {
	if !secretfolder.ValidID(id) {
		return errors.New("invalid folder ID")
	}
	_, err := c.folderRequest(ctx, http.MethodPost, folderPath+"/"+id+"/revoke/preview", token, nil, http.StatusOK, out)
	return err
}

// FolderRevoke removes a release and returns the owner of the removed entry
// for the audit ("" and 0 if the helper did not say).
func (c *Client) FolderRevoke(ctx context.Context, id, token string, in *secretfolder.ConfirmRequest) (owner string, uid uint32, err error) {
	if !secretfolder.ValidID(id) {
		return "", 0, errors.New("invalid folder ID")
	}
	h, err := c.folderRequest(ctx, http.MethodPost, folderPath+"/"+id+"/revoke", token, in, http.StatusNoContent, nil)
	if err != nil {
		return "", 0, err
	}
	name, num, _ := strings.Cut(h.Get(folderOwnerHeader), ":")
	n, perr := strconv.ParseUint(num, 10, 32)
	if perr != nil {
		return "", 0, nil // the revoke happened; only the audit detail is missing
	}
	return name, uint32(n), nil
}

func folderTimeout(path string) time.Duration {
	if path == folderPath+"/apply" {
		return FolderApplyTimeout
	}
	return StackClientTimeout
}

// folderRequest sends one folder request and decodes a bounded answer.
func (c *Client) folderRequest(ctx context.Context, method, path, token string, in any, expected int, out any) (http.Header, error) {
	var body bytes.Buffer
	if in != nil {
		enc := json.NewEncoder(&body)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(in); err != nil {
			return nil, errors.New("encode helper folder request")
		}
		body.Truncate(body.Len() - 1)
	}
	req, err := newHelperRequest(ctx, method, "http://helper"+path, &body)
	if err != nil {
		return nil, errors.New("build helper folder request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cl := *c.http
	cl.Timeout = folderTimeout(path)
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEditUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == expected && expected == http.StatusNoContent {
		return resp.Header, nil
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		return nil, &FolderFailure{Status: resp.StatusCode,
			RouteMissing: resp.StatusCode == http.StatusNotFound && mediaType == "text/plain"}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFolderResponse+1))
	if err != nil || len(data) > maxFolderResponse || !utf8.Valid(data) {
		if resp.StatusCode == expected {
			return nil, fmt.Errorf("%w: read", ErrFolderAnswer)
		}
		return nil, errors.New("read bounded helper folder response")
	}
	if resp.StatusCode == expected {
		if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, out) != nil {
			return nil, fmt.Errorf("%w: decode", ErrFolderAnswer)
		}
		return resp.Header, nil
	}
	var failure folderErrorBody
	if json.Unmarshal(data, &failure) != nil {
		return nil, errors.New("decode helper folder error")
	}
	return nil, &FolderFailure{Status: resp.StatusCode, Code: failure.Error, Reason: failure.Reason,
		Findings: failure.Findings, RolledBack: failure.RolledBack, ChangesUnavailable: failure.ChangesUnavailable,
		Create: failure.Create, Fix: failure.Fix, UndoCommands: failure.UndoCommands}
}
