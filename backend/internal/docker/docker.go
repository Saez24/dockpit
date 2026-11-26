// Package docker spricht die Docker Engine API direkt über den Unix-Socket.
// Bewusst ohne SDK, damit das Binary klein und abhängigkeitsfrei bleibt.
package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	http *http.Client
}

func New(socket string) *Client {
	return &Client{http: &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
		},
	}}
}

type Container struct {
	ID      string   `json:"id"`
	Names   []string `json:"names"`
	Image   string   `json:"image"`
	State   string   `json:"state"`
	Status  string   `json:"status"`
	Created int64    `json:"created"`
	Ports   []Port   `json:"ports"`
}

type Port struct {
	IP          string `json:"ip,omitempty"`
	PrivatePort int    `json:"privatePort"`
	PublicPort  int    `json:"publicPort,omitempty"`
	Type        string `json:"type"`
}

type Stats struct {
	CPUPercent float64 `json:"cpuPercent"`
	MemUsage   uint64  `json:"memUsageBytes"`
	MemLimit   uint64  `json:"memLimitBytes"`
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("docker: %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Containers(ctx context.Context) ([]Container, error) {
	var raw []struct {
		ID      string   `json:"Id"`
		Names   []string `json:"Names"`
		Image   string   `json:"Image"`
		State   string   `json:"State"`
		Status  string   `json:"Status"`
		Created int64    `json:"Created"`
		Ports   []struct {
			IP          string `json:"IP"`
			PrivatePort int    `json:"PrivatePort"`
			PublicPort  int    `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
	}
	if err := c.get(ctx, "/containers/json?all=true", &raw); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(raw))
	for _, r := range raw {
		ct := Container{ID: r.ID, Image: r.Image, State: r.State, Status: r.Status, Created: r.Created}
		for _, n := range r.Names {
			ct.Names = append(ct.Names, strings.TrimPrefix(n, "/"))
		}
		for _, p := range r.Ports {
			ct.Ports = append(ct.Ports, Port{p.IP, p.PrivatePort, p.PublicPort, p.Type})
		}
		out = append(out, ct)
	}
	return out, nil
}

// ContainerStats liefert einen Einzel-Snapshot (CPU-Delta aus Docker's precpu).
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

// Action führt start/stop/restart aus.
func (c *Client) Action(ctx context.Context, id, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unbekannte Aktion %q", action)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker/containers/"+id+"/"+action, nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("docker: %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return nil
}
