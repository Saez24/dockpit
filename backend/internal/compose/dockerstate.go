package compose

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Engine is what the stacks need of the Docker Engine.
type Engine interface {
	ContainersByLabel(ctx context.Context, labels ...string) ([]dockeredit.StackContainer, error)
	ContainerList(ctx context.Context) ([]dockeredit.ContainerSummary, error)
	ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error)
	NetworkInspect(ctx context.Context, name string) ([]byte, error)
	VolumeInspect(ctx context.Context, name string) ([]byte, error)
	ImageInspect(ctx context.Context, ref string) ([]byte, error)
	ContainerChanges(ctx context.Context, id string) ([]byte, error)
	NetworkList(ctx context.Context) ([]dockeredit.StackNetworkInfo, error)
	// ExternalNetworkCreate and VolumeCreate make what a model misses (§9);
	// nothing else is changed through the engine.
	ExternalNetworkCreate(ctx context.Context, body *dockeredit.ExternalNetworkBody) error
	VolumeCreate(ctx context.Context, body *dockeredit.VolumeCreateBody) (*dockeredit.VolumeInfo, error)
	// Stopping, starting and removing own containers, and the networks and
	// volumes a confirmed removal names (§11).
	ContainerStart(ctx context.Context, id string) error
	ContainerStop(ctx context.Context, id string, timeout int) error
	ContainerRemoveKeepVolumes(ctx context.Context, id string) error
	NetworkRemove(ctx context.Context, id string) error
	VolumeRemove(ctx context.Context, name string) error
}

const (
	labelService      = "com.docker.compose.service"
	maxTakeoverShown  = 64
	maxWriterNames    = 20
	maxInspectedMount = 256
)

var (
	reResourceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
	reContainerID  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// existingNetwork is the part of a network of the Engine the check compares.
type existingNetwork struct {
	ID         string `json:"Id"`
	Name       string `json:"Name"`
	Driver     string `json:"Driver"`
	Internal   bool   `json:"Internal"`
	Attachable bool   `json:"Attachable"`
	EnableIPv4 *bool  `json:"EnableIPv4"`
	EnableIPv6 bool   `json:"EnableIPv6"`
	IPAM       struct {
		Driver string `json:"Driver"`
		Config []struct {
			Subnet  string `json:"Subnet"`
			Gateway string `json:"Gateway"`
			IPRange string `json:"IPRange"`
		} `json:"Config"`
	} `json:"IPAM"`
	Options    map[string]string `json:"Options"`
	Labels     map[string]string `json:"Labels"`
	Containers map[string]struct {
		Name string `json:"Name"`
	} `json:"Containers"`
}

// dockerState is one look at Docker.
type dockerState struct {
	// project are the containers with the project label of the stack, own and
	// foreign ones.
	project []dockeredit.StackContainer
	all     []dockeredit.ContainerSummary
	// networks and volumes are those of the model that exist, by name.
	networks map[string]existingNetwork
	volumes  map[string]dockeredit.VolumeInfo
}

func dockerError(err error) error { return fail(CodeDockerUnavailable, "", err) }

func oneoff(c dockeredit.StackContainer) bool {
	return strings.EqualFold(c.Labels[labelOneoff], "True")
}

// readDocker reads the containers, networks and volumes the model touches.
func (s *Service) readDocker(ctx context.Context, name string, m *model, f *findings) (*dockerState, error) {
	if s.engine == nil {
		return nil, dockerError(errors.New("no engine"))
	}
	project, err := s.engine.ContainersByLabel(ctx, labelProject+"="+name)
	if err != nil {
		return nil, dockerError(err)
	}
	all, err := s.engine.ContainerList(ctx)
	if err != nil {
		return nil, dockerError(err)
	}
	d := &dockerState{all: all, networks: map[string]existingNetwork{}, volumes: map[string]dockeredit.VolumeInfo{}}
	for _, c := range project {
		// The label filter is checked again.
		if c.Labels[labelProject] == name && !oneoff(c) {
			d.project = append(d.project, c)
		}
	}
	slices.SortFunc(d.project, func(a, b dockeredit.StackContainer) int { return strings.Compare(a.ID, b.ID) })
	for _, section := range []struct {
		key     string
		entries map[string]object
		read    func(name string) error
	}{
		{"networks", m.networks, func(n string) error {
			raw, err := s.engine.NetworkInspect(ctx, n)
			if errors.Is(err, dockeredit.ErrNotFound) {
				return nil
			}
			var net existingNetwork
			if err == nil {
				err = json.Unmarshal(raw, &net)
			}
			// Docker also finds a network by the prefix of its ID.
			if err == nil && net.Name == n {
				d.networks[n] = net
			}
			return err
		}},
		{"volumes", m.volumes, func(n string) error {
			v, err := s.volume(ctx, n)
			if err == nil && v != nil {
				d.volumes[n] = *v
			}
			return err
		}},
	} {
		for _, key := range slices.Sorted(maps.Keys(section.entries)) {
			n := unescape(text(section.entries[key]["name"]))
			if !reResourceName.MatchString(n) {
				f.add(Finding{Code: FindResourceName, Key: section.key + "." + key, Name: n})
				continue
			}
			if err := section.read(n); err != nil {
				return nil, dockerError(err)
			}
		}
	}
	return d, nil
}

// volume returns a volume, or nil if there is none.
func (s *Service) volume(ctx context.Context, name string) (*dockeredit.VolumeInfo, error) {
	raw, err := s.engine.VolumeInspect(ctx, name)
	if errors.Is(err, dockeredit.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v dockeredit.VolumeInfo
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, errors.New("volume inspect not readable")
	}
	if v.Name != name {
		return nil, nil
	}
	return &v, nil
}

// projectOf returns the own containers of the project name: with its label, no
// one-off, made in dir or confirmed (SC-19).
func (d *dockerState) projectOf(name, dir string, confirmed []string) []dockeredit.StackContainer {
	mine := &dockerState{}
	for _, c := range d.project {
		if c.Labels[labelProject] == name && !oneoff(c) {
			mine.project = append(mine.project, c)
		}
	}
	own, _ := mine.split(dir, confirmed)
	return own
}

// split divides the containers of the project into own and foreign ones
// (SC-19).
func (d *dockerState) split(dir string, confirmed []string) (own, foreign []dockeredit.StackContainer) {
	for _, c := range d.project {
		if c.Labels[labelWorkingDir] == dir || slices.Contains(confirmed, c.ID) {
			own = append(own, c)
		} else {
			foreign = append(foreign, c)
		}
	}
	return own, foreign
}

func containerName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.TrimPrefix(names[0], "/")
}

// serviceNames are the container_name values of the model.
func (d *dockerState) containerNames(name string, m *model, f *findings) {
	for _, service := range slices.Sorted(maps.Keys(m.services)) {
		wanted := unescape(text(m.services[service]["container_name"]))
		if wanted == "" {
			continue
		}
		for _, c := range d.all {
			if containerName(c.Names) != wanted {
				continue
			}
			mine := slices.ContainsFunc(d.project, func(p dockeredit.StackContainer) bool { return p.ID == c.ID })
			if !mine {
				f.add(Finding{Code: FindContainerName, Service: service, Key: "container_name", Name: wanted})
			}
		}
	}
}

// missing reports external networks and volumes that do not exist (§9).
func (d *dockerState) missing(m *model, f *findings, lines map[string]int) {
	for _, section := range []struct {
		key, code string
		entries   map[string]object
		exists    func(string) bool
	}{
		{"networks", FindNetworkMissing, m.networks, func(n string) bool { _, ok := d.networks[n]; return ok }},
		{"volumes", FindVolumeMissing, m.volumes, func(n string) bool { _, ok := d.volumes[n]; return ok }},
	} {
		for _, key := range slices.Sorted(maps.Keys(section.entries)) {
			e := section.entries[key]
			name := unescape(text(e["name"]))
			if isTrue(e["external"]) && !section.exists(name) {
				f.add(Finding{Code: section.code, Service: m.user(section.key, key), Key: section.key + "." + key,
					Line: lines[section.key+"/"+key], Name: name})
			}
		}
	}
}

// user returns the first service that uses the network or volume key.
func (m *model) user(section, key string) string {
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		s := m.services[name]
		if section == "networks" {
			if _, ok := obj(s["networks"])[key]; ok {
				return name
			}
			continue
		}
		for _, v := range list(s["volumes"]) {
			if mount := obj(v); text(mount["type"]) == "volume" && text(mount["source"]) == key {
				return name
			}
		}
	}
	return ""
}

var remoteNetworkDrivers = set("macvlan", "ipvlan", "host")

// networkDiffers reports whether a property set in the file differs from the
// existing network. It is a heuristic, so it warns only.
func networkDiffers(e object, n existingNetwork) bool {
	if driver := unescape(text(e["driver"])); driver != "" && driver != n.Driver {
		return true
	}
	for key, have := range map[string]bool{"internal": n.Internal, "attachable": n.Attachable, "enable_ipv6": n.EnableIPv6} {
		if v, ok := e[key].(bool); ok && v != have {
			return true
		}
	}
	if v, ok := e["enable_ipv4"].(bool); ok && n.EnableIPv4 != nil && v != *n.EnableIPv4 {
		return true
	}
	for k, v := range modelOptions(e) {
		if n.Options[k] != v {
			return true
		}
	}
	for k, v := range obj(e["labels"]) {
		if n.Labels[k] != unescape(scalarText(v)) {
			return true
		}
	}
	ipam := obj(e["ipam"])
	if driver := unescape(text(ipam["driver"])); driver != "" && driver != n.IPAM.Driver {
		return true
	}
	for _, c := range list(ipam["config"]) {
		pool := obj(c)
		subnet, gateway, ipRange := unescape(text(pool["subnet"])), unescape(text(pool["gateway"])), unescape(text(pool["ip_range"]))
		found := false
		for _, have := range n.IPAM.Config {
			found = found || (subnet == "" || subnet == have.Subnet) && (gateway == "" || gateway == have.Gateway) &&
				(ipRange == "" || ipRange == have.IPRange)
		}
		if !found {
			return true
		}
	}
	return false
}

// volumeDiffers reports whether an existing project volume does not match the
// file; Compose does not apply the change.
func volumeDiffers(e object, v dockeredit.VolumeInfo) bool {
	driver := unescape(text(e["driver"]))
	if driver == "" {
		driver = "local"
	}
	if driver != v.Driver || !maps.Equal(modelOptions(e), v.Options) {
		return true
	}
	for k, val := range obj(e["labels"]) {
		if v.Labels[k] != unescape(scalarText(val)) {
			return true
		}
	}
	return false
}

// resourceWarnings compares the networks and volumes of the model with those
// that exist (spec §6).
func (d *dockerState) resourceWarnings(name string, m *model, w *warningList, own []dockeredit.StackContainer) {
	for _, key := range slices.Sorted(maps.Keys(m.networks)) {
		e := m.networks[key]
		if isTrue(e["external"]) {
			continue
		}
		netName := unescape(text(e["name"]))
		driver, opts := unescape(text(e["driver"])), modelOptions(e)
		value := object{"name": netName, "driver": driver, "options": opts}
		if remoteNetworkDrivers[driver] || len(opts) > 0 {
			w.add(WarnNetworkDriver, LevelNormal, "", key, value, nil)
		}
		n, ok := d.networks[netName]
		if !ok {
			continue
		}
		if n.Labels[labelProject] != name {
			w.add(WarnForeignResource, LevelNormal, "", "networks."+key, value, nil)
		}
		if networkDiffers(e, n) {
			foreign := []string{}
			for id, c := range n.Containers {
				if !slices.ContainsFunc(own, func(o dockeredit.StackContainer) bool { return o.ID == id }) {
					foreign = append(foreign, c.Name)
				}
			}
			slices.Sort(foreign)
			w.add(WarnNetworkDiverged, LevelHigh, "", key,
				object{"name": netName, "options": e, "foreignContainers": foreign},
				object{"name": netName, "foreignContainers": foreign})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.volumes)) {
		e := m.volumes[key]
		volName := unescape(text(e["name"]))
		v, ok := d.volumes[volName]
		if !ok || isTrue(e["external"]) {
			continue
		}
		value := object{"name": volName, "driver": unescape(text(e["driver"])), "options": modelOptions(e)}
		shown := object{"name": volName, "driver": value["driver"], "options": maskOptions(modelOptions(e))}
		if v.Labels[labelProject] != name {
			w.add(WarnForeignResource, LevelNormal, "", "volumes."+key, value, shown)
		}
		if volumeDiffers(e, v) {
			w.add(WarnVolumeDiverged, LevelNormal, "", key, value, shown)
		}
	}
}

// orphans are services with own containers that the model no longer has.
func orphans(m *model, own []dockeredit.StackContainer) []string {
	out := []string{}
	for _, c := range own {
		service := c.Labels[labelService]
		if _, ok := m.services[service]; !ok && service != "" && !slices.Contains(out, service) {
			out = append(out, service)
		}
	}
	slices.Sort(out)
	return out
}

// writeMount is a host path a container can write to.
type writeMount struct{ container, source string }

// writeMounts lists the writable mounts of every container, also stopped ones
// and also volumes with a device (A-2).
func (s *Service) writeMounts(ctx context.Context, d *dockerState) ([]writeMount, error) {
	var out []writeMount
	devices := map[string]string{}
	for _, c := range d.all {
		for _, m := range c.Mounts {
			if !m.RW {
				continue
			}
			name := containerName(c.Names)
			if m.Source != "" {
				out = append(out, writeMount{name, m.Source})
			}
			if m.Type != "volume" || m.Name == "" || !reResourceName.MatchString(m.Name) {
				continue
			}
			device, known := devices[m.Name]
			if !known {
				if len(devices) >= maxInspectedMount {
					return nil, dockerError(errors.New("too many volumes"))
				}
				v, err := s.volume(ctx, m.Name)
				if err != nil {
					return nil, dockerError(err)
				}
				if v != nil {
					device, _ = bindDevice(v.Driver, v.Options)
				}
				devices[m.Name] = device
			}
			if device != "" {
				out = append(out, writeMount{name, device})
			}
		}
	}
	return out, nil
}

// inspected is the part of a container inspect the takeover shows; env and
// labels are never read.
type inspected struct {
	Name   string `json:"Name"`
	Config struct {
		Image string `json:"Image"`
	} `json:"Config"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]json.RawMessage `json:"Networks"`
	} `json:"NetworkSettings"`
	HostConfig struct {
		PortBindings map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
	} `json:"HostConfig"`
}

func portText(ip, published, target, protocol string) string {
	out := target + "/" + protocol
	if published != "" {
		out = published + ":" + out
	}
	if ip != "" {
		out = ip + ":" + out
	}
	return out
}

func newSide() TakeoverSide {
	return TakeoverSide{Mounts: []TakeoverMount{}, Networks: []string{}, Ports: []string{}}
}

// sortSide brings the lists of a side into a fixed order.
func sortSide(s *TakeoverSide) {
	slices.SortFunc(s.Mounts, func(a, b TakeoverMount) int { return strings.Compare(a.Target, b.Target) })
	s.Mounts = slices.Compact(s.Mounts)
	slices.Sort(s.Networks)
	s.Networks = slices.Compact(s.Networks)
	slices.Sort(s.Ports)
	s.Ports = slices.Compact(s.Ports)
}

// takeover describes what replacing the foreign containers changes (§10).
func (s *Service) takeover(ctx context.Context, name string, m *model, d *dockerState,
	foreign []dockeredit.StackContainer) (*Takeover, error) {
	out := &Takeover{OriginDirs: []string{}, Services: []TakeoverService{}, Remaining: []string{},
		EmptyVolumes: []string{}, ForeignVolumes: []string{}}
	services := map[string]*TakeoverService{}
	entry := func(service string) *TakeoverService {
		e := services[service]
		if e == nil {
			e = &TakeoverService{Service: service, Replaced: []TakeoverContainer{}, Old: newSide(), New: newSide()}
			services[service] = e
		}
		return e
	}
	if len(foreign) > maxTakeoverShown {
		return nil, fail(CodeConflict, "", errors.New("too many foreign containers"))
	}
	for _, c := range foreign {
		if !reContainerID.MatchString(c.ID) {
			return nil, dockerError(errors.New("container list: invalid id"))
		}
		if dir := c.Labels[labelWorkingDir]; printablePath(dir) && !slices.Contains(out.OriginDirs, dir) {
			out.OriginDirs = append(out.OriginDirs, dir)
		}
		service := c.Labels[labelService]
		if _, ok := m.services[service]; !ok {
			if service != "" && !slices.Contains(out.Remaining, service) {
				out.Remaining = append(out.Remaining, service)
			}
			continue
		}
		raw, err := s.engine.ContainerInspect(ctx, c.ID, false)
		if err != nil {
			return nil, dockerError(err)
		}
		var in inspected
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, dockerError(errors.New("container inspect not readable"))
		}
		e := entry(service)
		e.Replaced = append(e.Replaced, TakeoverContainer{ID: c.ID, Name: strings.TrimPrefix(in.Name, "/")})
		e.Old.Image = in.Config.Image
		for _, mount := range in.Mounts {
			source := mount.Source
			if mount.Type == "volume" {
				source = mount.Name
			}
			e.Old.Mounts = append(e.Old.Mounts, TakeoverMount{mount.Type, source, mount.Destination})
		}
		e.Old.Networks = append(e.Old.Networks, slices.Collect(maps.Keys(in.NetworkSettings.Networks))...)
		for port, bindings := range in.HostConfig.PortBindings {
			target, protocol, _ := strings.Cut(port, "/")
			for _, b := range bindings {
				e.Old.Ports = append(e.Old.Ports, portText(b.HostIP, b.HostPort, target, protocol))
			}
		}
	}
	for _, service := range slices.Sorted(maps.Keys(services)) {
		e := services[service]
		spec := m.services[service]
		e.NewName = unescape(text(spec["container_name"]))
		if e.NewName == "" {
			e.NewName = name + "-" + service + "-1"
		}
		e.New.Image = unescape(text(spec["image"]))
		for _, v := range list(spec["volumes"]) {
			mount := obj(v)
			source := unescape(text(mount["source"]))
			if text(mount["type"]) == "volume" && m.volumes[source] != nil {
				source = unescape(text(m.volumes[source]["name"]))
			}
			e.New.Mounts = append(e.New.Mounts, TakeoverMount{text(mount["type"]), source, unescape(text(mount["target"]))})
		}
		for key := range obj(spec["networks"]) {
			if n := m.networks[key]; n != nil {
				e.New.Networks = append(e.New.Networks, unescape(text(n["name"])))
			}
		}
		for _, p := range list(spec["ports"]) {
			port := obj(p)
			protocol := text(port["protocol"])
			if protocol == "" {
				protocol = "tcp"
			}
			e.New.Ports = append(e.New.Ports, portText(text(port["host_ip"]), scalarText(port["published"]),
				scalarText(port["target"]), protocol))
		}
		sortSide(&e.Old)
		sortSide(&e.New)
		out.Services = append(out.Services, *e)
	}
	for _, key := range slices.Sorted(maps.Keys(m.volumes)) {
		volName := unescape(text(m.volumes[key]["name"]))
		v, ok := d.volumes[volName]
		switch {
		case !ok:
			out.EmptyVolumes = append(out.EmptyVolumes, volName)
		case v.Labels[labelProject] == "":
			out.ForeignVolumes = append(out.ForeignVolumes, volName)
		}
	}
	slices.Sort(out.OriginDirs)
	slices.Sort(out.Remaining)
	return out, nil
}
