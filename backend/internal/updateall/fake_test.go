package updateall

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

var (
	grantA = sha256.Sum256([]byte("a"))
	grantB = sha256.Sum256([]byte("b"))
)

// fake is the whole helper a run sees. Its maps are keyed by container name
// (also the container ID) or stack name.
type fake struct {
	mu  sync.Mutex
	log []string // changing calls and pulls, in order

	list   updatecheck.List
	paused map[string]string

	// containers
	warnings map[string][]string
	outcome  map[string]string // of the update job; default applied
	planErr  map[string]error
	stopped  map[string]bool // the preview says it would not be started
	dead     bool            // the daemon does not answer

	// pulls, keyed by the repository of the reference
	pullErr  map[string][]error // consumed one per attempt, the last one stays
	pullCode map[string]string  // end code of the job

	// stacks
	results  map[string]compose.CheckResult
	checkErr map[string]error
	jobs     map[string]compose.JobStatus
	deploy   map[string]error
	planned  map[*compose.PlannedRun]string

	objects map[string]dockeredit.PlannedObjects
	shared  map[string]dockeredit.SharedTag

	// onRun is called while a unit is changed, onPlan during a preview.
	onRun  func(name string)
	onPlan func()

	authorized bool
	locked     bool
	events     []AuditEvent
	cancelled  []string // pull jobs cancelled
}

func newFake() *fake {
	return &fake{
		list:   updatecheck.List{Enabled: true},
		paused: map[string]string{}, warnings: map[string][]string{}, outcome: map[string]string{},
		planErr: map[string]error{}, stopped: map[string]bool{}, pullErr: map[string][]error{},
		pullCode: map[string]string{}, results: map[string]compose.CheckResult{}, checkErr: map[string]error{},
		jobs: map[string]compose.JobStatus{}, deploy: map[string]error{}, authorized: true,
		planned: map[*compose.PlannedRun]string{},
		objects: map[string]dockeredit.PlannedObjects{}, shared: map[string]dockeredit.SharedTag{},
	}
}

func (f *fake) service() *Service {
	return &Service{
		Updates: f, Containers: f, Pulls: f, Stacks: f,
		Lock: func() (func(), bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.locked {
				return nil, false
			}
			f.locked = true
			return func() { f.mu.Lock(); f.locked = false; f.mu.Unlock() }, true
		},
		Authorize: func(string) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.authorized
		},
		Audit: func(ev AuditEvent) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.events = append(f.events, ev)
		},
		ComposeAuditSync: func(compose.AuditEvent) error { return nil },
	}
}

// single adds a managed container with an update.
func (f *fake) single(names ...string) {
	for _, n := range names {
		f.list.Containers = append(f.list.Containers, updatecheck.Container{
			ID: n, Name: n, Managed: true, Status: updatecheck.StatusUpdateAvailable,
			Ref: "example.org/" + n + ":latest", RemoteDigest: "sha256:" + strings.Repeat("a", 64),
		})
	}
}

// service adds a container of a registered Compose stack.
func (f *fake) member(stack, service, registry string) {
	f.list.Containers = append(f.list.Containers, updatecheck.Container{
		ID: stack + "-" + service, Name: stack + "-" + service, Stack: stack, Service: service, Compose: true,
		Managed: true, Status: updatecheck.StatusUpdateAvailable, Ref: registry + "/" + service + ":latest",
	})
}

func (f *fake) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, s)
}

func (f *fake) calls(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, l := range f.log {
		if rest, ok := strings.CutPrefix(l, prefix+" "); ok {
			out = append(out, rest)
		}
	}
	return out
}

func (f *fake) List(context.Context) (*updatecheck.List, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.list
	out.Containers = slices.Clone(f.list.Containers)
	return &out, nil
}

func (f *fake) UpdateCandidate(_ context.Context, id string) (dockeredit.UpdateCandidate, error) {
	return dockeredit.UpdateCandidate{Enabled: true, Status: dockeredit.UpdateStatusAvailable,
		Canonical: "example.org/" + id + ":latest"}, nil
}

func (f *fake) RegistryPause(domain string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused[domain]
}

func (f *fake) PlanUpdate(_ context.Context, _, id string, _ *dockeredit.UpdatePreviewRequest) (*dockeredit.PlannedUpdate, *dockeredit.AuditEvent, error) {
	if f.onPlan != nil {
		f.onPlan()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ev := &dockeredit.AuditEvent{ContainerID: id}
	if err := f.planErr[id]; err != nil {
		return nil, ev, err
	}
	res := &dockeredit.UpdatePreviewResult{Warnings: slices.Clone(f.warnings[id])}
	res.Impact.WillStart = !f.stopped[id]
	res.Update.Ref = "example.org/" + id + ":latest"
	res.Update.SharedTag = f.shared[id]
	return &dockeredit.PlannedUpdate{Preview: res, Objects: f.objects[id]}, ev, nil
}

func (f *fake) StartUpdate(_ context.Context, _ string, p *dockeredit.PlannedUpdate,
	_ []string) (func() (*dockeredit.JobStatus, error), *dockeredit.AuditEvent, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(p.Preview.Update.Ref, "example.org/"), ":latest")
	return func() (*dockeredit.JobStatus, error) {
		f.run(name)
		f.mu.Lock()
		defer f.mu.Unlock()
		out := f.outcome[name]
		if out == "" {
			out = dockeredit.OutcomeApplied
		}
		return &dockeredit.JobStatus{Outcome: &out}, nil
	}, &dockeredit.AuditEvent{JobID: "job-" + name}, nil
}

func (f *fake) run(name string) {
	f.record("update " + name)
	if f.onRun != nil {
		f.onRun(name)
	}
}

func (f *fake) DockerAlive(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dead {
		return errors.New("no daemon")
	}
	return nil
}

func (f *fake) PullForRun(_ context.Context, _, ref string) (*imagepull.Started, bool, error) {
	repo, _, _ := strings.Cut(strings.TrimPrefix(ref, "example.org/"), "@")
	f.record("pull " + repo)
	f.mu.Lock()
	defer f.mu.Unlock()
	if errs := f.pullErr[repo]; len(errs) > 0 {
		if len(errs) > 1 {
			f.pullErr[repo] = errs[1:]
		}
		if errs[0] != nil {
			return nil, false, errs[0]
		}
	}
	return &imagepull.Started{JobID: repo}, true, nil
}

// pullHang keeps a pull running until the run is cancelled.
const pullHang = "hang"

func (f *fake) Await(ctx context.Context, _, jobID string) (*imagepull.Status, error) {
	f.mu.Lock()
	code := f.pullCode[jobID]
	f.mu.Unlock()
	switch code {
	case pullHang:
		<-ctx.Done()
		return nil, ctx.Err()
	case "":
		out := imagepull.OutcomePulled
		return &imagepull.Status{Outcome: &out}, nil
	}
	return &imagepull.Status{Code: code}, nil
}

func (f *fake) Cancel(_, jobID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, jobID)
	return nil
}

func (f *fake) CheckRun(_ context.Context, _, name string, services []string, _ *compose.AuditEvent) (*compose.PlannedRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.checkErr[name]; err != nil {
		return nil, err
	}
	res, ok := f.results[name]
	if !ok {
		res = compose.CheckResult{Selection: &compose.Selection{Selected: services}}
	}
	p := &compose.PlannedRun{Result: res}
	f.planned[p] = name
	return p, nil
}

func (f *fake) DeployRun(_ context.Context, prev *compose.PlannedRun, _ *compose.AuditEvent,
	_ func(compose.AuditEvent) error, started func(string)) (compose.JobStatus, error) {
	f.mu.Lock()
	name := f.planned[prev]
	err := f.deploy[name]
	st, ok := f.jobs[name]
	f.mu.Unlock()
	if err != nil {
		return compose.JobStatus{}, err
	}
	started("job-" + name)
	f.run(name)
	if !ok {
		st.Outcome = compose.JobApplied
	}
	return st, nil
}

// states renders the units as name=outcome/reason.
func states(st *Status) []string {
	var out []string
	for _, u := range st.Units {
		out = append(out, u.Name+"="+u.Outcome+"/"+u.Reason)
	}
	return out
}

func wantList(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}
