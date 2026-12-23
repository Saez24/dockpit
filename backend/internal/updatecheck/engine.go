package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Engine is the closed set of Docker calls of the update check (spec §4.1).
// All of them only read.
type Engine interface {
	Version(ctx context.Context) (dockeredit.VersionInfo, error)
	ContainerList(ctx context.Context) ([]dockeredit.ContainerSummary, error)
	ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error)
	// ImageInspect returns an error matching dockeredit.ErrNotFound for a
	// missing image.
	ImageInspect(ctx context.Context, ref string) ([]byte, error)
	RegistryInfo(ctx context.Context) (RegistryConfig, error)
	// ContainerdStore reports whether dockerd uses the containerd image
	// store; an error means that it is unclear.
	ContainerdStore(ctx context.Context) (bool, error)
	// DistributionInspect returns the digest of canonical in its registry. A
	// status other than 200 is an *HTTPError. auth is the X-Registry-Auth
	// value, empty for an anonymous query.
	DistributionInspect(ctx context.Context, canonical string, auth registryauth.Secret) (string, error)
}

// RegistryConfig is the subset of RegistryConfig in GET /info.
type RegistryConfig struct {
	IndexConfigs map[string]struct {
		Secure bool `json:"Secure"`
	} `json:"IndexConfigs"`
	Mirrors               []string `json:"Mirrors"`
	InsecureRegistryCIDRs []string `json:"InsecureRegistryCIDRs"`
}

// HTTPError is a non-200 answer of the distribution call. Message is for
// classification and the helper log only.
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("docker distribution: status %d", e.Status) }

// errBadResponse reports an empty, oversized or unreadable engine answer
// (CU-4).
var errBadResponse = errors.New("invalid docker response")

// maxDistribution bounds the distribution answer (CU-4).
const maxDistribution = 64 << 10

var reDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func isImageID(s string) bool { return reDigest.MatchString(s) }

// HTTPEngine talks to the Docker Unix socket. The read calls of the edit
// engine are reused.
type HTTPEngine struct {
	*dockeredit.HTTPEngine
	client *http.Client
}

// NewHTTPEngine returns an engine for the Docker socket: no proxy, no
// redirects. Registry credentials only go with the distribution call. Every
// call is bounded by its context.
func NewHTTPEngine(socket string) *HTTPEngine {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &HTTPEngine{
		HTTPEngine: dockeredit.NewHTTPEngine(socket),
		client: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				Proxy: nil,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, "unix", socket)
				},
				MaxResponseHeaderBytes: 16 << 10,
				DisableKeepAlives:      true,
			},
		},
	}
}

// get fetches u and returns at most limit bytes of a 200 answer.
func (e *HTTPEngine) get(ctx context.Context, u url.URL, limit int64, auth registryauth.Secret) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if v := auth.Reveal(); v != "" {
		req.Header.Set("X-Registry-Auth", v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", dockeredit.ErrEngine, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10)) // best effort, only classified and logged
		var er struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &er) // a non-JSON body leaves the message empty
		return nil, &HTTPError{Status: resp.StatusCode, Message: er.Message}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read: %w", errBadResponse, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%w: larger than %d bytes", errBadResponse, limit)
	}
	return body, nil
}

// RegistryInfo implements Engine. A /info without RegistryConfig is an
// error: the insecure-registry checks need it (fail closed).
func (e *HTTPEngine) RegistryInfo(ctx context.Context) (RegistryConfig, error) {
	body, err := e.get(ctx, url.URL{Scheme: "http", Host: "docker", Path: dockeredit.APIPrefix + "/info"}, 1<<20, registryauth.Secret{})
	if err != nil {
		return RegistryConfig{}, err
	}
	var info struct {
		RegistryConfig *RegistryConfig `json:"RegistryConfig"`
	}
	if err := json.Unmarshal(body, &info); err != nil || info.RegistryConfig == nil {
		return RegistryConfig{}, fmt.Errorf("%w: /info without RegistryConfig", errBadResponse)
	}
	return *info.RegistryConfig, nil
}

// ContainerdStore implements Engine as the image pull does (image-pull spec
// §6.3). An /info without a storage driver is an error.
func (e *HTTPEngine) ContainerdStore(ctx context.Context) (bool, error) {
	body, err := e.get(ctx, url.URL{Scheme: "http", Host: "docker", Path: dockeredit.APIPrefix + "/info"}, 1<<20, registryauth.Secret{})
	if err != nil {
		return false, err
	}
	var info struct {
		Driver       string     `json:"Driver"`
		DriverStatus [][]string `json:"DriverStatus"`
	}
	if err := json.Unmarshal(body, &info); err != nil || info.Driver == "" {
		return false, fmt.Errorf("%w: /info without storage driver", errBadResponse)
	}
	return slices.ContainsFunc(info.DriverStatus, func(kv []string) bool {
		return len(kv) == 2 && kv[0] == "driver-type" && kv[1] == "io.containerd.snapshotter.v1"
	}), nil
}

// distributionURL builds GET /distribution/{canonical}/json with the name as
// one escaped path segment (CU-2).
func distributionURL(canonical string) (url.URL, error) {
	if !dockeredit.SafeDockerParam(canonical) {
		return url.URL{}, errors.New("unsafe docker url parameter")
	}
	return url.URL{
		Scheme: "http", Host: "docker",
		Path:    dockeredit.APIPrefix + "/distribution/" + canonical + "/json",
		RawPath: dockeredit.APIPrefix + "/distribution/" + url.PathEscape(canonical) + "/json",
	}, nil
}

// DistributionInspect implements Engine.
func (e *HTTPEngine) DistributionInspect(ctx context.Context, canonical string, auth registryauth.Secret) (string, error) {
	u, err := distributionURL(canonical)
	if err != nil {
		return "", err
	}
	body, err := e.get(ctx, u, maxDistribution, auth)
	if err != nil {
		return "", err
	}
	return parseDistribution(body)
}

// parseDistribution returns Descriptor.Digest of a distribution answer. The
// registry controls the content, so only a well-formed digest passes (CU-4).
func parseDistribution(body []byte) (string, error) {
	var d struct {
		Descriptor struct {
			Digest string `json:"digest"`
		} `json:"Descriptor"`
	}
	if len(body) == 0 || len(body) > maxDistribution || json.Unmarshal(body, &d) != nil ||
		!reDigest.MatchString(d.Descriptor.Digest) {
		return "", fmt.Errorf("%w: distribution", errBadResponse)
	}
	return d.Descriptor.Digest, nil
}
