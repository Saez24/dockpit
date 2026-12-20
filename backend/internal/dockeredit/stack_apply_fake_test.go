package dockeredit

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// fakeApplyEngine derives the label lists from the containers, networks and
// volumes it holds, so apply, rollback and recovery see their own effects.
type fakeApplyEngine struct {
	*fakeStackEngine
	nets map[string]*StackNetworkInfo // by name
	vols map[string]*VolumeInfo
	seq  int
	// assign are the subnets Docker hands out to networks created without
	// IPAM, in order; afterwards 10.99.<n>.0/24.
	assign []string
	// unhealthy services report health "starting" forever after start.
	unhealthy map[string]bool
	// healthy services report health "healthy" after start.
	healthy map[string]bool
	// onNetCreated may change a network Docker just created (D4-4).
	onNetCreated func(n *StackNetworkInfo)
}

func newFakeApplyEngine(base *fakeStackEngine) *fakeApplyEngine {
	return &fakeApplyEngine{fakeStackEngine: base, nets: map[string]*StackNetworkInfo{}, vols: map[string]*VolumeInfo{},
		unhealthy: map[string]bool{}, healthy: map[string]bool{}}
}

func matchesAll(labels map[string]string, filters []string) bool {
	for _, f := range filters {
		if !hasStackLabel(labels, f) {
			return false
		}
	}
	return true
}

func (e *fakeApplyEngine) ContainersByLabel(_ context.Context, filters ...string) ([]StackContainer, error) {
	e.listCalls.Add(1)
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []StackContainer
	for _, id := range slices.Sorted(maps.Keys(e.containers)) {
		var doc struct {
			Name   string
			Image  string
			State  struct{ Status string }
			Config struct{ Labels map[string]string }
		}
		if err := json.Unmarshal(e.containers[id], &doc); err != nil {
			return nil, err
		}
		if matchesAll(doc.Config.Labels, filters) {
			out = append(out, StackContainer{ID: id, Names: []string{doc.Name}, ImageID: doc.Image, State: doc.State.Status, Labels: doc.Config.Labels})
		}
	}
	return out, nil
}

func (e *fakeApplyEngine) NetworksByLabel(_ context.Context, filters ...string) ([]StackResource, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []StackResource{}
	for _, name := range slices.Sorted(maps.Keys(e.nets)) {
		n := e.nets[name]
		if matchesAll(n.Labels, filters) {
			out = append(out, StackResource{ID: n.ID, Name: n.Name, Labels: maps.Clone(n.Labels)})
		}
	}
	return out, nil
}

func (e *fakeApplyEngine) VolumesByLabel(_ context.Context, filters ...string) ([]StackResource, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []StackResource{}
	for _, name := range slices.Sorted(maps.Keys(e.vols)) {
		v := e.vols[name]
		if matchesAll(v.Labels, filters) {
			out = append(out, StackResource{ID: v.Name, Name: v.Name, Labels: maps.Clone(v.Labels)})
		}
	}
	return out, nil
}

func (e *fakeApplyEngine) NetworkList(context.Context) ([]StackNetworkInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := slices.Clone(e.networkList)
	for _, name := range slices.Sorted(maps.Keys(e.nets)) {
		n := *e.nets[name]
		n.Containers = nil
		out = append(out, n)
	}
	return out, nil
}

func (e *fakeApplyEngine) NetworkInspect(_ context.Context, ref string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, n := range e.nets {
		if n.Name == ref || n.ID == ref {
			return json.Marshal(n)
		}
	}
	return nil, ErrNotFound
}

func (e *fakeApplyEngine) VolumeInspect(_ context.Context, name string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if v, ok := e.vols[name]; ok {
		return json.Marshal(v)
	}
	return nil, ErrNotFound
}

func (e *fakeApplyEngine) NetworkCreate(_ context.Context, body *NetworkCreateBody) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("netcreate", "netcreate "+body.Name); err != nil {
		return "", err
	}
	if _, ok := e.nets[body.Name]; ok {
		return "", fmt.Errorf("%w: %w: network exists", ErrConflict, ErrEngine)
	}
	e.seq++
	n := &StackNetworkInfo{ID: fmt.Sprintf("%064x", 0xbeef00+e.seq), Name: body.Name, Driver: body.Driver, Scope: "local",
		Internal: body.Internal, EnableIPv6: body.EnableIPv6, Labels: maps.Clone(body.Labels)}
	n.IPAM.Driver = body.IPAM.Driver
	for _, p := range body.IPAM.Config {
		n.IPAM.Config = append(n.IPAM.Config, IPAMPool{Subnet: p.Subnet, Gateway: p.Gateway, IPRange: p.IPRange})
	}
	if len(n.IPAM.Config) == 0 {
		subnet := fmt.Sprintf("10.99.%d.0/24", e.seq)
		if len(e.assign) > 0 {
			subnet, e.assign = e.assign[0], e.assign[1:]
		}
		n.IPAM.Config = []IPAMPool{{Subnet: subnet}}
	}
	if e.onNetCreated != nil {
		e.onNetCreated(n)
	}
	e.nets[body.Name] = n
	return n.ID, nil
}

func (e *fakeApplyEngine) NetworkRemove(_ context.Context, id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("netremove", "netremove "+id); err != nil {
		return err
	}
	for name, n := range e.nets {
		if n.ID == id {
			delete(e.nets, name)
			return nil
		}
	}
	return ErrNotFound
}

func (e *fakeApplyEngine) VolumeCreate(_ context.Context, body *VolumeCreateBody) (*VolumeInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("volcreate", "volcreate "+body.Name); err != nil {
		return nil, err
	}
	if v, ok := e.vols[body.Name]; ok {
		c := *v
		return &c, nil
	}
	v := &VolumeInfo{Name: body.Name, Driver: body.Driver, Labels: maps.Clone(body.Labels)}
	e.vols[body.Name] = v
	c := *v
	return &c, nil
}

func (e *fakeApplyEngine) VolumeRemove(_ context.Context, name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hit("volremove", "volremove "+name); err != nil {
		return err
	}
	if _, ok := e.vols[name]; !ok {
		return ErrNotFound
	}
	delete(e.vols, name)
	return nil
}

// ContainerStart sets a health state for the services under test.
func (e *fakeApplyEngine) ContainerStart(ctx context.Context, id string) error {
	if err := e.fakeEngine.ContainerStart(ctx, id); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	m, err := e.doc(id)
	if err != nil {
		return err
	}
	labels, _ := m["Config"].(map[string]any)["Labels"].(map[string]any)
	service, _ := labels[composeServiceLabel].(string)
	switch {
	case e.unhealthy[service]:
		m["State"].(map[string]any)["Health"] = map[string]any{"Status": "starting"}
	case e.healthy[service]:
		m["State"].(map[string]any)["Health"] = map[string]any{"Status": "healthy"}
	}
	e.put(id, m)
	return nil
}

// byService returns the ID of the container carrying the service label.
func (e *fakeApplyEngine) byService(t *testing.T, service string) string {
	t.Helper()
	list, err := e.ContainersByLabel(t.Context(), composeServiceLabel+"="+service)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		return ""
	}
	return list[0].ID
}

// applyFixture is a stack "media" with db and app on the project network
// default and app on the project volume data.
type applyFixture struct {
	*stackPlanFixture
	ae     *fakeApplyEngine
	a      *auditLog
	parses atomic.Int32
	busy   bool // parse slots taken
}

func newApplyFixture(t *testing.T) *applyFixture {
	t.Helper()
	f := &applyFixture{stackPlanFixture: newStackPlanFixture(t), a: &auditLog{}}
	f.ae = newFakeApplyEngine(f.e)
	f.s.Engine, f.s.Audit = f.ae, f.a.add
	db := stackTestService("db", "jellyfin/jellyfin:10.10", "media_default")
	app := stackTestService("app", "jellyfin/jellyfin:10.10", "media_default")
	app.Spec.Mounts = []Mount{{Type: "volume", Source: "media_data", Target: "/data"}}
	app.DependsOn = map[string]string{"db": "service_started"}
	f.def.Services = map[string]StackService{"db": db, "app": app}
	f.def.Order = []string{"db", "app"}
	f.def.Volumes = map[string]StackVolume{"data": {Name: "media_data", Driver: "local"}}
	parse := f.s.StackParse
	f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
		f.parses.Add(1)
		return parse(ctx, raw, name)
	}
	f.s.StackAcquire = func(ctx context.Context) (func([]byte, string) (*StackDefinition, []StackFinding), func(), bool) {
		if f.busy {
			return nil, nil, false
		}
		return func(raw []byte, name string) (*StackDefinition, []StackFinding) {
			def, fs, _ := f.s.StackParse(ctx, raw, name)
			return def, fs
		}, func() {}, true
	}
	return f
}

// previewNonce previews the saved draft and returns the nonce.
func (f *applyFixture) previewNonce(t *testing.T) string {
	t.Helper()
	res, err := f.preview(t)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	return res.ConfirmNonce
}

func (f *applyFixture) apply(t *testing.T, nonce string) (string, *AuditEvent, error) {
	t.Helper()
	ev := &AuditEvent{Operation: "stack_apply_start", Kind: KindStack, Name: testStackName, User: f.user}
	id, err := f.s.ApplyStack(t.Context(), f.user, testGrant, testStackName, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: testStackName}, ev)
	return id, ev, err
}

// run previews, applies and waits for the job to end.
func (f *applyFixture) run(t *testing.T) (string, *StackJobStatus) {
	t.Helper()
	jobID, ev, err := f.apply(t, f.previewNonce(t))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if ev.JobID != jobID || ev.Outcome != "success" {
		t.Errorf("apply_start audit = %+v", ev)
	}
	f.s.Wait()
	st, err := f.s.StackJobStatus(f.user, jobID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	return jobID, st
}

// save stores a changed draft so the next preview sees a new revision.
func (f *applyFixture) save(t *testing.T, yaml string) {
	t.Helper()
	rev, _, err := f.s.SaveStack(t.Context(), "anna", testStackName, &StackSaveRequest{YAML: yaml, BaseRevision: f.rev})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	f.rev = rev
}

// restart opens a second service on the same state directory and engine,
// as after a helper restart.
func (f *applyFixture) restart(t *testing.T) *Service {
	t.Helper()
	s := &Service{
		Engine: f.s.Engine, Host: f.s.Host, Policy: f.s.Policy, Roots: f.s.Roots, Reserved: f.s.Reserved,
		StateDir: f.s.StateDir, Audit: f.a.add, Log: f.s.Log, StackParse: f.s.StackParse, StackAcquire: f.s.StackAcquire,
	}
	s.jobs.backoff = time.Millisecond
	if err := s.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.stacks.root.Close()
		_ = s.store().close()
	})
	return s
}

func (f *applyFixture) addHostRoute(prefix string) {
	f.h.records = append(f.h.records, stackHostPrefix{prefix: netip.MustParsePrefix(prefix), route: true})
}

// exit marks a container as exited with code 1.
func (e *fakeApplyEngine) exit(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, err := e.doc(id)
	if err != nil {
		return
	}
	st := m["State"].(map[string]any)
	st["Running"], st["Status"], st["ExitCode"] = false, "exited", 1
	e.put(id, m)
}

// byServiceNew returns the newest container of a service (highest ID).
func (e *fakeApplyEngine) byServiceNew(service string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	newest := ""
	for id, raw := range e.containers {
		var doc struct {
			Config struct{ Labels map[string]string }
		}
		if json.Unmarshal(raw, &doc) == nil && doc.Config.Labels[composeServiceLabel] == service && id > newest {
			newest = id
		}
	}
	return newest
}

func netipPrefix(s string) netip.Prefix { return netip.MustParsePrefix(s) }

// ContainerInspect honours the context like the HTTP engine, so time
// budgets can be tested with the fake clock.
func (e *fakeApplyEngine) ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e.fakeEngine.ContainerInspect(ctx, id, size)
}
