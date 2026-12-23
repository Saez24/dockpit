package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIPrefix pins every edit call to Docker Engine API 1.44 (spec §2).
const APIPrefix = "/v1.44"

// Engine errors.
var (
	ErrNotFound = errors.New("docker object not found")
	ErrEngine   = errors.New("docker engine error")
	// ErrConflict reports Docker status 409, e.g. a name taken at create.
	// It always comes together with ErrEngine.
	ErrConflict = errors.New("docker conflict")
	// ErrStatus reports that Docker answered a mutating call with an error
	// status other than 404 and 409; the call is known to have failed. It
	// always comes together with ErrEngine.
	ErrStatus = errors.New("docker error status")
	// ErrInvalidID reports a container ID that failed the ^[a-f0-9]{64}$
	// check right before a request was built; no request was sent (RC-7).
	// It always comes together with ErrEngine.
	ErrInvalidID = errors.New("invalid container id")
)

// VersionInfo is the subset of GET /version.
type VersionInfo struct {
	APIVersion    string `json:"ApiVersion"`
	MinAPIVersion string `json:"MinAPIVersion"`
	// OS and Arch are the platform of the daemon.
	OS   string `json:"Os"`
	Arch string `json:"Arch"`
}

// EngineInfo is the subset of GET /info.
type EngineInfo struct {
	DockerRootDir   string   `json:"DockerRootDir"`
	SecurityOptions []string `json:"SecurityOptions"`
}

// ContainerSummary is the subset of GET /containers/json the edit flow needs.
type ContainerSummary struct {
	ID    string   `json:"Id"`
	Names []string `json:"Names"`
	State string   `json:"State"`
	Ports []struct {
		PublicPort int    `json:"PublicPort"`
		Type       string `json:"Type"`
	} `json:"Ports"`
	// Mounts feeds the create warning shared_named_volume.
	Mounts []SummaryMount `json:"Mounts"`
	// HostConfig.NetworkMode feeds the remove warning network_dependents
	// (container-remove spec §5.4).
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	// NetworkSettings is nil when Docker leaves it out; a stack removal
	// then removes no network.
	NetworkSettings *SummaryNetworkSettings `json:"NetworkSettings"`
}

// SummaryNetworkSettings lists the networks of a container in the list.
type SummaryNetworkSettings struct {
	Networks map[string]struct {
		NetworkID string `json:"NetworkID"`
	} `json:"Networks"`
}

// SummaryMount is the subset of a mount in GET /containers/json.
type SummaryMount struct {
	Type   string `json:"Type"`
	Name   string `json:"Name"`
	Source string `json:"Source"`
	RW     bool   `json:"RW"`
}

// Engine is the closed set of Docker Engine API calls of the edit flow
// (spec §2). Production uses [HTTPEngine]; tests use a fake. Containers are
// always addressed by their full 64-hex ID; there is no call with v=true.
type Engine interface {
	Version(ctx context.Context) (VersionInfo, error)
	Info(ctx context.Context) (EngineInfo, error)
	ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error)
	ImageInspect(ctx context.Context, ref string) ([]byte, error)
	ContainerChanges(ctx context.Context, id string) ([]byte, error)
	NetworkInspect(ctx context.Context, name string) ([]byte, error)
	VolumeInspect(ctx context.Context, name string) ([]byte, error)
	ContainerList(ctx context.Context) ([]ContainerSummary, error)
	// ContainerListMax is ContainerList with a smaller response limit of
	// maxBytes (remove preview, container-remove spec §4).
	ContainerListMax(ctx context.Context, maxBytes int64) ([]ContainerSummary, error)

	// ContainersByJob lists all containers carrying io.dockpit.edit.job=jobID
	// (recovery and rollback only).
	ContainersByJob(ctx context.Context, jobID string) ([]ContainerSummary, error)
	// ContainerSetRestart sends POST /containers/{id}/update with only the
	// restart policy.
	ContainerSetRestart(ctx context.Context, id string, p DockerRestartPolicy) error
	// ContainerStop stops with a timeout of t seconds (0-300); an already
	// stopped container is no error.
	ContainerStop(ctx context.Context, id string, t int) error
	ContainerRename(ctx context.Context, id, name string) error
	// ImageTag sets the tag of the canonical reference ref to the image
	// imageID: POST /images/{imageId}/tag. It runs only inside an update job
	// or its recovery (container-update spec CU-10).
	ImageTag(ctx context.Context, imageID, ref string) error
	// ContainerCreate creates a container from a built create body and
	// returns its ID.
	ContainerCreate(ctx context.Context, name string, body []byte) (string, error)
	// ContainerStart starts; an already running container is no error.
	ContainerStart(ctx context.Context, id string) error
	// ContainerRestart restarts with the container's own stop timeout
	// (checked start, image-pull spec §10).
	ContainerRestart(ctx context.Context, id string) error
	// ContainerRemove deletes with v=false; force only for the new container
	// in a rollback.
	ContainerRemove(ctx context.Context, id string, force bool) error
	// ContainerRemoveKeepVolumes sends exactly the request of [removeCall]:
	// DELETE /containers/{id}?force=false&v=false. It is the only call of
	// the remove operation (container-remove spec §3, RM-3).
	ContainerRemoveKeepVolumes(ctx context.Context, id string) error
}

// HTTPEngine talks to the Docker socket with its own clients and the fixed
// /v1.44 prefix.
type HTTPEngine struct {
	client *http.Client
	// write serves the mutating calls. It has no client-wide timeout because
	// stop may legitimately take up to 300 s; every call carries its own
	// context deadline instead (spec §6.2).
	write *http.Client
}

// NewHTTPEngine returns an engine for the Docker Unix socket.
func NewHTTPEngine(socket string) *HTTPEngine {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", socket)
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &HTTPEngine{
		client: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: noRedirect,
			Transport: &http.Transport{
				DialContext:            dial,
				ResponseHeaderTimeout:  12 * time.Second,
				MaxResponseHeaderBytes: 16 << 10,
				IdleConnTimeout:        60 * time.Second,
				MaxIdleConns:           2,
			},
		},
		write: &http.Client{
			CheckRedirect: noRedirect,
			Transport: &http.Transport{
				DialContext:            dial,
				MaxResponseHeaderBytes: 16 << 10,
				IdleConnTimeout:        60 * time.Second,
				MaxIdleConns:           1,
			},
		},
	}
}

// get fetches APIPrefix+path (path already escaped) with a size limit.
func (e *HTTPEngine) get(ctx context.Context, path string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+APIPrefix+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: GET %s: %w", ErrEngine, path, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w: GET %s", ErrNotFound, path)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: GET %s: status %d", ErrEngine, path, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrEngine, path, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%w: %s larger than %d bytes", ErrEngine, path, limit)
	}
	return body, nil
}

func (e *HTTPEngine) getJSON(ctx context.Context, path string, out any) error {
	b, err := e.get(ctx, path, 1<<20)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%w: decode %s: %w", ErrEngine, path, err)
	}
	return nil
}

// Version implements Engine.
func (e *HTTPEngine) Version(ctx context.Context) (VersionInfo, error) {
	var v VersionInfo
	return v, e.getJSON(ctx, "/version", &v)
}

// Info implements Engine.
func (e *HTTPEngine) Info(ctx context.Context) (EngineInfo, error) {
	var v EngineInfo
	return v, e.getJSON(ctx, "/info", &v)
}

// ContainerInspect implements Engine; id must be a full 64-hex ID.
func (e *HTTPEngine) ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error) {
	if !reHex64.MatchString(id) {
		return nil, fmt.Errorf("%w: invalid container id", ErrEngine)
	}
	q := ""
	if size {
		q = "?size=true"
	}
	return e.get(ctx, "/containers/"+id+"/json"+q, MaxInspectSize)
}

// ImageInspect implements Engine; ref must pass ValidImageRef.
func (e *HTTPEngine) ImageInspect(ctx context.Context, ref string) ([]byte, error) {
	if !ValidImageRef(ref) {
		return nil, fmt.Errorf("%w: invalid image reference", ErrEngine)
	}
	return e.get(ctx, "/images/"+url.PathEscape(ref)+"/json", MaxInspectSize)
}

// NetworkInspect implements Engine; name is a network name or 64-hex ID.
func (e *HTTPEngine) NetworkInspect(ctx context.Context, name string) ([]byte, error) {
	if !reNetworkName.MatchString(name) {
		return nil, fmt.Errorf("%w: invalid network name", ErrEngine)
	}
	return e.get(ctx, "/networks/"+url.PathEscape(name), maxNetworkInspect)
}

// VolumeInspect implements Engine.
func (e *HTTPEngine) VolumeInspect(ctx context.Context, name string) ([]byte, error) {
	if !reVolumeName.MatchString(name) {
		return nil, fmt.Errorf("%w: invalid volume name", ErrEngine)
	}
	return e.get(ctx, "/volumes/"+url.PathEscape(name), 1<<20)
}

// maxContainerList bounds the container list of the edit flow.
const maxContainerList = 16 << 20

// ContainerList implements Engine (all containers).
func (e *HTTPEngine) ContainerList(ctx context.Context) ([]ContainerSummary, error) {
	return e.ContainerListMax(ctx, maxContainerList)
}

// ContainerListMax implements Engine (all containers, at most maxBytes).
func (e *HTTPEngine) ContainerListMax(ctx context.Context, maxBytes int64) ([]ContainerSummary, error) {
	var out []ContainerSummary
	b, err := e.get(ctx, "/containers/json?all=true", min(maxBytes, maxContainerList))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%w: decode container list: %w", ErrEngine, err)
	}
	return out, nil
}

// apiSupported reports whether the daemon serves API 1.44 (spec §2).
func apiSupported(v VersionInfo) bool {
	return compareAPI(v.APIVersion, "1.44") >= 0 && (v.MinAPIVersion == "" || compareAPI(v.MinAPIVersion, "1.44") <= 0)
}

// compareAPI compares "major.minor" versions; unparsable versions sort
// lowest so they fail the support check.
func compareAPI(a, b string) int {
	pa, okA := parseAPI(a)
	pb, okB := parseAPI(b)
	switch {
	case !okA && !okB:
		return 0
	case !okA:
		return -1
	case !okB:
		return 1
	}
	if pa[0] != pb[0] {
		return pa[0] - pb[0]
	}
	return pa[1] - pb[1]
}

func parseAPI(v string) ([2]int, bool) {
	maj, mi, ok := strings.Cut(v, ".")
	if !ok {
		return [2]int{}, false
	}
	a, err1 := strconv.Atoi(maj)
	b, err2 := strconv.Atoi(mi)
	if err1 != nil || err2 != nil || a < 0 || b < 0 {
		return [2]int{}, false
	}
	return [2]int{a, b}, true
}

// VolumeInfo is the subset of GET /volumes/{name}.
type VolumeInfo struct {
	CreatedAt  string            `json:"CreatedAt"`
	Mountpoint string            `json:"Mountpoint"`
	Scope      string            `json:"Scope"`
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Options    map[string]string `json:"Options"`
	Labels     map[string]string `json:"Labels"`
}

// APIVersionAtLeast reports whether the "major.minor" API version have is
// at least want; unparsable versions are lower than any version.
func APIVersionAtLeast(have, want string) bool { return compareAPI(have, want) >= 0 }
