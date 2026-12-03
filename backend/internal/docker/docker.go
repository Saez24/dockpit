// Package docker talks to the Docker API through the helper Unix socket.
// Deliberately without the SDK so the binary stays small and dependency-free.
package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/reqinfo"
)

// Errors callers branch on.
var (
	// ErrNotFound: Docker answered 404 (no such container).
	ErrNotFound = errors.New("docker: not found")
	// ErrUnavailable: the socket could not be reached or the request timed out.
	ErrUnavailable = errors.New("docker: unavailable")
	// ErrDocker: Docker answered with another error status.
	ErrDocker = errors.New("docker: error response")
	// ErrElevationRequired indicates that the helper rejected the grant.
	ErrElevationRequired = errors.New("docker: elevation required")
	// ErrEditInProgress indicates that the helper locked the container for editing.
	ErrEditInProgress = errors.New("docker: edit in progress")
)

// CheckError is a refused checked start of a Dockpit-labelled container
// (image-pull spec §10). Code and violations come from the helper's fixed
// catalogue and are validated before use.
type CheckError struct {
	Status     int
	Code       string
	Violations []Violation
}

// Violation is one finding of a refused checked start.
type Violation struct {
	Code string `json:"code"`
	Path string `json:"path"`
}

func (e *CheckError) Error() string {
	return fmt.Sprintf("docker: checked start refused: HTTP %d (%s)", e.Status, e.Code)
}

// checkCodes are the codes a refused checked start may carry, with status.
var checkCodes = map[string]int{
	"policy_violation":        http.StatusUnprocessableEntity,
	"edit_unsupported":        http.StatusUnprocessableEntity,
	"start_check_unavailable": http.StatusServiceUnavailable,
	"busy":                    http.StatusConflict,
}

// Result is the outcome of a successful lifecycle action.
type Result string

// Results of Do. Unverified: Docker started the container, but it exited
// before the helper could check its mounts (IP-7).
const (
	Done       Result = ""
	Unverified Result = "unverified"
)

// ActionTimeout bounds one lifecycle action, including the helper's
// checked start (dockeredit.CheckedStartBudget, 51 s). It stays below the
// 60 s WriteTimeout of dockpitd and of the helper.
const ActionTimeout = 55 * time.Second

// maxResponse bounds every response body read from Docker.
const maxResponse = 16 << 20

// Action is a container lifecycle action.
type Action string

// The only actions the API offers.
const (
	Start   Action = "start"
	Stop    Action = "stop"
	Restart Action = "restart"
)

// Client is a Docker Engine API client. It is safe for concurrent use.
type Client struct {
	http *http.Client
	// action serves lifecycle actions with the longer ActionTimeout.
	action *http.Client
}

// New returns a client for the Docker socket at path socket.
func New(socket string) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		http: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: noRedirect,
			Transport: &http.Transport{
				DialContext:           dial,
				ResponseHeaderTimeout: 25 * time.Second,
				MaxIdleConns:          4,
				IdleConnTimeout:       60 * time.Second,
			},
		},
		action: &http.Client{
			Timeout:       ActionTimeout,
			CheckRedirect: noRedirect,
			Transport: &http.Transport{
				DialContext:           dial,
				ResponseHeaderTimeout: ActionTimeout - 5*time.Second,
				MaxIdleConns:          2,
				IdleConnTimeout:       60 * time.Second,
			},
		},
	}
}

// Container is the API view of a container.
type Container struct {
	ID             string             `json:"id"`
	Names          []string           `json:"names"`
	Image          string             `json:"image"`
	ComposeProject string             `json:"composeProject,omitempty"`
	State          string             `json:"state"`
	Status         string             `json:"status"`
	Created        int64              `json:"created"`
	Ports          []Port             `json:"ports"`
	Networks       []ContainerNetwork `json:"networks,omitempty"`
	Mounts         []ContainerMount   `json:"mounts,omitempty"`
}

// ContainerNetwork describes a network attachment exposed by the Docker list.
type ContainerNetwork struct {
	Name string `json:"name"`
	IP   string `json:"ip,omitempty"`
	MAC  string `json:"mac,omitempty"`
}

// ContainerMount maps a bind mount or Docker volume to its container path.
type ContainerMount struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

// Port is a published or exposed container port.
type Port struct {
	IP          string `json:"ip,omitempty"`
	PrivatePort int    `json:"privatePort"`
	PublicPort  int    `json:"publicPort,omitempty"`
	Type        string `json:"type"`
}

// Stats is a single resource snapshot of a container.
type Stats struct {
	CPUPercent float64 `json:"cpuPercent"`
	MemUsage   uint64  `json:"memUsageBytes"`
	MemLimit   uint64  `json:"memLimitBytes"`
}

// Summary counts containers by state.
type Summary struct {
	Running   int `json:"running"`
	Paused    int `json:"paused"`
	Stopped   int `json:"stopped"` // everything that is neither running nor paused
	Unhealthy int `json:"unhealthy"`
	Total     int `json:"total"`
}

func (c *Client) do(ctx context.Context, method, path, elevationToken string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, nil)
	if err != nil {
		return nil, fmt.Errorf("docker: build request %s %s: %w", method, path, err)
	}
	if elevationToken != "" {
		req.Header.Set("Authorization", "Bearer "+elevationToken)
	}
	reqinfo.ForwardID(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %s %s: %w", ErrUnavailable, method, path, err)
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024)) // best effort, only for the server log
		return nil, classify(resp, method, path, b)
	}
	return resp, nil
}

// classify maps an error status to the sentinel errors; b is only logged.
func classify(resp *http.Response, method, path string, b []byte) error {
	kind := ErrDocker
	switch resp.StatusCode {
	case http.StatusNotFound:
		kind = ErrNotFound
	case http.StatusForbidden:
		if method == http.MethodPost {
			kind = ErrElevationRequired
		}
	case http.StatusConflict:
		if method == http.MethodPost && strings.TrimSpace(string(b)) == "edit in progress" {
			return ErrEditInProgress
		}
	case http.StatusServiceUnavailable:
		kind = ErrUnavailable
	}
	if len(b) > 1024 {
		b = b[:1024]
	}
	return fmt.Errorf("%w: %s %s: %s: %q", kind, method, path, resp.Status, strings.TrimSpace(string(b)))
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	resp, err := c.do(ctx, http.MethodGet, path, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(out); err != nil {
		return fmt.Errorf("%w: decode %s: %w", ErrDocker, path, err)
	}
	return nil
}

type rawContainer struct {
	ID      string   `json:"Id"`
	Names   []string `json:"Names"`
	Image   string   `json:"Image"`
	State   string   `json:"State"`
	Status  string   `json:"Status"`
	Created int64    `json:"Created"`
	Labels  struct {
		ComposeProject string `json:"com.docker.compose.project"`
	} `json:"Labels"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress   string `json:"IPAddress"`
			IPv6Address string `json:"GlobalIPv6Address"`
			MAC         string `json:"MacAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	Ports []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
	Health *struct {
		Status string `json:"Status"`
	} `json:"Health"` // newer API versions only
}

func (r rawContainer) unhealthy() bool {
	if r.Health != nil && r.Health.Status != "" {
		return r.Health.Status == "unhealthy"
	}
	return strings.Contains(r.Status, "(unhealthy)")
}

func (c *Client) list(ctx context.Context) ([]rawContainer, error) {
	var raw []rawContainer
	if err := c.get(ctx, "/containers/json?all=true", &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// Containers lists all containers, including stopped ones.
func (c *Client) Containers(ctx context.Context) ([]Container, error) {
	raw, err := c.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(raw))
	for _, r := range raw {
		ct := Container{ID: r.ID, Image: r.Image, State: r.State, Status: r.Status, Created: r.Created,
			ComposeProject: r.Labels.ComposeProject,
		}
		for _, n := range r.Names {
			ct.Names = append(ct.Names, strings.TrimPrefix(n, "/"))
		}
		for _, p := range r.Ports {
			ct.Ports = append(ct.Ports, Port{p.IP, p.PrivatePort, p.PublicPort, p.Type})
		}
		for name, network := range r.NetworkSettings.Networks {
			ip := network.IPAddress
			if ip == "" {
				ip = network.IPv6Address
			}
			ct.Networks = append(ct.Networks, ContainerNetwork{Name: name, IP: ip, MAC: network.MAC})
		}
		sort.Slice(ct.Networks, func(i, j int) bool { return ct.Networks[i].Name < ct.Networks[j].Name })
		for _, mount := range r.Mounts {
			switch mount.Type {
			case "bind":
				ct.Mounts = append(ct.Mounts, ContainerMount{Source: mount.Source, Destination: mount.Destination})
			case "volume":
				ct.Mounts = append(ct.Mounts, ContainerMount{Source: mount.Name, Destination: mount.Destination})
			}
		}
		out = append(out, ct)
	}
	return out, nil
}

// Summary counts containers by state from the container list (no stats API).
func (c *Client) Summary(ctx context.Context) (Summary, error) {
	raw, err := c.list(ctx)
	if err != nil {
		return Summary{}, err
	}
	var s Summary
	for _, r := range raw {
		switch r.State {
		case "running":
			s.Running++
		case "paused":
			s.Paused++
		default:
			s.Stopped++
		}
		if r.unhealthy() {
			s.Unhealthy++
		}
	}
	s.Total = len(raw)
	return s, nil
}

// ContainerStats returns one snapshot (CPU delta from Docker's precpu values).
// id must have been validated by the caller.
func (c *Client) ContainerStats(ctx context.Context, id string) (Stats, error) {
	var r struct {
		CPU struct {
			Usage struct {
				Total uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			System uint64 `json:"system_cpu_usage"`
			Online uint32 `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPU struct {
			Usage struct {
				Total uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			System uint64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		Mem struct {
			Usage uint64            `json:"usage"`
			Limit uint64            `json:"limit"`
			Stats map[string]uint64 `json:"stats"`
		} `json:"memory_stats"`
	}
	if err := c.get(ctx, "/containers/"+id+"/stats?stream=false&one-shot=false", &r); err != nil {
		return Stats{}, err
	}
	var s Stats
	cpuDelta := float64(r.CPU.Usage.Total) - float64(r.PreCPU.Usage.Total)
	sysDelta := float64(r.CPU.System) - float64(r.PreCPU.System)
	if sysDelta > 0 && cpuDelta > 0 {
		n := float64(r.CPU.Online)
		if n == 0 {
			n = 1
		}
		s.CPUPercent = cpuDelta / sysDelta * n * 100
	}
	cache := r.Mem.Stats["inactive_file"]
	if cache == 0 {
		cache = r.Mem.Stats["cache"]
	}
	if r.Mem.Usage > cache {
		s.MemUsage = r.Mem.Usage - cache
	} else {
		s.MemUsage = r.Mem.Usage
	}
	s.MemLimit = r.Mem.Limit
	return s, nil
}

// minPrefix is the shortest ID prefix ResolveID accepts (docker ps length).
const minPrefix = 12

// ResolveID maps a container reference from the UI (full ID, name or an ID
// prefix of at least 12 characters) to the full 64-hex ID. The helper
// accepts lifecycle actions only by full ID (M5). An unknown or ambiguous
// reference returns ErrNotFound.
func (c *Client) ResolveID(ctx context.Context, ref string) (string, error) {
	raw, err := c.list(ctx)
	if err != nil {
		return "", err
	}
	var byName, byPrefix []string
	for _, r := range raw {
		if !isFullID(r.ID) {
			continue
		}
		if r.ID == ref {
			return r.ID, nil
		}
		for _, n := range r.Names {
			if strings.TrimPrefix(n, "/") == ref {
				byName = append(byName, r.ID)
			}
		}
		if len(ref) >= minPrefix && strings.HasPrefix(r.ID, ref) {
			byPrefix = append(byPrefix, r.ID)
		}
	}
	switch {
	case len(byName) == 1:
		return byName[0], nil
	case len(byName) == 0 && len(byPrefix) == 1:
		return byPrefix[0], nil
	}
	return "", fmt.Errorf("%w: container %q unknown or ambiguous", ErrNotFound, ref)
}

func isFullID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Do runs a lifecycle action. id must be a full 64-hex ID from ResolveID;
// the helper rejects names and short IDs. A refused checked start is a
// *CheckError.
func (c *Client) Do(ctx context.Context, id string, a Action, elevationToken string) (Result, error) {
	switch a {
	case Start, Stop, Restart:
	default:
		return Done, fmt.Errorf("docker: unknown action %q", a)
	}
	ctx, cancel := context.WithTimeout(ctx, ActionTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker/containers/"+id+"/"+string(a), nil)
	if err != nil {
		return Done, fmt.Errorf("docker: build action request: %w", err)
	}
	if elevationToken != "" {
		req.Header.Set("Authorization", "Bearer "+elevationToken)
	}
	reqinfo.ForwardID(req)
	resp, err := c.action.Do(req)
	if err != nil {
		return Done, fmt.Errorf("%w: POST %s: %w", ErrUnavailable, a, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // bounded; parsed below or only logged
	isJSON := strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json")
	switch {
	case resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified:
		return Done, nil
	case resp.StatusCode == http.StatusOK && isJSON:
		var out struct {
			Result string `json:"result"`
		}
		if json.Unmarshal(body, &out) == nil && out.Result == string(Unverified) {
			return Unverified, nil
		}
		return Done, fmt.Errorf("%w: POST %s: unexpected result", ErrDocker, a)
	case resp.StatusCode < 300:
		return Done, nil
	}
	if isJSON {
		var e struct {
			Error      string      `json:"error"`
			Violations []Violation `json:"violations"`
		}
		if json.Unmarshal(body, &e) == nil {
			if st, ok := checkCodes[e.Error]; ok && st == resp.StatusCode {
				return Done, &CheckError{Status: st, Code: e.Error, Violations: validViolations(e.Violations)}
			}
		}
	}
	return Done, classify(resp, http.MethodPost, string(a), body)
}

// reViolationCode and maxViolations bound the findings forwarded to clients.
var reViolationCode = regexp.MustCompile(`^[a-z_]{1,64}$`)

const maxViolations = 64

// validViolations keeps findings with a catalogue-shaped code and a
// bounded, printable path.
func validViolations(vs []Violation) []Violation {
	out := []Violation{}
	for _, v := range vs {
		if len(out) == maxViolations {
			break
		}
		if !reViolationCode.MatchString(v.Code) || len(v.Path) > 256 || strings.IndexFunc(v.Path, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			continue
		}
		out = append(out, v)
	}
	return out
}
