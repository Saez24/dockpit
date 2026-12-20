package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testStackName = "media"

const testStackYAML = "services:\n  app:\n    image: alpine:3.20\n"

type fakeStackEngine struct {
	*fakeEngine
	containersByLabel []StackContainer
	networksByLabel   []StackResource
	volumesByLabel    []StackResource
	networkList       []StackNetworkInfo
	listFailure       error
	listCalls         atomic.Int32
	listHook          func(context.Context)
}

func hasStackLabel(labels map[string]string, filter string) bool {
	key, value, exact := strings.Cut(filter, "=")
	actual, exists := labels[key]
	return exists && (!exact || actual == value)
}

func (e *fakeStackEngine) ContainersByLabel(ctx context.Context, filters ...string) ([]StackContainer, error) {
	e.listCalls.Add(1)
	if e.listHook != nil {
		e.listHook(ctx)
	}
	var result []StackContainer
	for _, row := range e.containersByLabel {
		if hasStackLabel(row.Labels, filters[0]) {
			result = append(result, row)
		}
	}
	return result, e.listFailure
}

func (e *fakeStackEngine) NetworksByLabel(_ context.Context, filters ...string) ([]StackResource, error) {
	return filterStackResources(e.networksByLabel, filters[0]), nil
}

func (e *fakeStackEngine) VolumesByLabel(_ context.Context, filters ...string) ([]StackResource, error) {
	return filterStackResources(e.volumesByLabel, filters[0]), nil
}

func (e *fakeStackEngine) NetworkList(context.Context) ([]StackNetworkInfo, error) {
	return slices.Clone(e.networkList), nil
}

func filterStackResources(resources []StackResource, filter string) []StackResource {
	result := make([]StackResource, 0, len(resources))
	for _, row := range resources {
		if hasStackLabel(row.Labels, filter) {
			result = append(result, row)
		}
	}
	return result
}

func newStackService(t *testing.T) (*Service, *fakeStackEngine) {
	t.Helper()
	service, engine, _ := newJobService(t, "")
	fake := &fakeStackEngine{fakeEngine: engine}
	service.Engine = fake
	t.Cleanup(func() {
		_ = service.stacks.root.Close()
		_ = service.store().close()
	})
	return service, fake
}

func saveTestStack(t *testing.T, s *Service, name string) string {
	t.Helper()
	rev, _, err := s.SaveStack(t.Context(), "anna", name, &StackSaveRequest{YAML: testStackYAML})
	if err != nil {
		t.Fatalf("save draft %s: %v", name, err)
	}
	return rev
}

func stackTestPath(s *Service, name, file string) string {
	return filepath.Join(s.StateDir, stackDirName, name, file)
}

func writeStackFixture(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ST-T-20 checks create, optimistic concurrency and stationary rejected writes.
func TestStackSaveRevision(t *testing.T) {
	s, _ := newStackService(t)
	first := saveTestStack(t, s, testStackName)
	if first != stackRevision([]byte(testStackYAML)) {
		t.Fatalf("revision = %q", first)
	}
	if mode := statStackMode(t, stackTestPath(s, testStackName, "")); mode.Perm() != 0o700 {
		t.Errorf("stack directory mode = %s", mode)
	}
	for _, file := range []string{stackDraftFile, stackMetadataFile} {
		if mode := statStackMode(t, stackTestPath(s, testStackName, file)); mode.Perm() != 0o600 {
			t.Errorf("%s mode = %s", file, mode)
		}
	}
	secondYAML := testStackYAML + "# edited\n"
	second, _, err := s.SaveStack(t.Context(), "anna", testStackName, &StackSaveRequest{YAML: secondYAML, BaseRevision: first})
	if err != nil || second == first {
		t.Fatalf("update = %q, %v", second, err)
	}
	for _, tt := range []struct{ base, want string }{
		{"", ErrCodeStackExists},
		{first, ErrCodeStackRevision},
	} {
		_, _, err := s.SaveStack(t.Context(), "alice", testStackName, &StackSaveRequest{YAML: testStackYAML, BaseRevision: tt.base})
		if errCode(err) != tt.want {
			t.Errorf("save with base %q = %v, want %s", tt.base, err, tt.want)
		}
	}
	result, err := s.GetStack(testStackName)
	if err != nil || result.State != "ok" || result.Draft.YAML != secondYAML || result.Draft.Revision != second ||
		result.Draft.SavedBy != "anna" || result.Deployed != nil || !result.DraftDiffersFromDeployed {
		t.Errorf("get = %+v, %v", result, err)
	}
}

func statStackMode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode()
}

// ST-T-21 ensures neither a directory nor draft symlink can resolve a target.
func TestStackStorageRejectsSymlinksAndUnknownMetadata(t *testing.T) {
	s, _ := newStackService(t)
	first := saveTestStack(t, s, testStackName)
	target := t.TempDir()
	writeStackFixture(t, filepath.Join(target, stackDraftFile), "DO NOT READ")
	if err := os.Symlink(target, stackTestPath(s, "redirect", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetStack("redirect"); errCode(err) != ErrCodeStackStorage {
		t.Errorf("get symlink dir = %v", err)
	}
	draftPath := stackTestPath(s, testStackName, stackDraftFile)
	if err := os.Remove(draftPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(target, stackDraftFile), draftPath); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetStack(testStackName); errCode(err) != ErrCodeStackStorage {
		t.Errorf("get symlink draft = %v", err)
	}
	if _, _, err := s.SaveStack(t.Context(), "anna", testStackName, &StackSaveRequest{YAML: testStackYAML, BaseRevision: first}); errCode(err) != ErrCodeStackStorage {
		t.Errorf("save symlink draft = %v", err)
	}
	if raw, _ := os.ReadFile(filepath.Join(target, stackDraftFile)); string(raw) != "DO NOT READ" {
		t.Errorf("symlink target changed")
	}
	if err := os.Remove(draftPath); err != nil {
		t.Fatal(err)
	}
	writeStackFixture(t, draftPath, testStackYAML)
	path := stackTestPath(s, testStackName, stackMetadataFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeStackFixture(t, path, strings.TrimSuffix(string(raw), "}")+`,"unknown":"ignored?"}`)
	details, err := s.GetStack(testStackName)
	if err != nil || details.State != "broken" || details.Draft == nil || details.Draft.YAML != testStackYAML {
		t.Errorf("get metadata with unknown field = %+v, %v", details, err)
	}
	inventory, err := s.ListStacks(t.Context())
	if err != nil || len(inventory.Stacks) != 1 || inventory.Stacks[0].State != "broken" {
		t.Errorf("list broken entries = %+v, %v", inventory, err)
	}
}

// ST-T-22 and SA-16 count directories even if they have no stack metadata.
func TestStackLimitCountsEveryDirectory(t *testing.T) {
	s, e := newStackService(t)
	for i := range maxStackCount {
		if err := os.Mkdir(stackTestPath(s, fmt.Sprintf("foreign.%d", i), ""), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := s.SaveStack(t.Context(), "anna", testStackName, &StackSaveRequest{YAML: testStackYAML})
	if errCode(err) != ErrCodeStackLimit || e.listCalls.Load() != 0 {
		t.Errorf("save 65th stack = %v, Docker calls = %d", err, e.listCalls.Load())
	}
}

// ST-T-23 covers every resource kind and an unavailable Engine.
func TestStackForeignNames(t *testing.T) {
	for _, tt := range []struct {
		name string
		set  func(*fakeStackEngine)
		want string
	}{
		{"container", func(e *fakeStackEngine) {
			e.containersByLabel = []StackContainer{{Labels: map[string]string{composeProjectLabel: testStackName}}}
		}, ErrCodeStackForeign},
		{"network", func(e *fakeStackEngine) {
			e.networksByLabel = []StackResource{{Labels: map[string]string{composeProjectLabel: testStackName}}}
		}, ErrCodeStackForeign},
		{"volume", func(e *fakeStackEngine) {
			e.volumesByLabel = []StackResource{{Labels: map[string]string{composeProjectLabel: testStackName}}}
		}, ErrCodeStackForeign},
		{"owned", func(e *fakeStackEngine) {
			e.volumesByLabel = []StackResource{{Labels: map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName}}}
		}, ""},
		{"offline", func(e *fakeStackEngine) { e.down = true }, ErrCodeDockerUnavailable},
		{"old API", func(e *fakeStackEngine) { e.version.APIVersion = "1.41" }, ErrCodeStackUnsupported},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, e := newStackService(t)
			tt.set(e)
			_, _, err := s.SaveStack(t.Context(), "anna", testStackName, &StackSaveRequest{YAML: testStackYAML})
			if (tt.want == "" && err != nil) || (tt.want != "" && errCode(err) != tt.want) {
				t.Errorf("save = %v, want %q", err, tt.want)
			}
			if tt.want != "" {
				if _, err := os.Lstat(stackTestPath(s, testStackName, "")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("rejected name reserved on disk: %v", err)
				}
			}
		})
	}
}

// ST-T-24 and SA-16 preserve the previous revision and reject fake temps.
func TestStackStartupRecoveryOfTempFiles(t *testing.T) {
	s, _ := newStackService(t)
	rev := saveTestStack(t, s, testStackName)
	validTemp := stackTestPath(s, testStackName, ".tmp-0123456789abcdef")
	writeStackFixture(t, validTemp, "uncommitted draft")
	dirTemp := stackTestPath(s, testStackName, ".tmp-1123456789abcdef")
	if err := os.Mkdir(dirTemp, 0o700); err != nil {
		t.Fatal(err)
	}
	linkTemp := stackTestPath(s, testStackName, ".tmp-2123456789abcdef")
	if err := os.Symlink(stackDraftFile, linkTemp); err != nil {
		t.Fatal(err)
	}
	reopened, _, _ := newJobService(t, s.StateDir)
	t.Cleanup(func() {
		_ = reopened.stacks.root.Close()
		_ = reopened.store().close()
	})
	got, err := reopened.GetStack(testStackName)
	if err != nil || got.Draft.Revision != rev || got.Draft.YAML != testStackYAML {
		t.Errorf("get after restart = %+v, %v", got, err)
	}
	if _, err := os.Lstat(validTemp); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("temp lookup = %v, want missing", err)
	}
	if !statStackMode(t, dirTemp).IsDir() || statStackMode(t, linkTemp)&fs.ModeSymlink == 0 {
		t.Error("foreign temps changed")
	}
}

func stackDiscardToken(t *testing.T, s *Service) *ApplyRequest {
	t.Helper()
	preview, err := s.PreviewStackDiscard(t.Context(), "anna", testStackName, testGrant)
	if err != nil {
		t.Fatalf("discard preview: %v", err)
	}
	if preview.Size != len(testStackYAML) || preview.Revision != stackRevision([]byte(testStackYAML)) {
		t.Errorf("discard preview = %+v", preview)
	}
	return &ApplyRequest{ConfirmNonce: preview.ConfirmNonce, ConfirmName: testStackName}
}

// ST-T-68a models the D4 Apply lock, exercises an actual Edit job and
// checks the crash markers that must prevent deletion even without a job.
func TestStackDiscardAgainstJobsAndJournals(t *testing.T) {
	for _, name := range []string{"apply holds jobs.run", "running edit job", "applying file", "interrupted journal", "broken journal directory"} {
		t.Run(name, func(t *testing.T) {
			s, e := newStackService(t)
			saveTestStack(t, s, testStackName)
			req := stackDiscardToken(t, s)
			want := ErrCodeBusy
			switch name {
			case "apply holds jobs.run":
				s.jobs.run.Lock()
				defer s.jobs.run.Unlock()
				writeStackFixture(t, stackTestPath(s, testStackName, stackApplyingFile), testStackYAML)
			case "running edit job":
				entered, release := make(chan struct{}), make(chan struct{})
				var once sync.Once
				e.onStart = func(ctx context.Context) {
					once.Do(func() { close(entered) })
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				nonce := previewFor(t, s, false, nil)
				_, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { close(release); s.Wait() }()
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatal("edit job did not start")
				}
			case "applying file":
				writeStackFixture(t, stackTestPath(s, testStackName, stackApplyingFile), testStackYAML)
				want = ErrCodeStackDeployed
			case "interrupted journal":
				rec := validStackJournal()
				rec.Outcome = OutcomeInterrupted
				data, err := json.Marshal(rec)
				if err != nil {
					t.Fatal(err)
				}
				writeStackFixture(t, filepath.Join(s.StateDir, journalDirName, "stack-"+rec.JobID+".json"), string(data))
				want = ErrCodeStackDeployed
			case "broken journal directory":
				journal := filepath.Join(s.StateDir, journalDirName)
				if err := os.Remove(journal); err != nil {
					t.Fatal(err)
				}
				writeStackFixture(t, journal, "not a directory")
			}
			before := stackDiskSnapshot(t, s)
			if _, err := s.DiscardStack(t.Context(), "anna", testStackName, testGrant, req); errCode(err) != want {
				t.Errorf("discard = %v, want %s", err, want)
			}
			if after := stackDiskSnapshot(t, s); !reflect.DeepEqual(after, before) {
				t.Errorf("discard changed storage: got %v, want %v", after, before)
			}
			if _, err := s.DiscardStack(t.Context(), "anna", testStackName, testGrant, req); errCode(err) != ErrCodeDenied {
				t.Errorf("nonce reuse = %v, want denied", err)
			}
		})
	}
}

func stackDiskSnapshot(t *testing.T, s *Service) map[string]string {
	t.Helper()
	base := stackTestPath(s, testStackName, "")
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := make(map[string]string, len(entries))
	for _, entry := range entries {
		b, err := os.ReadFile(filepath.Join(base, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		snapshot[entry.Name()] = string(b)
	}
	return snapshot
}

// ST-T-68 verifies permission to discard is re-evaluated after preview.
func TestStackDiscardRechecksBeforeRemoving(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*testing.T, *Service, *fakeStackEngine)
		want   string
	}{
		{"delete and clean temps", func(t *testing.T, s *Service, _ *fakeStackEngine) {
			writeStackFixture(t, stackTestPath(s, testStackName, ".tmp-0123456789abcdef"), "temporary")
		}, ""},
		{"deployed", func(t *testing.T, s *Service, _ *fakeStackEngine) {
			writeStackFixture(t, stackTestPath(s, testStackName, stackDeployedFile), "deployed")
		}, ErrCodeStackDeployed},
		{"container", func(_ *testing.T, _ *Service, e *fakeStackEngine) {
			e.containersByLabel = []StackContainer{{Labels: map[string]string{dockpitStackLabel: testStackName}}}
		}, ErrCodeStackDeployed},
		{"network", func(_ *testing.T, _ *Service, e *fakeStackEngine) {
			e.networksByLabel = []StackResource{{Labels: map[string]string{composeProjectLabel: testStackName}}}
		}, ErrCodeStackDeployed},
		// Volumes do not block a discard (stack-remove spec §8).
		{"volume", func(_ *testing.T, _ *Service, e *fakeStackEngine) {
			e.volumesByLabel = []StackResource{{Labels: map[string]string{dockpitStackLabel: testStackName}}}
		}, ""},
		{"foreign file", func(t *testing.T, s *Service, _ *fakeStackEngine) {
			writeStackFixture(t, stackTestPath(s, testStackName, "surprise"), "foreign")
		}, ErrCodeStackStorage},
		{"revision", func(t *testing.T, s *Service, _ *fakeStackEngine) {
			_, _, err := s.SaveStack(t.Context(), "anna", testStackName, &StackSaveRequest{YAML: testStackYAML + "# changed", BaseRevision: stackRevision([]byte(testStackYAML))})
			if err != nil {
				t.Fatal(err)
			}
		}, ErrCodeStackRevision},
		{"offline", func(_ *testing.T, _ *Service, e *fakeStackEngine) {
			e.listFailure = ErrEngine
		}, ErrCodeDockerUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, e := newStackService(t)
			saveTestStack(t, s, testStackName)
			req := stackDiscardToken(t, s)
			tt.change(t, s, e)
			before := stackDiskSnapshot(t, s)
			got, err := s.DiscardStack(t.Context(), "anna", testStackName, testGrant, req)
			if tt.want == "" {
				if err != nil || got == "" {
					t.Fatalf("discard = %q, %v", got, err)
				}
				if _, err := os.Lstat(stackTestPath(s, testStackName, "")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("discarded directory lookup = %v", err)
				}
			} else {
				if errCode(err) != tt.want {
					t.Errorf("discard = %v, want %s", err, tt.want)
				}
				if after := stackDiskSnapshot(t, s); !reflect.DeepEqual(before, after) {
					t.Errorf("rejected discard changed files: %v → %v", before, after)
				}
			}
		})
	}
}

func writeDeployedStack(t *testing.T, s *Service, name string, services []deployedStackService) {
	t.Helper()
	now := time.Now().UTC()
	revision := stackRevision([]byte(testStackYAML))
	meta := stackMetadata{
		Version: 1, Name: name, CreatedAt: now, CreatedBy: "anna", DraftRevision: revision, DraftSavedAt: now, DraftSavedBy: "anna",
		DeployedRevision: revision, DeployedAt: &now, DeployedBy: "anna", LastJobID: strings.Repeat("A", 22), LastOutcome: OutcomeApplied,
		DeployedServices: services,
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	writeStackFixture(t, stackTestPath(s, name, stackMetadataFile), string(raw))
	writeStackFixture(t, stackTestPath(s, name, stackDeployedFile), testStackYAML)
}

// ST-T-37 and ST-T-59 check projection, strict metadata and the shared
// single-flight list cache, including the offline fallback.
func TestStackInventoryProjectsOnlyDeployedServices(t *testing.T) {
	s, e := newStackService(t)
	saveTestStack(t, s, testStackName)
	now := time.Now()
	s.Now = func() time.Time { return now }
	hash := strings.Repeat("c", 64)
	service := deployedStackService{Service: "app", ContainerName: "media-app-1", ConfigHash: hash, ImageID: jfImg, Image: "alpine@" + jfImg}
	missing := service
	missing.Service, missing.ContainerName = "sidecar", "media-sidecar-1"
	missing.Image = jfImg
	writeDeployedStack(t, s, testStackName, []deployedStackService{service, missing})
	labels := map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName, composeServiceLabel: "app", composeHashLabel: strings.Repeat("d", 64)}
	e.containersByLabel = []StackContainer{
		{ID: jfID, ImageID: jfImg, State: "running", Status: "Up 20 seconds (healthy)", Labels: labels},
		{Labels: map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName, composeServiceLabel: "old"}},
		{Labels: map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName, composeServiceLabel: "swarm", "com.docker.swarm.task": "1"}},
		{Labels: map[string]string{composeProjectLabel: "nextcloud"}},
		{Labels: map[string]string{composeProjectLabel: "../invalid"}},
	}
	e.listCalls.Store(0)
	reached, release := make(chan struct{}), make(chan struct{})
	e.listHook = func(ctx context.Context) {
		if e.listCalls.Load() == 1 {
			close(reached)
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	var wg sync.WaitGroup
	type response struct {
		list StackList
		err  error
	}
	responses := make(chan response, 10)
	for range cap(responses) {
		wg.Go(func() {
			got, err := s.ListStacks(t.Context())
			responses <- response{got, err}
		})
	}
	<-reached
	close(release)
	wg.Wait()
	close(responses)
	for out := range responses {
		if out.err != nil || len(out.list.Stacks) != 1 || !reflect.DeepEqual(out.list.UnmanagedProjects, []string{"nextcloud"}) {
			t.Fatalf("list = %+v, %v", out.list, out.err)
		}
		got := out.list.Stacks[0]
		if got.OrphanedServices != 1 || len(got.Services) != 2 || got.Services[0].Sync != "drift" || got.Services[0].Health != "healthy" ||
			got.Services[0].Image != "alpine@"+jfImg || got.Services[1].Image != "" || got.Services[1].State != "missing" || got.Services[1].Sync != "unknown" {
			t.Errorf("projected status = %+v", got)
		}
	}
	if _, err := s.StatusStack(t.Context(), testStackName); err != nil || e.listCalls.Load() != 1 {
		t.Errorf("status = %v, Docker calls = %d", err, e.listCalls.Load())
	}
	now = now.Add(2 * time.Second)
	e.listFailure = ErrEngine
	offline, err := s.ListStacks(t.Context())
	if err != nil || !offline.DockerUnavailable || len(offline.Stacks) != 1 || len(offline.Stacks[0].Services) != 0 {
		t.Errorf("offline inventory = %+v, %v", offline, err)
	}
	now = now.Add(2 * time.Second)
	service.ConfigHash = "invalid"
	writeDeployedStack(t, s, testStackName, []deployedStackService{service})
	broken, err := s.ListStacks(t.Context())
	if err != nil || len(broken.Stacks) != 1 || broken.Stacks[0].State != "broken" {
		t.Errorf("inventory with invalid hash = %+v, %v", broken, err)
	}
}

// TestStackInventoryAtCapacity covers the ST-T-59 storage and service limits.
func TestStackInventoryAtCapacity(t *testing.T) {
	s, e := newStackService(t)
	services := make([]deployedStackService, maxStackServices)
	for i := range maxStackCount {
		name := fmt.Sprintf("stack-%d", i)
		saveTestStack(t, s, name)
		for j := range services {
			service := fmt.Sprintf("service-%d", j)
			services[j] = deployedStackService{
				Service: service, ContainerName: name + "-" + service + "-1",
				ConfigHash: strings.Repeat("a", 64), ImageID: jfImg, Image: "alpine:3.20",
			}
		}
		writeDeployedStack(t, s, name, services)
	}
	// Inventory must work without access to a host probe or a YAML parser.
	s.Host = nil
	e.listCalls.Store(0)
	list, err := s.ListStacks(t.Context())
	if err != nil || len(list.Stacks) != maxStackCount {
		t.Fatalf("list count = %d, error = %v, want %d stacks", len(list.Stacks), err, maxStackCount)
	}
	for _, stack := range list.Stacks {
		if stack.State != "ok" || len(stack.Services) != maxStackServices {
			t.Errorf("stack %s = %s with %d services, want ok with %d", stack.Name, stack.State, len(stack.Services), maxStackServices)
		}
	}
	if calls := e.listCalls.Load(); calls != 1 {
		t.Errorf("Docker calls = %d, want 1", calls)
	}
}
