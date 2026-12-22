package imagepull

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Version is the subset of GET /version.
type Version struct {
	APIVersion    string `json:"ApiVersion"`
	MinAPIVersion string `json:"MinAPIVersion"`
	Os            string `json:"Os"`
	Arch          string `json:"Arch"`
}

// IndexConfig is one entry of RegistryConfig.IndexConfigs in GET /info.
type IndexConfig struct {
	Name   string `json:"Name"`
	Secure bool   `json:"Secure"`
}

// Info is the subset of GET /info.
type Info struct {
	DockerRootDir string     `json:"DockerRootDir"`
	Driver        string     `json:"Driver"`
	DriverStatus  [][]string `json:"DriverStatus"`
	// RegistryConfig is nil if the daemon did not send it.
	RegistryConfig *RegistryConfig `json:"RegistryConfig"`
}

// RegistryConfig is the subset of RegistryConfig in GET /info.
type RegistryConfig struct {
	IndexConfigs map[string]IndexConfig `json:"IndexConfigs"`
	Mirrors      []string               `json:"Mirrors"`
}

// containerdStore reports whether dockerd uses the containerd image store
// (spec §6.3).
func (i Info) containerdStore() bool {
	for _, kv := range i.DriverStatus {
		if len(kv) == 2 && kv[0] == "driver-type" && kv[1] == "io.containerd.snapshotter.v1" {
			return true
		}
	}
	return false
}

// Image is the subset of GET /images/{name}/json.
type Image struct {
	ID           string   `json:"Id"`
	Os           string   `json:"Os"`
	Architecture string   `json:"Architecture"`
	RepoDigests  []string `json:"RepoDigests"`
}

// Engine errors.
var (
	ErrNotFound = errors.New("docker image not found")
	ErrEngine   = errors.New("docker engine error")
	// ErrUnsafeParam reports a URL value outside [dockeredit.SafeDockerParam]
	// right before the URL is built: a programming error, no call is made
	// (IP-4).
	ErrUnsafeParam = errors.New("unsafe docker url parameter")
)

// HTTPError is a non-200 answer of POST /images/create before the stream
// started. Message is Docker's ErrorResponse.message, for classification
// and the helper log only.
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("docker image create: status %d", e.Status) }

// Engine is the closed set of Docker calls of a pull (spec §3).
type Engine interface {
	Version(ctx context.Context) (Version, error)
	Info(ctx context.Context) (Info, error)
	// ImageInspect returns ErrNotFound for a missing image.
	ImageInspect(ctx context.Context, canonical string) (Image, error)
	// ImageCreate starts the pull and returns the progress stream. auth is
	// the X-Registry-Auth value, empty for an anonymous pull. A
	// status other than 200 is an *HTTPError. Cancelling ctx closes the
	// connection, which makes dockerd abort the pull.
	ImageCreate(ctx context.Context, fromImage, tag string, auth registryauth.Secret) (io.ReadCloser, error)
}

// HTTPEngine talks to the Docker Unix socket with the /v1.44 prefix.
type HTTPEngine struct {
	client *http.Client
	// pull has no client-wide timeout: the job context bounds it (90 min
	// total, 120 s idle).
	pull *http.Client
}

// NewHTTPEngine returns an engine for the Docker socket. Both transports
// set Proxy to nil: no HTTP(S)_PROXY from the environment, the only target
// is the Unix socket (spec §3, §6.2).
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
				Proxy:                  nil,
				DialContext:            dial,
				ResponseHeaderTimeout:  12 * time.Second,
				MaxResponseHeaderBytes: 16 << 10,
				IdleConnTimeout:        60 * time.Second,
				MaxIdleConns:           2,
			},
		},
		pull: &http.Client{
			CheckRedirect: noRedirect,
			Transport: &http.Transport{
				Proxy:                  nil,
				DialContext:            dial,
				ResponseHeaderTimeout:  60 * time.Second,
				MaxResponseHeaderBytes: 16 << 10,
				DisableKeepAlives:      true,
			},
		},
	}
}

// dockerURL builds http://docker/v1.44<path> with an escaped raw path and
// an encoded query.
func dockerURL(path, rawPath string, q url.Values) string {
	u := url.URL{Scheme: "http", Host: "docker", Path: dockeredit.APIPrefix + path, RawQuery: q.Encode()}
	if rawPath != "" {
		u.RawPath = dockeredit.APIPrefix + rawPath
	}
	return u.String()
}

// createURL builds the POST /images/create URL. fromImage never carries a
// tag or digest and tag is never empty: an empty tag pulls every tag
// (spec §3, P-N3).
func createURL(fromImage, tag string) (string, error) {
	if !dockeredit.SafeDockerParam(fromImage) || !dockeredit.SafeDockerParam(tag) ||
		strings.ContainsAny(fromImage[strings.LastIndexByte(fromImage, '/')+1:], ":@") {
		return "", ErrUnsafeParam
	}
	return dockerURL("/images/create", "", url.Values{"fromImage": {fromImage}, "tag": {tag}}), nil
}

// inspectURL builds the GET /images/{canonical}/json URL with the name as
// one escaped path segment.
func inspectURL(canonical string) (string, error) {
	if !dockeredit.SafeDockerParam(canonical) {
		return "", ErrUnsafeParam
	}
	return dockerURL("/images/"+canonical+"/json", "/images/"+url.PathEscape(canonical)+"/json", nil), nil
}

func (e *HTTPEngine) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEngine, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%w: status %d", ErrEngine, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return fmt.Errorf("%w: read: %w", ErrEngine, err)
	}
	if len(body) > 1<<20 {
		return fmt.Errorf("%w: response larger than 1 MiB", ErrEngine)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: decode: %w", ErrEngine, err)
	}
	return nil
}

// Version implements Engine.
func (e *HTTPEngine) Version(ctx context.Context) (Version, error) {
	var v Version
	return v, e.getJSON(ctx, dockerURL("/version", "", nil), &v)
}

// Info implements Engine.
func (e *HTTPEngine) Info(ctx context.Context) (Info, error) {
	var v Info
	return v, e.getJSON(ctx, dockerURL("/info", "", nil), &v)
}

// ImageInspect implements Engine.
func (e *HTTPEngine) ImageInspect(ctx context.Context, canonical string) (Image, error) {
	u, err := inspectURL(canonical)
	if err != nil {
		return Image{}, err
	}
	var img Image
	return img, e.getJSON(ctx, u, &img)
}

// ImageCreate implements Engine. The body is empty; apart from
// X-Registry-Auth no platform and no other parameter is ever sent.
func (e *HTTPEngine) ImageCreate(ctx context.Context, fromImage, tag string, auth registryauth.Secret) (io.ReadCloser, error) {
	u, err := createURL(fromImage, tag)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if v := auth.Reveal(); v != "" {
		req.Header.Set("X-Registry-Auth", v)
	}
	resp, err := e.pull.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEngine, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10)) // best effort, only classified and logged
		var er struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &er) // a non-JSON body leaves the message empty
		return nil, &HTTPError{Status: resp.StatusCode, Message: er.Message}
	}
	return resp.Body, nil
}
