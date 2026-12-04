package dockeredit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

const (
	composeProjectLabel = "com.docker.compose.project"
	composeServiceLabel = "com.docker.compose.service"
	composeHashLabel    = "com.docker.compose.config-hash"
	dockpitStackLabel   = "io.dockpit.stack"
)

// StackEngine is the label-filtered, read-only engine catalogue for stacks.
type StackEngine interface {
	ContainersByLabel(ctx context.Context, labels ...string) ([]StackContainer, error)
	NetworksByLabel(ctx context.Context, labels ...string) ([]StackResource, error)
	VolumesByLabel(ctx context.Context, labels ...string) ([]StackResource, error)
	// NetworkList lists every network with its IPAM pools. Stack planning
	// needs all subnets to rule out overlaps (ST-20 rule 6).
	NetworkList(ctx context.Context) ([]StackNetworkInfo, error)
}

// StackNetworkInfo is the Dockpit-owned subset of a network in GET /networks
// and GET /networks/{name}.
type StackNetworkInfo struct {
	ID         string `json:"Id"`
	Name       string `json:"Name"`
	Driver     string `json:"Driver"`
	Scope      string `json:"Scope"`
	Internal   bool   `json:"Internal"`
	EnableIPv6 bool   `json:"EnableIPv6"`
	Attachable bool   `json:"Attachable"`
	IPAM       struct {
		Driver string     `json:"Driver"`
		Config []IPAMPool `json:"Config"`
	} `json:"IPAM"`
	Options map[string]string `json:"Options"`
	Labels  map[string]string `json:"Labels"`
	// Containers is set by GET /networks/{id} only; a rollback removes a
	// network only while it is empty (ST-29).
	Containers map[string]json.RawMessage `json:"Containers"`
}

// StackContainer contains the list fields needed for stack inventory.
type StackContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
}

// StackResource contains the resource identity and labels used by stacks.
type StackResource struct {
	ID     string            `json:"Id"`
	Name   string            `json:"Name"`
	Labels map[string]string `json:"Labels"`
}

// labelQuery encodes Docker's filters parameter without involving the path.
func labelQuery(query url.Values, labels []string) (string, error) {
	if len(labels) == 0 {
		return "", fmt.Errorf("%w: missing label filter", ErrEngine)
	}
	data, err := json.Marshal(map[string][]string{"label": labels})
	if err != nil {
		return "", fmt.Errorf("%w: encode label filter: %w", ErrEngine, err)
	}
	query.Set("filters", string(data))
	return "?" + query.Encode(), nil
}

// ContainersByLabel lists all containers matching the filters, including stopped ones.
func (e *HTTPEngine) ContainersByLabel(ctx context.Context, labels ...string) ([]StackContainer, error) {
	query, err := labelQuery(url.Values{"all": {"true"}}, labels)
	if err != nil {
		return nil, err
	}
	var result []StackContainer
	err = e.getLabelList(ctx, "/containers/json"+query, &result)
	if err == nil && result == nil {
		err = fmt.Errorf("%w: invalid container list", ErrEngine)
	}
	return result, err
}

// NetworksByLabel lists networks matching the filters.
func (e *HTTPEngine) NetworksByLabel(ctx context.Context, labels ...string) ([]StackResource, error) {
	query, err := labelQuery(url.Values{}, labels)
	if err != nil {
		return nil, err
	}
	var result []StackResource
	err = e.getLabelList(ctx, "/networks"+query, &result)
	if err == nil && result == nil {
		err = fmt.Errorf("%w: invalid network list", ErrEngine)
	}
	return result, err
}

// NetworkList lists all networks (GET /networks without filters).
func (e *HTTPEngine) NetworkList(ctx context.Context) ([]StackNetworkInfo, error) {
	var result []StackNetworkInfo
	err := e.getLabelList(ctx, "/networks", &result)
	if err == nil && result == nil {
		err = fmt.Errorf("%w: invalid network list", ErrEngine)
	}
	return result, err
}

// VolumesByLabel lists volumes matching the filters.
func (e *HTTPEngine) VolumesByLabel(ctx context.Context, labels ...string) ([]StackResource, error) {
	query, err := labelQuery(url.Values{}, labels)
	if err != nil {
		return nil, err
	}
	var result struct {
		Volumes  json.RawMessage
		Warnings []string
	}
	if err := e.getLabelList(ctx, "/volumes"+query, &result); err != nil {
		return nil, err
	}
	var volumes []StackResource
	if len(result.Warnings) != 0 || json.Unmarshal(result.Volumes, &volumes) != nil {
		return nil, fmt.Errorf("%w: incomplete volume list", ErrEngine)
	}
	return volumes, nil
}

func (e *HTTPEngine) getLabelList(ctx context.Context, path string, out any) error {
	data, err := e.get(ctx, path, maxContainerList)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: invalid label list response", ErrEngine)
	}
	return nil
}
