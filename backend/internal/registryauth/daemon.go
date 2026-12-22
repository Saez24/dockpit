package registryauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Bounds of the answers of the daemon (spec §6.2).
const (
	maxInfo = 1 << 20
	maxAuth = 64 << 10
)

// RegistryConfig is the subset of RegistryConfig in GET /info.
type RegistryConfig struct {
	IndexConfigs map[string]struct {
		Secure bool `json:"Secure"`
	} `json:"IndexConfigs"`
	Mirrors               []string `json:"Mirrors"`
	InsecureRegistryCIDRs []string `json:"InsecureRegistryCIDRs"`
}

// Daemon is the closed set of Docker calls of the credential operations.
type Daemon interface {
	RegistryConfig(ctx context.Context) (RegistryConfig, error)
	// CheckLogin asks POST /auth whether the registry accepts c. ErrDenied
	// means it does not; any other error means that nothing is known.
	CheckLogin(ctx context.Context, c Credential) error
}

// ErrDenied reports a login the registry refused.
var ErrDenied = errors.New("registry refused the login")

// HTTPDaemon talks to the Docker Unix socket.
type HTTPDaemon struct{ client *http.Client }

// NewHTTPDaemon returns a daemon client: no proxy, no redirects. Every call is
// bounded by its context.
func NewHTTPDaemon(socket string) *HTTPDaemon {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &HTTPDaemon{client: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
			MaxResponseHeaderBytes: 16 << 10,
			DisableKeepAlives:      true,
		},
	}}
}

// RegistryConfig implements Daemon.
func (d *HTTPDaemon) RegistryConfig(ctx context.Context) (RegistryConfig, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+dockeredit.APIPrefix+"/info", nil)
	if err != nil {
		return RegistryConfig{}, fmt.Errorf("build request: %w", err)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return RegistryConfig{}, fmt.Errorf("docker info: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxInfo+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(body) > maxInfo {
		return RegistryConfig{}, fmt.Errorf("docker info: status %d, unusable answer", resp.StatusCode)
	}
	var info struct {
		RegistryConfig *RegistryConfig `json:"RegistryConfig"`
	}
	if err := json.Unmarshal(body, &info); err != nil || info.RegistryConfig == nil {
		return RegistryConfig{}, errors.New("docker info without RegistryConfig")
	}
	return *info.RegistryConfig, nil
}

// CheckLogin implements Daemon. The answer may mirror the token: it is only
// classified, and neither it nor the returned identity token is kept or
// returned (UR-11).
func (d *HTTPDaemon) CheckLogin(ctx context.Context, c Credential) error {
	body, err := json.Marshal(authConfigOf(c))
	if err != nil {
		return errors.New("encode login")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+dockeredit.APIPrefix+"/auth", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return errors.New("docker auth: request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxAuth)) // best effort, only classified
	var er struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &er) // a non-JSON body leaves the message empty
	if Denied(resp.StatusCode, er.Message) {
		return ErrDenied
	}
	return fmt.Errorf("docker auth: status %d", resp.StatusCode)
}
