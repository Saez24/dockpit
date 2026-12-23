package compose

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The update of single services of a deployed stack (registry spec §6.3).
// Compose with --no-deps replaces only the named services and still reports
// success while others lose their network or end (UR-V-5). So dependents are
// selected with them, and what cannot work is refused before anything runs.

// namespaceKeys join the namespace of another container.
var namespaceKeys = []string{"network_mode", "ipc", "pid"}

// reference is one use of another service or container by a service.
type reference struct {
	key string
	// Exactly one of service and container is set.
	service, container string
}

// references returns what a service takes from others: namespaces and volumes.
func references(service object) []reference {
	var out []reference
	for _, key := range namespaceKeys {
		v := unescape(text(service[key]))
		if name, ok := strings.CutPrefix(v, "service:"); ok {
			out = append(out, reference{key: key, service: name})
		} else if name, ok := strings.CutPrefix(v, "container:"); ok {
			out = append(out, reference{key: key, container: strings.TrimPrefix(name, "/")})
		}
	}
	for _, v := range list(service["volumes_from"]) {
		from := unescape(text(v))
		if name, ok := strings.CutPrefix(from, "container:"); ok {
			name, _, _ = strings.Cut(name, ":")
			out = append(out, reference{key: "volumes_from", container: strings.TrimPrefix(name, "/")})
			continue
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(from, "service:"), ":")
		out = append(out, reference{key: "volumes_from", service: name})
	}
	return out
}

// dependsOn reports whether the service has to follow a change of one of
// chosen: it takes something from it, or depends on it with restart: true.
func dependsOn(service object, chosen map[string]bool) bool {
	for name, v := range obj(service["depends_on"]) {
		if chosen[name] && isTrue(obj(v)["restart"]) {
			return true
		}
	}
	return slices.ContainsFunc(references(service), func(r reference) bool { return chosen[r.service] })
}

// expand returns the services that have to be updated with selected, sorted
// and without selected (UR-10).
func expand(m *model, selected []string) []string {
	chosen := map[string]bool{}
	for _, name := range selected {
		chosen[name] = true
	}
	added := []string{}
	for more := true; more; {
		more = false
		for _, name := range slices.Sorted(maps.Keys(m.services)) {
			if !chosen[name] && dependsOn(m.services[name], chosen) {
				chosen[name], more = true, true
				added = append(added, name)
			}
		}
	}
	slices.Sort(added)
	return added
}

// restrict returns the model with the services of names only; the rest is
// shared.
func (m *model) restrict(names []string) *model {
	out := *m
	out.services = map[string]object{}
	for _, name := range names {
		if s, ok := m.services[name]; ok {
			out.services[name] = s
		}
	}
	return &out
}

// up reports whether a container runs in the sense of Docker, so that bringing
// it up is meant.
func up(state string) bool { return state == "running" || state == "restarting" || state == "paused" }

// selection judges the services a request names against the model and what
// runs. It returns nil after a finding.
func (d *dockerState) selection(stack string, m *model, selected []string, f *findings) *Selection {
	for _, name := range selected {
		if _, ok := m.services[name]; !ok {
			f.add(Finding{Code: FindServiceUnknown, Name: name})
		}
	}
	if len(f.list) > 0 {
		return nil
	}
	out := &Selection{Selected: slices.Clone(selected), Added: expand(m, selected), Stopped: []string{}}
	all := out.all()

	running, exists := map[string]bool{}, map[string]bool{}
	for _, c := range d.project {
		service := c.Labels[labelService]
		exists[service] = true
		running[service] = running[service] || up(c.State)
	}
	d.containerReferences(stack, m, all, f)
	// Compose replaces a running container even if it cannot start the new one:
	// its namespace and volume sources have to be there.
	for _, name := range all {
		if !running[name] {
			out.Stopped = append(out.Stopped, name)
			continue
		}
		for _, r := range references(m.services[name]) {
			if !d.available(r, exists) {
				f.add(Finding{Code: FindServiceDependency, Service: name, Key: r.key, Name: r.service + r.container})
			}
		}
	}
	if len(f.list) > 0 {
		return nil
	}
	return out
}

// available reports whether the source of r is there: running for a namespace,
// present for volumes.
func (d *dockerState) available(r reference, exists map[string]bool) bool {
	namespace := r.key != "volumes_from"
	if r.container != "" {
		return slices.ContainsFunc(d.all, func(c dockeredit.ContainerSummary) bool {
			return isContainer(r.container, c.ID, c.Names) && (!namespace || c.State == "running")
		})
	}
	if !namespace {
		return exists[r.service]
	}
	return slices.ContainsFunc(d.project, func(c dockeredit.StackContainer) bool {
		return c.Labels[labelService] == r.service && c.State == "running"
	})
}

// minShortID is the shortest prefix of an ID taken as a reference.
const minShortID = 12

// isContainer reports whether ref names the container by name or ID.
func isContainer(ref, id string, names []string) bool {
	return len(ref) >= minShortID && strings.HasPrefix(id, ref) ||
		slices.ContainsFunc(names, func(n string) bool { return strings.TrimPrefix(n, "/") == ref })
}

// containerReferences refuses an update of a service that any service of the
// stack refers to by container: Compose does not follow such a reference, the
// referring one would keep the removed container.
func (d *dockerState) containerReferences(stack string, m *model, all []string, f *findings) {
	targets := func(ref, service string) bool {
		if name := unescape(text(m.services[service]["container_name"])); name != "" && name == ref {
			return true
		}
		// The names Compose gives, also of replicas that do not exist yet.
		if n, ok := strings.CutPrefix(ref, stack+"-"+service+"-"); ok && reReplica.MatchString(n) {
			return true
		}
		return slices.ContainsFunc(d.project, func(c dockeredit.StackContainer) bool {
			return c.Labels[labelService] == service && slices.ContainsFunc(d.all, func(s dockeredit.ContainerSummary) bool {
				return s.ID == c.ID && isContainer(ref, s.ID, s.Names)
			})
		})
	}
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		for _, r := range references(m.services[name]) {
			if r.container != "" && slices.ContainsFunc(all, func(s string) bool { return targets(r.container, s) }) {
				f.add(Finding{Code: FindServiceContainerRef, Service: name, Key: r.key, Name: r.container})
			}
		}
	}
}

var reReplica = regexp.MustCompile(`^[0-9]{1,4}$`)

// changedSecrets names, per service of names, the secrets and configs whose
// content differs from the deployed one.
func changedSecrets(m *model, names []string, last, now []deployedSecret) map[string][]string {
	out := map[string][]string{}
	for _, name := range names {
		for _, section := range []string{"secrets", "configs"} {
			for _, v := range list(m.services[name][section]) {
				source := text(obj(v)["source"])
				if source == "" {
					source = text(v)
				}
				key := section + "/" + source
				i := slices.IndexFunc(now, func(s deployedSecret) bool { return s.Name == key })
				if i >= 0 && !slices.Contains(last, now[i]) && !slices.Contains(out[name], key) {
					out[name] = append(out[name], key)
				}
			}
		}
		slices.Sort(out[name])
	}
	return out
}

// keepState makes a service update leave the record as it is apart from the
// images of its services, and notes what ran before it.
func (a *assessment) keepState(prev *previousState, d *dockerState) {
	record := *prev.record
	record.Services = slices.Clone(record.Services)
	a.record, a.stored = record, prev.model
	a.running, a.before = map[string]int{}, map[string]bool{}
	for _, c := range d.project {
		a.before[c.ID] = true
		if stays(c.State) {
			a.running[c.Labels[labelService]]++
		}
	}
}

// stays reports whether a container counts for "what ran must still run"; one
// that was restarting did not run.
func stays(state string) bool { return state == "running" || state == "paused" }

// stopped reports whether a service update creates service without starting it.
func (a *assessment) stopped(service string) bool {
	return a.result.Selection != nil && slices.Contains(a.result.Selection.Stopped, service)
}

// judgeStopped is the success of a stopped service: a container of its image
// that was not started.
func judgeStopped(c containerState, current bool) judged {
	state := ServiceExited
	switch c.State.Status {
	case "created":
		state = ServiceCreated
	case "running":
		return judged{state: ServiceRunning, terminal: true}
	case "exited":
	default:
		return judged{state: ServiceUnknown, terminal: true}
	}
	return judged{state: state, ok: current, terminal: !current}
}

// lost returns the services of which fewer containers run than before a service
// update, also services it did not name.
func (a *assessment) lost(stack string, all []dockeredit.StackContainer) []ServiceStatus {
	now := map[string]int{}
	for _, c := range all {
		if c.Labels[labelProject] == stack && !oneoff(c) && stays(c.State) {
			now[c.Labels[labelService]]++
		}
	}
	var out []ServiceStatus
	for _, name := range slices.Sorted(maps.Keys(a.running)) {
		if now[name] < a.running[name] {
			out = append(out, ServiceStatus{Name: clipText(name), State: ServiceExited, Expected: a.running[name],
				Containers: now[name]})
		}
	}
	return out
}
