package helperapi

import (
	"context"
	"net/http"

	"github.com/Saez24/dockpit/internal/updateall"
)

// maxUpdateAllResponse bounds a status: the plan of 64 units with their
// warnings.
const maxUpdateAllResponse = 8 << 20

// UpdateAllPrepare starts preparing a run and returns its ID.
func (c *Client) UpdateAllPrepare(ctx context.Context, token string) (string, error) {
	return c.updateAllJob(ctx, "/v1/docker/updates/all/prepare", token, nil, http.StatusAccepted)
}

// UpdateAllApply starts the confirmed units and returns the run ID.
func (c *Client) UpdateAllApply(ctx context.Context, token string, req *updateall.ApplyRequest) (string, error) {
	return c.updateAllJob(ctx, "/v1/docker/updates/all/apply", token, req, http.StatusAccepted)
}

// UpdateAllCancel cancels the run id, which the caller validated.
func (c *Client) UpdateAllCancel(ctx context.Context, token, id string) (string, error) {
	return c.updateAllJob(ctx, "/v1/docker/updates/all/"+id+"/cancel", token, nil, http.StatusOK)
}

// UpdateAllStatus reads the run id, which the caller validated, or with ""
// the current one.
func (c *Client) UpdateAllStatus(ctx context.Context, token, id string) (*updateall.Status, error) {
	path := "/v1/docker/updates/all"
	if id != "" {
		path += "/" + id
	}
	var out updateall.Status
	if err := c.boundedUpdateRequest(ctx, http.MethodGet, path, token, nil, &out, http.StatusOK, maxUpdateAllResponse); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) updateAllJob(ctx context.Context, path, token string, in any, ok int) (string, error) {
	var out updateAllJob
	if err := c.updateRequest(ctx, http.MethodPost, path, token, in, &out, ok); err != nil {
		return "", err
	}
	if !updateall.ValidJobID(out.JobID) {
		return "", errBadUpdateResponse
	}
	return out.JobID, nil
}
