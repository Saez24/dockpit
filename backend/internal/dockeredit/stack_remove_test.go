package dockeredit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// rmEngine adds what a removal reads beyond the apply fixture: a container
// list that follows the containers, with their networks and volumes.
type rmEngine struct {
	*fakeApplyEngine
	extra      []ContainerSummary // containers outside the stack
	noSettings bool               // Docker leaves NetworkSettings out
	listFails  bool               // the unfiltered container list is unreadable
}

func rmSummary(id string, networks map[string]string, volumes ...string) ContainerSummary {
	c := ContainerSummary{ID: id, State: "running", NetworkSettings: &SummaryNetworkSettings{}}
	raw, err := json.Marshal(map[string]any{"Networks": func() map[string]any {
		out := map[string]any{}
		for name, networkID := range networks {
			out[name] = map[string]any{"NetworkID": networkID}
		}
		return out
	}()})
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(raw, c.NetworkSettings); err != nil {
		panic(err)
	}
	for _, v := range volumes {
		c.Mounts = append(c.Mounts, SummaryMount{Type: "volume", Name: v})
	}
	return c
}

func (e *rmEngine) ContainerList(context.Context) ([]ContainerSummary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.down || e.listFails {
		return nil, ErrEngine
	}
	var out []ContainerSummary
	for _, id := range slices.Sorted(maps.Keys(e.containers)) {
		m, err := e.doc(id)
		if err != nil {
			return nil, err
		}
		labels, _ := m["Config"].(map[string]any)["Labels"].(map[string]any)
		networks, volumes := map[string]string{}, []string{}
		if labels[composeProjectLabel] == testStackName {
			if n := e.nets["media_default"]; n != nil {
				networks[n.Name] = n.ID
			}
			if labels[composeServiceLabel] == "app" {
				volumes = append(volumes, "media_data")
			}
		}
		out = append(out, rmSummary(id, networks, volumes...))
	}
	out = append(out, e.extra...)
	if e.noSettings {
		for i := range out {
			out[i].NetworkSettings = nil
		}
	}
	return out, nil
}

type rmFixture struct {
	*applyFixture
	re *rmEngine
}

func rmWrap(f *applyFixture) *rmFixture {
	r := &rmFixture{applyFixture: f, re: &rmEngine{fakeApplyEngine: f.ae}}
	f.s.Engine = r.re
	return r
}

// identifyVolumes gives the volumes what the fingerprint needs.
func (f *rmFixture) identifyVolumes() {
	for _, v := range f.ae.vols {
		v.CreatedAt, v.Mountpoint, v.Scope = "2026-12-03T10:00:00Z", "/var/lib/docker/volumes/"+v.Name+"/_data", "local"
		if v.Driver == "" {
			v.Driver = "local"
		}
	}
}

// newRemoveFixture is the deployed stack "media".
func newRemoveFixture(t *testing.T) *rmFixture {
	t.Helper()
	f := rmWrap(newApplyFixture(t))
	if _, st := f.run(t); st.Outcome == nil || *st.Outcome != OutcomeApplied {
		t.Fatalf("deploy: %+v", st)
	}
	f.identifyVolumes()
	delete(f.ae.containers, jfID) // the edit fixture is not part of the stack
	// What dockerd reports for every container; a checked start reads it.
	for id := range f.ae.containers {
		doc, err := f.ae.doc(id)
		if err != nil {
			t.Fatal(err)
		}
		host := doc["HostConfig"].(map[string]any)
		host["LogConfig"] = map[string]any{"Type": "json-file"}
		host["MaskedPaths"], host["ReadonlyPaths"] = maskedPathsV28, defaultReadonlyPaths
		doc["Config"].(map[string]any)["WorkingDir"] = "/"
		f.ae.put(id, doc)
	}
	f.e.calls, f.e.rawRemoves = nil, nil
	return f
}

// newImportedRemoveFixture is a foreign Compose project after its import.
func newImportedRemoveFixture(t *testing.T) *rmFixture {
	t.Helper()
	f := rmWrap(newImportFixture(t))
	rev, _, err := f.s.ImportStack(t.Context(), f.user, testStackName, testStackYAML)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	f.rev = rev
	delete(f.ae.containers, jfID)
	f.e.calls, f.e.rawRemoves = nil, nil
	return f
}

func (f *rmFixture) removePreview(t *testing.T, deleteVolumes bool) (*StackRemovePreview, error) {
	t.Helper()
	f.s.stackChecks.mu.Lock()
	f.s.stackChecks.rate = stackRate{}
	f.s.stackChecks.mu.Unlock()
	return f.s.PreviewStackRemove(t.Context(), f.user, testGrant, testStackName, &StackRemovePreviewRequest{DeleteVolumes: deleteVolumes})
}

func (f *rmFixture) mustPreview(t *testing.T, deleteVolumes bool) *StackRemovePreview {
	t.Helper()
	p, err := f.removePreview(t, deleteVolumes)
	if err != nil {
		t.Fatalf("remove preview: %v", err)
	}
	return p
}

func (f *rmFixture) remove(t *testing.T, nonce string) (string, error) {
	t.Helper()
	ev := &AuditEvent{Operation: "stack_remove_start", Kind: KindStackRemove, Name: testStackName, User: f.user}
	return f.s.RemoveStack(t.Context(), f.user, testGrant, testStackName, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: testStackName}, ev)
}

func (f *rmFixture) removeRun(t *testing.T, deleteVolumes bool) *StackJobStatus {
	t.Helper()
	id, err := f.remove(t, f.mustPreview(t, deleteVolumes).ConfirmNonce)
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	f.s.Wait()
	st, err := f.s.StackJobStatus(f.user, id)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	return st
}

// add puts a container with the given labels into Docker.
func (f *rmFixture) add(n int, name, state string, labels map[string]string) string {
	id := fmt.Sprintf("%064x", 0xfeed00+n)
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	f.e.put(id, map[string]any{
		"Id": id, "Name": "/" + name, "Image": jfImg,
		"State":  map[string]any{"Status": state, "Running": state == "running"},
		"Config": map[string]any{"Labels": labels, "Image": "alpine"}, "HostConfig": map[string]any{},
	})
	return id
}

// writeCalls are the recorded Docker writes of a removal.
func (f *rmFixture) writeCalls() []string {
	return f.ae.callLog()
}

func wantOutcome(t *testing.T, st *StackJobStatus, outcome string) {
	t.Helper()
	if st.Outcome == nil || *st.Outcome != outcome {
		t.Fatalf("status = %+v, want outcome %s", st, outcome)
	}
}

func objectResult(st *StackJobStatus, kind, name string) string {
	for _, o := range st.Objects {
		if o.Kind == kind && o.Name == name {
			return o.Result
		}
	}
	return "missing"
}

func resource(list []StackRemoveResource, name string) StackRemoveResource {
	for _, r := range list {
		if r.Name == name {
			return r
		}
	}
	return StackRemoveResource{Name: "missing"}
}

// SR-T-1: stop in reverse dependency order, containers and network gone, the
// volume stays, deployed.yaml is gone and the metadata valid.
func TestStackRemoveStandard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		app, db := f.ae.byService(t, "app"), f.ae.byService(t, "db")
		network := f.ae.nets["media_default"].ID
		p := f.mustPreview(t, false)
		if len(p.Containers) != 2 || p.Containers[0].Service != "app" || p.Containers[1].Service != "db" {
			t.Fatalf("containers = %+v", p.Containers)
		}
		if r := resource(p.Volumes, "media_data"); r.Remove || r.Reason != StackKeepChosen {
			t.Errorf("volume = %+v", r)
		}
		if !slices.Contains(p.Warnings, WarnContainerDataLost) || slices.Contains(p.Warnings, WarnVolumesDataLoss) {
			t.Errorf("warnings = %v", p.Warnings)
		}
		st := f.removeRun(t, false)
		wantOutcome(t, st, OutcomeRemoved)
		calls := f.writeCalls()
		if len(calls) != 5 || !strings.HasPrefix(calls[0], "stop "+app) || !strings.HasPrefix(calls[1], "stop "+db) ||
			calls[4] != "netremove "+network {
			t.Errorf("calls = %q", calls)
		}
		if len(f.ae.containers) != 0 || len(f.ae.nets) != 0 || len(f.ae.vols) != 1 {
			t.Errorf("left: %d containers, %d networks, %d volumes", len(f.ae.containers), len(f.ae.nets), len(f.ae.vols))
		}
		if stackFileExists(t, f.s, stackDeployedFile) {
			t.Error("deployed.yaml still exists")
		}
		meta := readStackMeta(t, f.s)
		if meta.DeployedRevision != "" || meta.LastOutcome != OutcomeRemoved || len(meta.DeployedServices) != 0 {
			t.Errorf("metadata = %+v", meta)
		}
		if len(openStackJournals(t, f.s)) != 0 || f.s.Locked(app) || f.s.stateBroken() {
			t.Error("journal or lock left")
		}
		status, err := f.s.StatusStack(t.Context(), testStackName)
		if err != nil || status.Deployed {
			t.Errorf("status = %+v, %v", status, err)
		}
		if got := len(f.a.find("stack_remove_start")); got != 1 {
			t.Errorf("remove_start events = %d", got)
		}
		if got := len(f.a.find("stack_remove_end")); got != 1 {
			t.Errorf("remove_end events = %d", got)
		}
	})
}

// SR-T-2: with deleteVolumes only own and adopted volumes go; external, not
// owned, used, option and changed volumes stay.
func TestStackRemoveDeleteVolumes(t *testing.T) {
	own := map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName}
	foreign := map[string]string{composeProjectLabel: testStackName}
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.ae.vols["media_cli"] = &VolumeInfo{Name: "media_cli", Labels: foreign}
		f.ae.vols["media_used"] = &VolumeInfo{Name: "media_used", Labels: own}
		f.ae.vols["media_opts"] = &VolumeInfo{Name: "media_opts", Labels: own, Options: map[string]string{"device": "/srv"}}
		f.ae.vols["media_ext"] = &VolumeInfo{Name: "media_ext", Labels: own}
		f.identifyVolumes()
		f.re.extra = []ContainerSummary{rmSummary(strings.Repeat("e", 64), nil, "media_used")}
		f.def.Volumes["ext"] = StackVolume{Name: "media_ext", External: true}
		p := f.mustPreview(t, true)
		for name, reason := range map[string]string{
			"media_cli": StackKeepNotOwned, "media_used": StackKeepInUse, "media_opts": StackKeepNotOwned, "media_ext": StackKeepExternal,
		} {
			if r := resource(p.Volumes, name); r.Remove || r.Reason != reason {
				t.Errorf("%s = %+v, want %s", name, r, reason)
			}
		}
		if r := resource(p.Volumes, "media_data"); !r.Remove {
			t.Errorf("own volume = %+v", r)
		}
		if !slices.Contains(p.Warnings, WarnVolumesDataLoss) {
			t.Errorf("warnings = %v", p.Warnings)
		}
		st := f.removeRun(t, true)
		wantOutcome(t, st, OutcomeRemoved)
		if _, ok := f.ae.vols["media_data"]; ok || len(f.ae.vols) != 4 {
			t.Errorf("volumes = %v", slices.Sorted(maps.Keys(f.ae.vols)))
		}
		if !slices.Contains(st.Notes, noteVolumeKept) || objectResult(st, StackObjectVolume, "media_used") != StackObjectKept {
			t.Errorf("status = %+v", st)
		}
	})
}

func TestStackRemoveChangedVolumeStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.s.jobs.crash = func(point string) bool {
			if point == "intent:volume_remove:media_data" {
				f.ae.vols["media_data"].CreatedAt = "2026-12-04T10:00:00Z"
			}
			return false
		}
		st := f.removeRun(t, true)
		wantOutcome(t, st, OutcomeRemoved)
		if _, ok := f.ae.vols["media_data"]; !ok || objectResult(st, StackObjectVolume, "media_data") != StackObjectKept {
			t.Errorf("changed volume removed: %+v", st)
		}
	})
}

func TestStackRemoveForeignReferences(t *testing.T) {
	t.Run("external in another stack", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			saveTestStack(t, f.s, "other")
			parse := f.s.StackParse
			f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
				def, fs, ok := parse(ctx, raw, name)
				if name == "other" {
					def.Volumes = map[string]StackVolume{"shared": {Name: "media_data", External: true}}
				}
				return def, fs, ok
			}
			p := f.mustPreview(t, true)
			if r := resource(p.Volumes, "media_data"); r.Remove || r.Reason != StackKeepExternal {
				t.Errorf("volume = %+v", r)
			}
		})
	})
	t.Run("unreadable foreign definition", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			saveTestStack(t, f.s, "other")
			parse := f.s.StackParse
			f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
				if name == "other" {
					return nil, []StackFinding{{Code: "key_unsupported"}}, true
				}
				return parse(ctx, raw, name)
			}
			p := f.mustPreview(t, true)
			if !slices.Contains(p.Warnings, WarnReferencesUnchecked) || !slices.Equal(p.UncheckedStacks, []string{"other"}) {
				t.Errorf("warnings = %v, unchecked = %v", p.Warnings, p.UncheckedStacks)
			}
		})
	})
}

// SR-T-3: external resources stay despite stack labels; with an unreadable
// own definition only containers go.
func TestStackRemoveExternalAndUnreadable(t *testing.T) {
	t.Run("external", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			f.def.Networks["default"] = StackNetwork{Name: "media_default", External: true}
			f.def.Volumes["data"] = StackVolume{Name: "media_data", External: true}
			p := f.mustPreview(t, true)
			for _, r := range append(p.Networks, p.Volumes...) {
				if r.Remove || r.Reason != StackKeepExternal {
					t.Errorf("resource = %+v", r)
				}
			}
			wantOutcome(t, f.removeRun(t, true), OutcomeRemoved)
			if len(f.ae.nets) != 1 || len(f.ae.vols) != 1 {
				t.Error("external resource removed")
			}
		})
	})
	t.Run("unreadable", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			f.s.StackParse = func(context.Context, []byte, string) (*StackDefinition, []StackFinding, bool) {
				return nil, []StackFinding{{Code: "key_unsupported"}}, true
			}
			st := f.removeRun(t, true)
			wantOutcome(t, st, OutcomeRemoved)
			if len(f.ae.containers) != 0 || len(f.ae.nets) != 1 || len(f.ae.vols) != 1 {
				t.Errorf("left: %d containers, %d networks, %d volumes", len(f.ae.containers), len(f.ae.nets), len(f.ae.vols))
			}
			if !slices.Contains(st.Notes, noteNetworkKept) || !slices.Contains(st.Notes, noteVolumeKept) {
				t.Errorf("notes = %v", st.Notes)
			}
		})
	})
}

// SR-T-4: any other container on the network keeps it, also a stopped or a
// never started one; without NetworkSettings no network goes.
func TestStackRemoveNetworkInUse(t *testing.T) {
	for _, tt := range []struct{ name, state, networkID string }{
		{"foreign", "running", "set"}, {"stopped", "exited", "set"}, {"never started", "created", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRemoveFixture(t)
				id := ""
				if tt.networkID != "" {
					id = f.ae.nets["media_default"].ID
				}
				other := rmSummary(strings.Repeat("e", 64), map[string]string{"media_default": id})
				other.State = tt.state
				f.re.extra = []ContainerSummary{other}
				st := f.removeRun(t, false)
				wantOutcome(t, st, OutcomeRemoved)
				if len(f.ae.nets) != 1 || !slices.Contains(st.Notes, noteNetworkKept) {
					t.Errorf("network removed: %+v", st)
				}
			})
		})
	}
	t.Run("no settings", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			f.re.noSettings = true
			f.re.extra = []ContainerSummary{rmSummary(strings.Repeat("e", 64), nil)}
			p := f.mustPreview(t, false)
			if r := resource(p.Networks, "media_default"); r.Remove || r.Reason != StackKeepInUse {
				t.Errorf("network = %+v", r)
			}
		})
	})
}

// SR-T-5: the container classes, the backup cleanup and the refusals.
func TestStackRemoveClasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		recreated := f.add(1, "media-db-9", "exited", map[string]string{composeProjectLabel: testStackName, composeServiceLabel: "db",
			"com.docker.compose.oneoff": "False", "com.docker.compose.container-number": "1",
			"com.docker.compose.project.working_dir": "/srv/media"})
		unrelated := f.add(2, "media-tool-1", "running", map[string]string{composeProjectLabel: testStackName, composeServiceLabel: "tool"})
		backup := f.add(3, "media-app-1-dockpit-bak-0123abcd", "exited",
			map[string]string{composeProjectLabel: testStackName, composeServiceLabel: "app", dockpitStackLabel: testStackName})
		if err := f.s.store().putBackups([]BackupEntry{{BackupID: backup, BackupName: "media-app-1-dockpit-bak-0123abcd",
			OriginalName: "media-app-1", JobID: strings.Repeat("A", 22), NewID: strings.Repeat("e", 64),
			CommittedAt: f.s.now(), KeepUntil: f.s.now().Add(time.Hour), User: "anna"}}); err != nil {
			t.Fatal(err)
		}
		p := f.mustPreview(t, false)
		classes := map[string]string{}
		for _, c := range p.Containers {
			classes[c.Name] = c.Class
			if c.Class == StackClassRecreated && c.WorkingDir != "/srv/media" {
				t.Errorf("recreated = %+v", c)
			}
		}
		want := map[string]string{"media-db-9": StackClassRecreated, "media-tool-1": StackClassUnrelated,
			"media-app-1-dockpit-bak-0123abcd": StackClassBackup}
		for name, class := range want {
			if classes[name] != class {
				t.Errorf("class of %s = %q, want %q (%v)", name, classes[name], class, classes)
			}
		}
		for _, w := range []string{WarnRecreatedContainers, WarnUnrelatedContainers} {
			if !slices.Contains(p.Warnings, w) {
				t.Errorf("warnings = %v, want %s", p.Warnings, w)
			}
		}
		wantOutcome(t, f.removeRun(t, false), OutcomeRemoved)
		if _, ok := f.ae.containers[unrelated]; !ok || len(f.ae.containers) != 1 {
			t.Errorf("containers left = %v", slices.Sorted(maps.Keys(f.ae.containers)))
		}
		if _, ok := f.ae.containers[recreated]; ok {
			t.Error("recreated container left")
		}
		if list, err := f.s.store().backups(); err != nil || slices.ContainsFunc(list, func(b BackupEntry) bool { return b.BackupID == backup }) {
			t.Errorf("backup entry left: %v %v", list, err)
		}
	})
}

func TestStackRemoveRefusals(t *testing.T) {
	cli := map[string]string{composeProjectLabel: testStackName, composeServiceLabel: "app"}
	t.Run("foreign name", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := rmWrap(newApplyFixture(t))
			f.add(1, "media-app-1", "running", cli)
			if _, err := f.removePreview(t, false); !isCode(err, ErrCodeStackForeign) {
				t.Errorf("preview = %v, want %s", err, ErrCodeStackForeign)
			}
		})
	})
	t.Run("nothing to remove", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := rmWrap(newApplyFixture(t))
			if _, err := f.removePreview(t, true); !isCode(err, ErrCodeNoChanges) {
				t.Errorf("preview = %v, want %s", err, ErrCodeNoChanges)
			}
		})
	})
	t.Run("ambiguous", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			f.add(1, "media-x-1", "running", map[string]string{composeProjectLabel: "other", dockpitStackLabel: testStackName})
			if _, err := f.removePreview(t, false); !isCode(err, ErrCodeStackAmbiguous) {
				t.Errorf("preview = %v, want %s", err, ErrCodeStackAmbiguous)
			}
		})
	})
	t.Run("paused", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			f.add(1, "media-app-9", "paused", map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName, composeServiceLabel: "app"})
			if _, err := f.removePreview(t, false); !isCode(err, ErrCodeStackServiceState) {
				t.Errorf("preview = %v, want %s", err, ErrCodeStackServiceState)
			}
		})
	})
}

// SR-T-6: a wrong confirmation or changed state writes nothing to Docker.
// Elevation is checked by the helper API before RemoveStack.
func TestStackRemoveRejectsWithoutWriting(t *testing.T) {
	for _, tt := range []struct {
		name, code    string
		user, confirm string
		grant         [32]byte
		change        func(*rmFixture, *testing.T)
		nonce         string
	}{
		{name: "nonce", code: ErrCodeDenied, nonce: strings.Repeat("A", 22)},
		{name: "name", code: ErrCodeDenied, confirm: "other"},
		{name: "user", code: ErrCodeDenied, user: "bert"},
		{name: "grant", code: ErrCodeDenied, grant: [32]byte{1}},
		{name: "state", code: ErrCodeConflict, change: func(f *rmFixture, t *testing.T) {
			f.add(1, "media-app-9", "exited", map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName, composeServiceLabel: "app"})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRemoveFixture(t)
				nonce := f.mustPreview(t, false).ConfirmNonce
				if tt.change != nil {
					tt.change(f, t)
				}
				user, confirm, grant := f.user, testStackName, testGrant
				if tt.user != "" {
					user = tt.user
				}
				if tt.confirm != "" {
					confirm = tt.confirm
				}
				if tt.grant != ([32]byte{}) {
					grant = tt.grant
				}
				if tt.nonce != "" {
					nonce = tt.nonce
				}
				ev := &AuditEvent{Operation: "stack_remove_start", Kind: KindStackRemove, Name: testStackName, User: user}
				_, err := f.s.RemoveStack(t.Context(), user, grant, testStackName, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: confirm}, ev)
				if !isCode(err, tt.code) {
					t.Errorf("remove = %v, want %s", err, tt.code)
				}
				f.s.Wait()
				if calls := f.writeCalls(); len(calls) != 0 || len(openStackJournals(t, f.s)) != 0 {
					t.Errorf("calls = %q", calls)
				}
				wantOutcome(t, f.removeRun(t, false), OutcomeRemoved) // nothing stayed locked
			})
		})
	}
}

// SR-T-7: a stop failure restarts, a delete failure is partial and a second
// removal plans the rest only.
func TestStackRemoveFailures(t *testing.T) {
	t.Run("stop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			app := f.ae.byService(t, "app")
			nonce := f.mustPreview(t, false).ConfirmNonce
			f.s.jobs.crash = func(point string) bool {
				if point == "intent:stop:media-db-1" {
					f.ae.setFail("stop", 1)
				}
				return false
			}
			id, err := f.remove(t, nonce)
			if err != nil {
				t.Fatal(err)
			}
			f.s.Wait()
			st, err := f.s.StackJobStatus(f.user, id)
			if err != nil {
				t.Fatal(err)
			}
			wantOutcome(t, st, OutcomeRolledBack)
			if v := f.ae.view(app); v == nil || !v.State.Running {
				t.Error("stopped container not restarted")
			}
			if len(f.ae.containers) != 2 || len(openStackJournals(t, f.s)) != 0 || f.s.Locked(app) {
				t.Error("rollback left state behind")
			}
			if meta := readStackMeta(t, f.s); meta.DeployedRevision == "" || meta.LastOutcome != OutcomeApplied {
				t.Errorf("metadata = %+v", meta)
			}
		})
	})
	t.Run("delete", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRemoveFixture(t)
			db := f.ae.byService(t, "db")
			nonce := f.mustPreview(t, false).ConfirmNonce
			f.s.jobs.crash = func(point string) bool {
				if point == "intent:container_remove:media-db-1" {
					f.ae.setFail("remove-keep", 1)
				}
				return false
			}
			id, err := f.remove(t, nonce)
			if err != nil {
				t.Fatal(err)
			}
			f.s.Wait()
			st, err := f.s.StackJobStatus(f.user, id)
			if err != nil {
				t.Fatal(err)
			}
			wantOutcome(t, st, OutcomeRemovePartial)
			if st.Step != intentRemoveContainer || objectResult(st, StackObjectContainer, "media-db-1") != StackObjectFailed {
				t.Errorf("status = %+v", st)
			}
			if meta := readStackMeta(t, f.s); meta.DeployedRevision == "" || meta.LastOutcome != OutcomeRemovePartial {
				t.Errorf("metadata = %+v", meta)
			}
			f.s.jobs.crash = nil
			p := f.mustPreview(t, false)
			if len(p.Containers) != 1 || p.Containers[0].Name != "media-db-1" || len(p.Calls) != 2 {
				t.Errorf("second preview = %+v", p)
			}
			wantOutcome(t, f.removeRun(t, false), OutcomeRemoved)
			if _, ok := f.ae.containers[db]; ok || len(f.ae.nets) != 0 {
				t.Error("rest not removed")
			}
		})
	})
}

var rmCrashPoints = []string{
	"phase:stopping", "intent:stop:media-app-1", "intent:stop:media-db-1",
	"phase:removing", "intent:container_remove:media-app-1", "intent:container_remove:media-db-1",
	"intent:network_remove:media_default", "after:network_remove:media_default",
	"intent:volume_remove:media_data", "phase:committing", "stack:after_metadata",
}

// SR-T-8 and SR-T-9: a crash at every point. Before removing everything runs
// again; in removing nothing more is deleted; committing is finished.
func TestStackRemoveCrashRecovery(t *testing.T) {
	for _, point := range rmCrashPoints {
		t.Run(point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRemoveFixture(t)
				app := f.ae.byService(t, "app")
				nonce := f.mustPreview(t, true).ConfirmNonce
				hit := false
				f.s.jobs.crash = func(p string) bool { hit = hit || p == point; return p == point }
				if _, err := f.remove(t, nonce); err != nil {
					t.Fatal(err)
				}
				f.s.Wait()
				if !hit || len(openStackJournals(t, f.s)) != 1 {
					t.Fatalf("crash point not reached or no journal")
				}
				before := len(f.writeCalls())
				s2 := f.restart(t)
				if len(f.ae.containers) == 2 && !s2.Locked(app) {
					t.Error("open journal does not lock the container")
				}
				s2.recoverAll(t.Context())
				after := f.writeCalls()[before:]
				for _, call := range after {
					if !strings.HasPrefix(call, "start ") {
						t.Errorf("recovery wrote %q", call)
					}
				}
				if len(openStackJournals(t, f.s)) != 0 || s2.stateBroken() || s2.Locked(app) {
					t.Error("recovery left journal or lock")
				}
				meta := readStackMeta(t, f.s)
				want := OutcomeRemovePartial
				switch {
				case strings.HasPrefix(point, "phase:stopping"), strings.HasPrefix(point, "intent:stop:"):
					want = OutcomeRolledBack
					if v := f.ae.view(app); v == nil || !v.State.Running || meta.DeployedRevision == "" {
						t.Errorf("not restored: %+v", v)
					}
				case point == "phase:committing", point == "stack:after_metadata":
					want = OutcomeRemoved
					if meta.DeployedRevision != "" || stackFileExists(t, f.s, stackDeployedFile) {
						t.Errorf("commit not finished: %+v", meta)
					}
				default:
					if meta.LastOutcome != OutcomeRemovePartial || meta.DeployedRevision == "" {
						t.Errorf("metadata = %+v", meta)
					}
				}
				rec := f.a.find("recover")
				if len(rec) != 1 || rec[0].Kind != KindStackRemove || rec[0].Outcome != want ||
					rec[0].User != "system" || rec[0].TriggerUser != "anna" {
					t.Errorf("recover audit = %+v, want %s", rec, want)
				}
			})
		})
	}
}

// SR-T-8: SIGTERM keeps the journal and writes nothing more.
func TestStackRemoveInterrupted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		nonce := f.mustPreview(t, false).ConfirmNonce
		f.s.jobs.crash = func(p string) bool {
			if p == "intent:container_remove:media-app-1" {
				f.s.Interrupt()
			}
			return false
		}
		id, err := f.remove(t, nonce)
		if err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		st, err := f.s.StackJobStatus(f.user, id)
		if err != nil {
			t.Fatal(err)
		}
		wantOutcome(t, st, OutcomeInterrupted)
		if len(f.ae.nets) != 1 || len(openStackJournals(t, f.s)) != 1 {
			t.Errorf("after interrupt: %+v", st)
		}
	})
}

// SR-T-9: a replaced stack directory is not written (ST-39).
func TestStackRemoveReplacedDirectory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.s.jobs.crash = func(p string) bool {
			if p == "phase:committing" {
				replaceStackDir(t, f.s)
			}
			return false
		}
		st := f.removeRun(t, false)
		wantOutcome(t, st, OutcomeRemovePartial)
		if st.Code != ErrCodeStackStorage || len(openStackJournals(t, f.s)) != 1 {
			t.Errorf("status = %+v", st)
		}
	})
}

// SR-T-10: the calls of the preview are the calls of the job, and none of
// them forces, deletes anonymous volumes or prunes.
func TestStackRemoveGoldenCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		app, db := f.ae.byService(t, "app"), f.ae.byService(t, "db")
		network := f.ae.nets["media_default"].ID
		p := f.mustPreview(t, true)
		want := []string{
			"POST /v1.44/containers/" + app + "/stop?t=10",
			"POST /v1.44/containers/" + db + "/stop?t=10",
			"DELETE /v1.44/containers/" + app + "?force=false&v=false",
			"DELETE /v1.44/containers/" + db + "?force=false&v=false",
			"DELETE /v1.44/networks/" + network,
			"DELETE /v1.44/volumes/media_data?force=false",
		}
		if !slices.Equal(p.Calls, want) {
			t.Errorf("calls =\n%s\nwant\n%s", strings.Join(p.Calls, "\n"), strings.Join(want, "\n"))
		}
		for _, call := range p.Calls {
			if strings.Contains(call, "force=true") || strings.Contains(call, "v=true") || strings.Contains(call, "prune") {
				t.Errorf("forbidden call %q", call)
			}
		}
		wantOutcome(t, f.removeRun(t, true), OutcomeRemoved)
		got := f.writeCalls()
		recorded := []string{"stop " + app + " t=10", "stop " + db + " t=10", "", "", "netremove " + network, "volremove media_data"}
		if len(got) != len(recorded) {
			t.Fatalf("job calls = %q", got)
		}
		for i := range recorded {
			if recorded[i] != "" && got[i] != recorded[i] {
				t.Errorf("job call %d = %q, want %q", i, got[i], recorded[i])
			}
		}
		if !slices.Equal(f.e.rawRemoves, want[2:4]) {
			t.Errorf("removes = %q", f.e.rawRemoves)
		}
	})
}

// SR-T-11: discard after a removal; containers or networks still block,
// volumes are listed.
func TestStackRemoveThenDiscard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		if _, err := f.s.PreviewStackDiscard(t.Context(), f.user, testStackName, testGrant); !isCode(err, ErrCodeStackDeployed) {
			t.Errorf("discard while deployed = %v", err)
		}
		wantOutcome(t, f.removeRun(t, false), OutcomeRemoved)
		p, err := f.s.PreviewStackDiscard(t.Context(), f.user, testStackName, testGrant)
		if err != nil || !slices.Equal(p.Volumes, []string{"media_data"}) || len(p.Warnings) != 0 {
			t.Fatalf("discard preview = %+v, %v", p, err)
		}
		if _, err := f.s.DiscardStack(t.Context(), f.user, testStackName, testGrant,
			&ApplyRequest{ConfirmNonce: p.ConfirmNonce, ConfirmName: testStackName}); err != nil {
			t.Fatalf("discard: %v", err)
		}
		if len(f.ae.vols) != 1 {
			t.Error("discard removed a volume")
		}
	})
}

// SR-T-12: remove and deploy again, with and without the volumes.
func TestStackRemoveThenApply(t *testing.T) {
	for _, imported := range []bool{false, true} {
		for _, deleteVolumes := range []bool{false, true} {
			t.Run(fmt.Sprintf("imported=%v deleteVolumes=%v", imported, deleteVolumes), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					build := newRemoveFixture
					if imported {
						build = newImportedRemoveFixture
					}
					f := build(t)
					wantOutcome(t, f.removeRun(t, deleteVolumes), OutcomeRemoved)
					if len(f.ae.containers) != 0 || len(f.ae.nets) != 0 {
						t.Fatalf("left: %d containers, %d networks", len(f.ae.containers), len(f.ae.nets))
					}
					if _, st := f.run(t); st.Outcome == nil || *st.Outcome != OutcomeApplied {
						t.Fatalf("apply after removal: %+v", st)
					}
				})
			})
		}
	}
}

func TestStackRemovePartialThenApplyImported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportedRemoveFixture(t)
		f.s.jobs.crash = func(p string) bool { return p == "intent:volume_remove:media_data" }
		if _, err := f.remove(t, f.mustPreview(t, true).ConfirmNonce); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		s2 := f.restart(t)
		s2.recoverAll(t.Context())
		f.s = s2
		meta := readStackMeta(t, s2)
		if meta.Adopted != nil && meta.Adopted.Networks["media_default"] != "" {
			t.Errorf("removed network still adopted: %+v", meta.Adopted)
		}
		if _, err := f.removePreview(t, false); !isCode(err, ErrCodeNoChanges) {
			t.Fatalf("second preview = %v, want %s", err, ErrCodeNoChanges)
		}
		if _, st := f.run(t); st.Outcome == nil || *st.Outcome != OutcomeApplied {
			t.Fatalf("apply after removal: %+v", st)
		}
	})
}

// SR-T-13: the largest removal loses no object in the audit log.
func TestStackRemoveAuditKeepsEveryObject(t *testing.T) {
	var objects []StackJobObject
	for kind, n := range map[string]int{StackObjectContainer: maxStackRemoveContainers, StackObjectNetwork: maxStackRemoveNetworks, StackObjectVolume: maxStackRemoveVolumes} {
		for i := range n {
			objects = append(objects, StackJobObject{Kind: kind, Name: fmt.Sprintf("%0250d", i), Result: StackObjectRemoved})
		}
	}
	base := AuditEvent{Operation: "stack_remove_end", Kind: KindStackRemove, Outcome: OutcomeRemoved, User: "anna", Name: testStackName}
	events := StackRemoveEndEvents(base, objects)
	total := 0
	for _, ev := range events {
		bounded := ev
		bounded.Bound()
		if len(bounded.Values) != len(ev.Values) || len(bounded.Paths) != len(ev.Paths) {
			t.Errorf("event truncated: %d of %d values", len(bounded.Values), len(ev.Values))
		}
		for key := range ev.Values {
			if strings.Contains(key, ".") {
				total++
			}
		}
	}
	if total != len(objects) {
		t.Errorf("objects in audit = %d, want %d", total, len(objects))
	}
}

// SR-T-14: an invalid or unknown version 6 journal changes nothing.
func TestStackRemoveJournalStrict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.s.jobs.crash = func(p string) bool { return p == "phase:stopping" }
		if _, err := f.remove(t, f.mustPreview(t, false).ConfirmNonce); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		journals := openStackJournals(t, f.s)
		if len(journals) != 1 {
			t.Fatalf("journals = %d", len(journals))
		}
		data, err := journals[0].encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseStackJournal(data); err != nil {
			t.Fatalf("own journal: %v", err)
		}
		for name, mod := range map[string]func(map[string]any){
			"phase":   func(m map[string]any) { m["phase"] = "new_started" },
			"intent":  func(m map[string]any) { m["intent"] = "create" },
			"kind":    func(m map[string]any) { m["kind"] = KindStack },
			"field":   func(m map[string]any) { m["services"] = []any{} },
			"volume":  func(m map[string]any) { m["volumes"] = []any{map[string]any{"name": "../x", "fingerprint": "a"}} },
			"version": func(m map[string]any) { m["version"] = 7 },
		} {
			var m map[string]any
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
			mod(m)
			bad, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ParseStackJournal(bad); err == nil {
				t.Errorf("%s accepted", name)
			}
		}
	})
}

func TestStackRemoveIntentNotWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		if os.Geteuid() == 0 {
			t.Skip("root ignores the directory mode")
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(f.s.StateDir, journalDirName), 0o700) })
		nonce := f.mustPreview(t, false).ConfirmNonce
		f.s.jobs.crash = func(p string) bool {
			if p == "phase:stopping" {
				if err := os.Chmod(filepath.Join(f.s.StateDir, journalDirName), 0o500); err != nil {
					t.Fatal(err)
				}
			}
			return false
		}
		if _, err := f.remove(t, nonce); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		if calls := f.writeCalls(); len(calls) != 0 {
			t.Errorf("calls without journal = %q", calls)
		}
	})
}

func FuzzDecodeStackRemovePreview(f *testing.F) {
	f.Add(`{"deleteVolumes":true}`)
	f.Add(`{"deleteVolumes":true}{}`)
	f.Fuzz(func(t *testing.T, body string) {
		req, err := DecodeStackRemovePreview(strings.NewReader(body))
		if (req == nil) == (err == nil) {
			t.Errorf("DecodeStackRemovePreview(%q) = %v, %v", body, req, err)
		}
	})
}

// runFailingStop runs a removal whose stop of db fails, so that app, already
// stopped, is started again. before runs right before that.
func (f *rmFixture) runFailingStop(t *testing.T, before func()) *StackJobStatus {
	t.Helper()
	nonce := f.mustPreview(t, false).ConfirmNonce
	f.s.jobs.crash = func(point string) bool {
		if point == "intent:stop:media-db-1" {
			if before != nil {
				before()
			}
			f.ae.setFail("stop", 1)
		}
		return false
	}
	id, err := f.remove(t, nonce)
	if err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	st, err := f.s.StackJobStatus(f.user, id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// makePrivileged is what a tightened policy rejects.
func (f *rmFixture) makePrivileged(t *testing.T, id string) {
	t.Helper()
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	doc, err := f.e.doc(id)
	if err != nil {
		t.Error(err)
		return
	}
	doc["HostConfig"].(map[string]any)["Privileged"] = true
	f.e.put(id, doc)
}

// The restart of a rollback is the checked start: a container the policy
// rejects stays stopped.
func TestStackRemoveRollbackUsesCheckedStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		app := f.ae.byService(t, "app")
		st := f.runFailingStop(t, func() { f.makePrivileged(t, app) })
		wantOutcome(t, st, OutcomeRemovePartial)
		if !slices.Contains(st.Notes, noteRestartFailed) {
			t.Errorf("notes = %v", st.Notes)
		}
		if v := f.ae.view(app); v == nil || v.State.Running {
			t.Errorf("rejected container started: %+v", v)
		}
		if slices.Contains(f.writeCalls(), "start "+app) {
			t.Errorf("calls = %q", f.writeCalls())
		}
		ev := f.a.find("checked_start")
		if len(ev) != 1 || ev[0].Outcome != ErrCodePolicy || ev[0].JobID != st.JobID || ev[0].Name != "media-app-1" ||
			ev[0].User != f.user || ev[0].TriggerUser != "" {
			t.Errorf("checked_start = %+v", ev)
		}
	})
}

func TestStackRemoveRecoveryCheckedStartAudit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.s.jobs.crash = func(p string) bool { return p == "intent:stop:media-db-1" }
		id, err := f.remove(t, f.mustPreview(t, false).ConfirmNonce)
		if err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		f.restart(t).recoverAll(t.Context())
		ev := f.a.find("checked_start")
		if len(ev) != 1 || ev[0].JobID != id || ev[0].Name != "media-app-1" || ev[0].User != "system" || ev[0].TriggerUser != f.user {
			t.Errorf("checked_start = %+v", ev)
		}
		rec := f.a.find("recover")
		if len(rec) != 1 {
			t.Fatalf("recover = %+v", rec)
		}
		if _, ok := rec[0].Values["deleteVolumes"]; ok || slices.Contains(rec[0].Paths, "deleteVolumes") {
			t.Errorf("recover claims deleteVolumes: %+v", rec[0])
		}
	})
}

// E3: a container of a known service is recreated only as its primary one.
func TestStackRemoveKeepsOneOffAndReplica(t *testing.T) {
	for name, labels := range map[string][2]string{"oneoff": {"True", "1"}, "replica": {"False", "2"}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRemoveFixture(t)
				id := f.add(1, "media-db-extra", "exited", map[string]string{composeProjectLabel: testStackName, composeServiceLabel: "db",
					"com.docker.compose.oneoff": labels[0], "com.docker.compose.container-number": labels[1]})
				p := f.mustPreview(t, false)
				i := slices.IndexFunc(p.Containers, func(c StackRemoveContainer) bool { return c.Name == "media-db-extra" })
				if i < 0 || p.Containers[i].Class != StackClassUnrelated {
					t.Fatalf("containers = %+v", p.Containers)
				}
				wantOutcome(t, f.removeRun(t, false), OutcomeRemoved)
				if _, ok := f.ae.containers[id]; !ok {
					t.Error("unrelated container removed")
				}
			})
		})
	}
}

// A container joining the network during the job keeps it.
func TestStackRemoveNetworkRecheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		network := f.ae.nets["media_default"].ID
		f.s.jobs.crash = func(point string) bool {
			if point == "intent:network_remove:media_default" {
				f.re.extra = []ContainerSummary{rmSummary(strings.Repeat("e", 64), map[string]string{"media_default": network})}
			}
			return false
		}
		st := f.removeRun(t, false)
		wantOutcome(t, st, OutcomeRemoved)
		if len(f.ae.nets) != 1 || objectResult(st, StackObjectNetwork, "media_default") != StackObjectKept ||
			slices.Contains(f.writeCalls(), "netremove "+network) {
			t.Errorf("network removed: %+v", st)
		}
	})
}

func TestStackRemoveUnreadableContainerList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.re.listFails = true
		p := f.mustPreview(t, true)
		for _, r := range slices.Concat(p.Networks, p.Volumes) {
			if r.Remove || r.Reason != StackKeepInUse {
				t.Errorf("resource = %+v", r)
			}
		}
		wantOutcome(t, f.removeRun(t, true), OutcomeRemoved)
		if len(f.ae.nets) != 1 || len(f.ae.vols) != 1 {
			t.Error("resource removed without the container list")
		}
	})
}

func TestStackRemoveUnreadableBackupList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		writeStackFixture(t, filepath.Join(f.s.StateDir, backupsFileName), "{")
		if _, err := f.removePreview(t, false); !isCode(err, ErrCodeStackStorage) {
			t.Errorf("preview = %v, want %s", err, ErrCodeStackStorage)
		}
	})
}

// The kind decides the recovery: an unknown one changes nothing.
func TestStackRemoveRecoveryUnknownKind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.s.jobs.crash = func(p string) bool { return p == "phase:stopping" }
		if _, err := f.remove(t, f.mustPreview(t, false).ConfirmNonce); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		journals := openStackJournals(t, f.s)
		if len(journals) != 1 {
			t.Fatalf("journals = %d", len(journals))
		}
		s2 := f.restart(t)
		journals[0].Kind = "stack_future"
		if s2.recoverStack(t.Context(), journals[0]) {
			t.Error("recoverStack reports Docker unavailable")
		}
		if calls := f.writeCalls(); len(calls) != 0 || len(openStackJournals(t, s2)) != 1 || len(f.a.find("recover")) != 0 {
			t.Errorf("unknown kind changed something: %q", calls)
		}
	})
}

func TestStackRemoveLockedContainer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		nonce := f.mustPreview(t, false).ConfirmNonce
		f.s.lockIDs(f.ae.byService(t, "db"))
		if _, err := f.remove(t, nonce); !isCode(err, ErrCodeEditInProgress) {
			t.Errorf("remove = %v, want %s", err, ErrCodeEditInProgress)
		}
		f.s.Wait()
		if calls := f.writeCalls(); len(calls) != 0 || len(openStackJournals(t, f.s)) != 0 {
			t.Errorf("calls = %q", calls)
		}
	})
}

// A call cut off by the shutdown is no failure of the removal.
func TestStackRemoveInterruptedDuringDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		f.e.onRemove = func(context.Context, string) error {
			f.s.Interrupt()
			return context.Canceled
		}
		st := f.removeRun(t, false)
		wantOutcome(t, st, OutcomeInterrupted)
		if meta := readStackMeta(t, f.s); meta.LastOutcome != OutcomeApplied || len(openStackJournals(t, f.s)) != 1 {
			t.Errorf("metadata = %+v", meta)
		}
	})
}

// §3: at most 48 containers, 8 networks and 32 volumes.
func TestStackRemoveLimits(t *testing.T) {
	labels := map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName, composeServiceLabel: "app"}
	containers := func(f *rmFixture, total int) {
		for i := len(f.ae.containers); i < total; i++ {
			f.add(i, fmt.Sprintf("media-app-%d", i+10), "exited", labels)
		}
	}
	networks := func(f *rmFixture, total int) {
		for i := len(f.ae.nets); i < total; i++ {
			name := fmt.Sprintf("media_net%d", i)
			f.ae.nets[name] = &StackNetworkInfo{ID: fmt.Sprintf("%064x", 0xabc000+i), Name: name, Labels: labels}
		}
	}
	volumes := func(f *rmFixture, total int) {
		for i := len(f.ae.vols); i < total; i++ {
			name := fmt.Sprintf("media_vol%d", i)
			f.ae.vols[name] = &VolumeInfo{Name: name, Labels: labels}
		}
	}
	for _, tt := range []struct {
		name string
		fill func(*rmFixture, int)
		max  int
	}{
		{"containers", containers, maxStackRemoveContainers},
		{"networks", networks, maxStackRemoveNetworks},
		{"volumes", volumes, maxStackRemoveVolumes},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRemoveFixture(t)
				tt.fill(f, tt.max)
				if _, err := f.removePreview(t, false); err != nil {
					t.Fatalf("at the limit: %v", err)
				}
				tt.fill(f, tt.max+1)
				if _, err := f.removePreview(t, false); !isCode(err, ErrCodeStackAmbiguous) {
					t.Errorf("above the limit = %v, want %s", err, ErrCodeStackAmbiguous)
				}
			})
		})
	}
}

func TestStackRemoveWarnings(t *testing.T) {
	for _, tt := range []struct {
		warning string
		change  func(*rmFixture, *testing.T)
	}{
		{WarnDraftDiffersDeployed, func(f *rmFixture, t *testing.T) { f.save(t, testStackYAML+"# changed\n") }},
		{WarnNetworkNamespace, func(f *rmFixture, t *testing.T) {
			other := rmSummary(strings.Repeat("e", 64), nil)
			other.HostConfig.NetworkMode = "container:" + f.ae.byService(t, "app")
			f.re.extra = []ContainerSummary{other}
		}},
		{WarnAnonymousVolumesOrphaned, func(f *rmFixture, t *testing.T) {
			id := f.ae.byService(t, "app")
			doc, err := f.ae.doc(id)
			if err != nil {
				t.Fatal(err)
			}
			doc["Mounts"] = []any{map[string]any{"Type": "volume", "Name": strings.Repeat("d", 64)}}
			f.ae.put(id, doc)
		}},
	} {
		t.Run(tt.warning, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRemoveFixture(t)
				if p := f.mustPreview(t, false); slices.Contains(p.Warnings, tt.warning) {
					t.Fatalf("warned without reason: %v", p.Warnings)
				}
				tt.change(f, t)
				if p := f.mustPreview(t, false); !slices.Contains(p.Warnings, tt.warning) {
					t.Errorf("warnings = %v", p.Warnings)
				}
			})
		})
	}
}

// §8: an imported stack keeps its volumes without the Dockpit label; both
// previews say so, and it can be discarded after the removal only.
func TestStackRemoveImportedThenDiscard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportedRemoveFixture(t)
		if _, err := f.s.PreviewStackDiscard(t.Context(), f.user, testStackName, testGrant); !isCode(err, ErrCodeStackDeployed) {
			t.Errorf("discard with containers = %v", err)
		}
		if p := f.mustPreview(t, false); !slices.Contains(p.Warnings, WarnImportedVolumesBlockName) {
			t.Errorf("remove warnings = %v", p.Warnings)
		}
		wantOutcome(t, f.removeRun(t, false), OutcomeRemoved)
		p, err := f.s.PreviewStackDiscard(t.Context(), f.user, testStackName, testGrant)
		if err != nil || !slices.Equal(p.Volumes, []string{"media_data"}) ||
			!slices.Equal(p.Warnings, []string{WarnImportedVolumesBlockName}) {
			t.Fatalf("discard preview = %+v, %v", p, err)
		}
		if _, err := f.s.DiscardStack(t.Context(), f.user, testStackName, testGrant,
			&ApplyRequest{ConfirmNonce: p.ConfirmNonce, ConfirmName: testStackName}); err != nil {
			t.Fatalf("discard: %v", err)
		}
		if len(f.ae.vols) != 1 {
			t.Error("discard removed a volume")
		}
	})
}

// A removed stack is not discardable while a container or network is left.
func TestStackDiscardBlockedByLeftovers(t *testing.T) {
	labels := map[string]string{composeProjectLabel: testStackName}
	for name, leave := range map[string]func(*rmFixture){
		"container": func(f *rmFixture) { f.add(1, "media-tool-1", "exited", labels) },
		"network": func(f *rmFixture) {
			f.ae.nets["media_left"] = &StackNetworkInfo{ID: strings.Repeat("7", 64), Name: "media_left", Labels: labels}
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRemoveFixture(t)
				wantOutcome(t, f.removeRun(t, false), OutcomeRemoved)
				leave(f)
				if _, err := f.s.PreviewStackDiscard(t.Context(), f.user, testStackName, testGrant); !isCode(err, ErrCodeStackDeployed) {
					t.Errorf("discard = %v, want %s", err, ErrCodeStackDeployed)
				}
			})
		})
	}
}

// External networks of other stacks stay also without deleteVolumes.
func TestStackRemoveForeignExternalNetwork(t *testing.T) {
	for _, deleteVolumes := range []bool{false, true} {
		for _, readable := range []bool{false, true} {
			t.Run(fmt.Sprintf("deleteVolumes=%v readable=%v", deleteVolumes, readable), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newRemoveFixture(t)
					saveTestStack(t, f.s, "other")
					parse := f.s.StackParse
					f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
						if name != "other" {
							return parse(ctx, raw, name)
						}
						if !readable {
							return nil, []StackFinding{{Code: "key_unsupported"}}, true
						}
						def, fs, ok := parse(ctx, raw, name)
						def.Networks = map[string]StackNetwork{"shared": {Name: "media_default", External: true}}
						def.Volumes = map[string]StackVolume{"shared": {Name: "media_data", External: true}}
						return def, fs, ok
					}
					p := f.mustPreview(t, deleteVolumes)
					network, volume := resource(p.Networks, "media_default"), resource(p.Volumes, "media_data")
					if !readable {
						if !network.Remove || !slices.Contains(p.Warnings, WarnReferencesUnchecked) ||
							!slices.Equal(p.UncheckedStacks, []string{"other"}) {
							t.Errorf("network = %+v, warnings = %v, unchecked = %v", network, p.Warnings, p.UncheckedStacks)
						}
						return
					}
					if network.Remove || network.Reason != StackKeepExternal {
						t.Errorf("network = %+v", network)
					}
					want := StackKeepChosen
					if deleteVolumes {
						want = StackKeepExternal
					}
					if volume.Remove || volume.Reason != want {
						t.Errorf("volume = %+v, want %s", volume, want)
					}
				})
			})
		}
	}
}

func TestStackRemoveAuditDuplicateNames(t *testing.T) {
	var objects []stackRemoveAuditObject
	for range 3 {
		objects = append(objects, stackRemoveAuditObject{Kind: StackObjectContainer})
	}
	events := stackRemoveEvents(AuditEvent{}, false, objects)
	if len(events) != 1 || len(events[0].Values) != 4 || len(events[0].Paths) != 4 {
		t.Errorf("events = %+v", events)
	}
}

func TestStackRemoveWorkingDirLineBreaks(t *testing.T) {
	for _, dir := range []string{"/a\u2028b", "/a\u2029b", "/a\nb"} {
		if got := boundWorkingDir(dir); got != "" {
			t.Errorf("boundWorkingDir(%q) = %q", dir, got)
		}
	}
}

func TestStackRemoveLongContainerNameIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRemoveFixture(t)
		var log bytes.Buffer
		f.s.Log = slog.New(slog.NewTextHandler(&log, nil))
		long := "media-" + strings.Repeat("x", 70)
		f.add(1, long, "exited", map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName})
		if _, err := f.removePreview(t, false); !isCode(err, ErrCodeStackAmbiguous) {
			t.Errorf("preview = %v", err)
		}
		if !strings.Contains(log.String(), long) {
			t.Errorf("log = %s", log.String())
		}
	})
}
