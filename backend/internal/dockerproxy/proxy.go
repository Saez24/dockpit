// Package dockerproxy brokers a fixed set of Docker Engine operations over a Unix socket.
package dockerproxy

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	listTarget    = "/containers/json?all=true"
	statsQuery    = "?stream=false&one-shot=false"
	maxResponse   = 16 << 20
	maxConcurrent = 8
)

var containerID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// fullID is the only accepted form for lifecycle actions (M5): a name or
// short ID could resolve to another container, e.g. the new container of a
// running edit job with the original name.
var fullID = regexp.MustCompile(`^[a-f0-9]{64}$`)

// operation holds the canonical target and, for lifecycle requests, the audit fields.
type operation struct {
	target string
	id     string
	action string
	// project, if set, reduces a successful read response to the fields
	// that may cross the privilege boundary.
	project func([]byte) ([]byte, error)
	// limit, if positive, replaces maxResponse for the daemon response.
	limit int
}

// allowed reports whether the method and request target name exactly one supported operation.
// Generated targets are sent to the daemon without forwarding the original URL.
func allowed(method, target string) (operation, bool) {
	if method == http.MethodGet && target == listTarget {
		return operation{target: listTarget}, true
	}
	if method == http.MethodGet && target == networksTarget {
		return operation{target: networksTarget, project: projectNetworks, limit: maxNetworksResponse}, true
	}
	rest, ok := strings.CutPrefix(target, "/containers/")
	if !ok {
		return operation{}, false
	}
	id, route, ok := strings.Cut(rest, "/")
	if !ok || !containerID.MatchString(id) {
		return operation{}, false
	}
	path := "/containers/" + id + "/"
	if method == http.MethodGet && route == "stats"+statsQuery {
		return operation{target: path + "stats" + statsQuery}, true
	}
	if method == http.MethodPost && fullID.MatchString(id) {
		switch route {
		case "start", "stop", "restart":
			return operation{target: path + route, id: id, action: route}, true
		}
	}
	return operation{}, false
}

type broker struct {
	engine *http.Client
	log    *slog.Logger
	active chan struct{}
}

// New returns an allowlist handler for a trusted Unix listener.
// The listener must enforce peer credentials before giving requests to the handler.
func New(socket string, logger *slog.Logger) http.Handler {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &broker{
		engine: &http.Client{
			Timeout: 25 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, "unix", socket)
				},
				ResponseHeaderTimeout:  24 * time.Second,
				MaxResponseHeaderBytes: 16 << 10,
				IdleConnTimeout:        60 * time.Second,
				MaxIdleConns:           4,
			},
		},
		log:    logger,
		active: make(chan struct{}, maxConcurrent),
	}
}

func (b *broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op, ok := allowed(r.Method, r.RequestURI)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.Header.Get("Upgrade") != "" {
		http.Error(w, "body or upgrade not supported", http.StatusBadRequest)
		return
	}

	// Keep upstream work and buffered responses bounded even if callers stop reading.
	select {
	case b.active <- struct{}{}:
		defer func() { <-b.active }()
	default:
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return
	}

	limit := maxResponse
	if op.limit > 0 {
		limit = op.limit
	}
	status, payload, err := b.execute(r.Context(), r.Method, op.target, limit)
	if err == nil && status == http.StatusOK && op.project != nil {
		if payload, err = op.project(payload); err != nil {
			status, payload = http.StatusBadGateway, nil
		}
	}
	if err != nil {
		b.log.WarnContext(r.Context(), "docker proxy request failed", "error", err)
	}
	if op.action != "" {
		b.log.InfoContext(r.Context(), "docker proxy lifecycle action", "action", op.action, "container", op.id, "status", status)
	}
	if status >= 400 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if len(payload) > 0 {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			b.log.DebugContext(r.Context(), "docker proxy response interrupted", "error", err)
		}
	}
}

// execute originates a bodyless request, preserves lifecycle outcomes and only returns JSON read bodies
// of at most limit bytes.
func (b *broker) execute(ctx context.Context, method, target string, limit int) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+target, nil)
	if err != nil {
		return http.StatusBadGateway, nil, fmt.Errorf("build daemon request: %w", err)
	}
	resp, err := b.engine.Do(req)
	if err != nil {
		return http.StatusServiceUnavailable, nil, fmt.Errorf("call daemon: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return http.StatusNotFound, nil, nil
	case resp.StatusCode == http.StatusNotModified && method == http.MethodPost:
		return http.StatusNotModified, nil, nil
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return http.StatusBadGateway, nil, fmt.Errorf("daemon returned status %d", resp.StatusCode)
	case method == http.MethodPost:
		return http.StatusNoContent, nil, nil
	}

	payload, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return http.StatusBadGateway, nil, fmt.Errorf("read daemon response: %w", err)
	}
	if len(payload) > limit {
		return http.StatusBadGateway, nil, fmt.Errorf("daemon response exceeds %d bytes", limit)
	}
	return http.StatusOK, payload, nil
}
