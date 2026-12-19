package dockeredit

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Write side of fakeEngine: every call is recorded; failN injects errors.

func (e *fakeEngine) hit(op, call string) error {
	e.calls = append(e.calls, call)
	if e.down {
		return ErrEngine
	}
	if n := e.failN[op]; n > 0 {
		e.failN[op] = n - 1
		return fmt.Errorf("%w: injected %s failure", ErrEngine, op)
	}
	return nil
}

func (e *fakeEngine) doc(id string) (map[string]any, error) {
	b, ok := e.containers[id]
	if !ok {
		return nil, ErrNotFound
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for _, k := range []string{"State", "Config", "HostConfig"} {
		if _, ok := m[k].(map[string]any); !ok {
			m[k] = map[string]any{}
		}
	}
	return m, nil
}

// lookup resolves a reference like dockerd: as stored, or by its canonical
// form ("nginx" and "docker.io/library/nginx:latest" are one tag). e.mu is
// held.
func (e *fakeEngine) lookup(ref string) ([]byte, bool) {
	if b, ok := e.images[ref]; ok {
		return b, true
	}
	full := ref
	if i := strings.LastIndexByte(full, '/'); !strings.Contains(full[i+1:], ":") && !strings.Contains(full, "@") {
		full += ":latest"
	}
	p, code := ParsePullRef(full)
	if code != "" {
		return nil, false
	}
	b, ok := e.images[p.Canonical]
	return b, ok
}

func (e *fakeEngine) ImageTag(_ context.Context, imageID, ref string) error {
	e.mu.Lock()
	hook := e.onTag
	e.mu.Unlock()
	if hook != nil {
		if err := hook(imageID, ref); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("tag", "tag "+imageID+" "+ref); err != nil {
		return err
	}
	raw, ok := e.images[imageID]
	if !ok {
		return ErrNotFound
	}
	e.images[ref] = raw
	return nil
}

func (e *fakeEngine) put(id string, m map[string]any) {
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	e.containers[id] = b
}

func (e *fakeEngine) nameTaken(name, except string) bool {
	for id := range e.containers {
		m, _ := e.doc(id)
		if id != except && m["Name"] == "/"+name {
			return true
		}
	}
	return false
}

func (e *fakeEngine) ContainersByJob(_ context.Context, jobID string) ([]ContainerSummary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.down {
		return nil, ErrEngine
	}
	var out []ContainerSummary
	for _, id := range slices.Sorted(maps.Keys(e.containers)) {
		m, _ := e.doc(id)
		labels, _ := m["Config"].(map[string]any)["Labels"].(map[string]any)
		if labels[JobLabel] == jobID {
			out = append(out, ContainerSummary{ID: id})
		}
	}
	return out, nil
}

func (e *fakeEngine) ContainerSetRestart(_ context.Context, id string, p DockerRestartPolicy) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("update", "update "+id+" "+p.Name); err != nil {
		return err
	}
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	m["HostConfig"].(map[string]any)["RestartPolicy"] = map[string]any{"Name": p.Name, "MaximumRetryCount": p.MaximumRetryCount}
	e.put(id, m)
	return nil
}

func (e *fakeEngine) ContainerStop(_ context.Context, id string, t int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("stop", fmt.Sprintf("stop %s t=%d", id, t)); err != nil {
		return err
	}
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	st := m["State"].(map[string]any)
	st["Running"], st["Status"], st["Pid"] = false, "exited", 0
	e.put(id, m)
	return nil
}

func (e *fakeEngine) ContainerRename(_ context.Context, id, name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("rename", "rename "+id+" "+name); err != nil {
		return err
	}
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	if e.nameTaken(name, id) {
		return fmt.Errorf("%w: name conflict", ErrEngine)
	}
	m["Name"] = "/" + name
	e.put(id, m)
	return nil
}

func (e *fakeEngine) ContainerCreate(_ context.Context, name string, body []byte) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("create", "create "+name); err != nil {
		return "", err
	}
	if e.nameTaken(name, "") {
		return "", fmt.Errorf("%w: %w: name conflict", ErrConflict, ErrEngine)
	}
	var b CreateBody
	if err := json.Unmarshal(body, &b); err != nil {
		return "", err
	}
	e.created++
	id := fmt.Sprintf("%064x", 0xc0ffee00+e.created)
	// Docker resolves the reference at create time (M-4).
	imageID := ""
	if raw, ok := e.lookup(b.Image); ok {
		if img, err := ParseImage(raw); err == nil {
			imageID = img.ID
		}
	}
	if e.createImage != "" {
		imageID = e.createImage
	}
	e.put(id, map[string]any{
		"Id": id, "Name": "/" + name, "RestartCount": 0, "Image": imageID,
		"State":      map[string]any{"Status": "created", "Running": false, "Pid": 0, "StartedAt": "0001-01-01T00:00:00Z"},
		"Config":     map[string]any{"Labels": b.Labels, "Image": b.Image},
		"HostConfig": map[string]any{"RestartPolicy": b.HostConfig.RestartPolicy},
	})
	return id, nil
}

func (e *fakeEngine) ContainerStart(ctx context.Context, id string) error {
	if e.onStart != nil {
		e.onStart(ctx)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.startCtxErr = ctx.Err()
	if err := e.hit("start", "start "+id); err != nil {
		return err
	}
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	st := m["State"].(map[string]any)
	if (id != jfID && e.startExit) || e.exitAll {
		st["Running"], st["Status"], st["ExitCode"] = false, "exited", 1
	} else {
		st["Running"], st["Status"], st["Pid"], st["StartedAt"] = true, "running", 5000+e.created, "2026-11-27T10:00:00Z"
	}
	e.put(id, m)
	return e.startErr
}

// ContainerRestart records the call and leaves the container running
// with a new PID (or exited with exitAll).
func (e *fakeEngine) ContainerRestart(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("restart", "restart "+id); err != nil {
		return err
	}
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	st := m["State"].(map[string]any)
	if e.exitAll {
		st["Running"], st["Status"], st["ExitCode"] = false, "exited", 1
	} else {
		st["Running"], st["Status"], st["Pid"], st["StartedAt"] = true, "running", 7000, "2026-11-28T10:00:00Z"
	}
	e.put(id, m)
	return nil
}

func (e *fakeEngine) ContainerRemove(_ context.Context, id string, force bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("remove", fmt.Sprintf("remove %s force=%v", id, force)); err != nil {
		return err
	}
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	if m["State"].(map[string]any)["Running"] == true && !force {
		return fmt.Errorf("%w: container running", ErrEngine)
	}
	delete(e.containers, id)
	return nil
}

// ContainerRemoveKeepVolumes records the request line of removeCall and
// removes a container that is not running (Docker answers 409 otherwise).
func (e *fakeEngine) ContainerRemoveKeepVolumes(ctx context.Context, id string) error {
	e.mu.Lock()
	hook := e.onRemove
	e.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, id); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	line, err := RemoveCallLine(id)
	if err != nil {
		return err
	}
	e.rawRemoves = append(e.rawRemoves, line)
	if err := e.hit("remove-keep", line); err != nil {
		return err
	}
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	if m["State"].(map[string]any)["Running"] == true {
		return fmt.Errorf("%w: %w: container running", ErrConflict, ErrEngine)
	}
	delete(e.containers, id)
	return nil
}

// view returns a decoded live state of id (nil when gone).
func (e *fakeEngine) view(id string) *liveState {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.containers[id]
	if !ok {
		return nil
	}
	var st liveState
	if err := json.Unmarshal(b, &st); err != nil {
		panic(err)
	}
	return &st
}

// byName returns the ID of the container named name ("" when none).
func (e *fakeEngine) byName(name string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id := range e.containers {
		m, _ := e.doc(id)
		if m["Name"] == "/"+name {
			return id
		}
	}
	return ""
}

func (e *fakeEngine) callLog() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.calls)
}

func (e *fakeEngine) setFail(op string, n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failN == nil {
		e.failN = map[string]int{}
	}
	e.failN[op] = n
}
