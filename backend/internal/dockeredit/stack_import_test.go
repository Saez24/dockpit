package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestImportStackAdoptsWithoutChangingDocker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		calls := f.ae.callLog()
		old := f.ae.byService(t, "app")
		network := f.ae.nets["media_default"]
		volume := f.ae.vols["media_data"]

		var err error
		f.rev, _, err = f.s.ImportStack(t.Context(), f.user, testStackName, testStackYAML)
		if err != nil {
			t.Fatalf("ImportStack() = %v", err)
		}
		if got := f.ae.callLog(); !slices.Equal(got, calls) {
			t.Errorf("Docker write calls on import = %v", got[len(calls):])
		}
		status, err := f.s.StatusStack(t.Context(), testStackName)
		if err != nil || !status.Imported || status.Deployed || len(status.Services) != 2 || status.Services[0].State != "running" {
			t.Errorf("status after import = %+v, %v", status, err)
		}
		if _, err := f.s.PreviewStackDiscard(t.Context(), f.user, testStackName, testGrant); !isCode(err, ErrCodeStackDeployed) {
			t.Errorf("discard preview on adopted stack = %v, want %s", err, ErrCodeStackDeployed)
		}
		preview, err := f.s.PreviewStack(t.Context(), f.user, testGrant, testStackName,
			&StackPreviewRequest{Revision: f.rev, WaitSeconds: 30, KeepBackup: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(preview.NetworksCreated) != 0 || len(preview.VolumesCreated) != 0 ||
			len(preview.Services) != 2 || preview.Services[1].Action != StackActionReplace || preview.Services[1].OldID != old {
			t.Errorf("unexpected import apply plan: %+v", preview)
		}
		id, _, err := f.apply(t, preview.ConfirmNonce)
		if err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		job, err := f.s.StackJobStatus(f.user, id)
		if err != nil || job.Outcome == nil || *job.Outcome != OutcomeApplied {
			t.Fatalf("adopted apply outcome = %+v, %v", job, err)
		}
		if f.ae.nets["media_default"] != network || f.ae.vols["media_data"] != volume {
			t.Error("existing stack resources changed")
		}
		status, err = f.s.StatusStack(t.Context(), testStackName)
		if err != nil || !status.Imported || !status.Deployed || len(status.Services) != 2 {
			t.Errorf("status after adopted deploy = %+v, %v", status, err)
		}
		if _, err := f.preview(t); !isCode(err, ErrCodeNoChanges) {
			t.Errorf("post-apply preview with kept foreign backups = %v, want %s", err, ErrCodeNoChanges)
		}
	})
}

func TestImportStackRejectsChangedVolumeIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		var err error
		f.rev, _, err = f.s.ImportStack(t.Context(), f.user, testStackName, testStackYAML)
		if err != nil {
			t.Fatal(err)
		}
		volume := f.ae.vols["media_data"]
		volume.CreatedAt = "2026-12-03T11:00:00Z"
		if _, err := f.preview(t); !isCode(err, ErrCodeStackInvalid) {
			t.Errorf("changed volume preview = %v, want %s", err, ErrCodeStackInvalid)
		}
		delete(f.ae.vols, "media_data")
		if _, err := f.preview(t); !isCode(err, ErrCodeStackInvalid) {
			t.Errorf("missing volume preview = %v, want %s", err, ErrCodeStackInvalid)
		}
	})
}

func TestImportStackRejectsUnsupportedPredecessor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		id := f.ae.byService(t, "app")
		doc, err := f.ae.doc(id)
		if err != nil {
			t.Fatal(err)
		}
		host := doc["HostConfig"].(map[string]any)
		host["MaskedPaths"] = append(slices.Clone(maskedPathsV28), "/extra")
		f.ae.put(id, doc)

		if _, _, err := f.s.ImportStack(t.Context(), f.user, testStackName, testStackYAML); !isCode(err, ErrCodeStackUnsupported) {
			t.Errorf("import with custom masked paths = %v, want %s", err, ErrCodeStackUnsupported)
		}
		if _, err := f.s.GetStack(testStackName); !isCode(err, ErrCodeStackNotFound) {
			t.Errorf("metadata after rejected import = %v, want %s", err, ErrCodeStackNotFound)
		}
	})
}

func TestImportStackClassifiesUnusableImageInspect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		f.e.images["jellyfin/jellyfin:10.10"] = []byte("{")
		if _, _, err := f.s.ImportStack(t.Context(), f.user, testStackName, testStackYAML); !isCode(err, ErrCodeStackUnsupported) {
			t.Errorf("import with unusable image inspect = %v, want %s", err, ErrCodeStackUnsupported)
		}
	})
}

// newImportFixture runs one native deployment to seed a consistent set of
// fake engine objects, then removes the Dockpit state and ownership labels.
func newImportFixture(t *testing.T) *applyFixture {
	t.Helper()
	f := newApplyFixture(t)
	if _, st := f.run(t); st.Outcome == nil || *st.Outcome != OutcomeApplied {
		t.Fatalf("prepare foreign project: %+v", st)
	}
	for id := range f.ae.containers {
		doc, err := f.ae.doc(id)
		if err != nil {
			t.Fatal(err)
		}
		labels, _ := doc["Config"].(map[string]any)["Labels"].(map[string]any)
		if labels[composeProjectLabel] != testStackName {
			continue
		}
		delete(labels, dockpitStackLabel)
		delete(labels, JobLabel)
		labels[composeHashLabel] = strings.Repeat("a", 64)
		labels["com.docker.compose.project.working_dir"] = "/etc"
		labels["com.docker.compose.project.config_files"] = "/etc/shadow"
		config := doc["Config"].(map[string]any)
		config["WorkingDir"] = "/"
		host := doc["HostConfig"].(map[string]any)
		host["LogConfig"] = map[string]any{"Type": "json-file"}
		host["MaskedPaths"] = maskedPathsV28
		host["ReadonlyPaths"] = defaultReadonlyPaths
		f.ae.put(id, doc)
	}
	network := f.ae.nets["media_default"]
	delete(network.Labels, dockpitStackLabel)
	delete(network.Labels, JobLabel)
	volume := f.ae.vols["media_data"]
	delete(volume.Labels, dockpitStackLabel)
	volume.CreatedAt, volume.Mountpoint, volume.Scope = "2026-12-03T10:00:00Z", "/var/lib/docker/volumes/media_data/_data", "local"
	if err := f.s.stacks.root.RemoveAll(testStackName); err != nil {
		t.Fatal(err)
	}
	f.s.stackList.invalidate()
	return f
}

func TestImportStackPinsRuntimeConfiguration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		const input = "raw Compose with external context"
		parse := f.s.StackParse
		f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
			if string(raw) == input {
				return nil, []StackFinding{{Code: "key_unsupported", Path: "services.app.env_file"}}, true
			}
			return parse(ctx, raw, name)
		}
		id := f.ae.byService(t, "app")
		f.s.StackPrepareImported = func(_ context.Context, _ []byte, _ string, live map[string]*Inspect, _ ProjectEnvReader) ([]byte, []StackEnvFile, []StackFinding) {
			if live["app"] == nil || live["app"].ID != id {
				t.Fatal("no verified snapshot for the matched service")
			}
			doc, err := f.ae.doc(id)
			if err != nil {
				t.Fatal(err)
			}
			doc["Config"].(map[string]any)["Env"] = []string{"MODE=changed"}
			f.ae.put(id, doc)
			return []byte(testStackYAML), nil, nil
		}
		if _, _, err := f.s.ImportStack(t.Context(), f.user, testStackName, input); !isCode(err, ErrCodeConflict) {
			t.Fatalf("ImportStack() = %v, want %s", err, ErrCodeConflict)
		}
		if _, err := f.s.GetStack(testStackName); !isCode(err, ErrCodeStackNotFound) {
			t.Fatalf("GetStack() = %v, want %s after import conflict", err, ErrCodeStackNotFound)
		}
	})
}

func TestImportStackPassesHostEnvReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		const input = "raw Compose with external context"
		parse := f.s.StackParse
		f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
			if string(raw) == input {
				return nil, []StackFinding{{Code: "bind_relative", Path: "services.app.volumes[0]"}}, true
			}
			return parse(ctx, raw, name)
		}
		marker := errors.New("marker")
		f.s.StackReadHostEnv = func(context.Context, string, string, string) (HostEnvFile, error) { return HostEnvFile{}, marker }
		var gotReader bool
		f.s.StackPrepareImported = func(ctx context.Context, _ []byte, _ string, _ map[string]*Inspect, read ProjectEnvReader) ([]byte, []StackEnvFile, []StackFinding) {
			_, err := read(ctx, "/x", "a.env")
			gotReader = errors.Is(err, marker)
			return nil, nil, []StackFinding{{Code: "required_missing", Path: "services.app.env_file[0]"}}
		}
		if _, _, err := f.s.ImportStack(t.Context(), f.user, testStackName, input); err != nil && !gotReader {
			t.Fatalf("ImportStack() = %v", err)
		}
		if !gotReader {
			t.Fatal("StackPrepareImported did not receive Service.StackReadHostEnv")
		}
	})
}

func TestImportStackAuditsHostEnvFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		const input = "raw Compose with external context"
		parse := f.s.StackParse
		f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
			if string(raw) == input {
				return nil, []StackFinding{{Code: "bind_relative", Path: "services.app.volumes[0]"}}, true
			}
			return parse(ctx, raw, name)
		}
		f.s.StackReadHostEnv = func(_ context.Context, _, _, rel string) (HostEnvFile, error) {
			switch rel {
			case "missing.env":
				return HostEnvFile{}, ErrHostEnvMissing
			case "../outside.env":
				return HostEnvFile{}, ErrHostEnvOutside
			case "../ui/folder-only.env":
				// A file from a release made in the web UI.
				return HostEnvFile{Contents: "TOKEN=secret-sentinel\n", Name: path.Base(rel), Secret: true, FolderID: "folder-a"}, nil
			}
			// Name is relative to the directory the reader found the file in.
			return HostEnvFile{Contents: "TOKEN=secret-sentinel\n", Name: path.Base(rel), Secret: strings.HasPrefix(rel, "../secrets/")}, nil
		}
		f.s.StackPrepareImported = func(ctx context.Context, _ []byte, _ string, _ map[string]*Inspect, read ProjectEnvReader) ([]byte, []StackEnvFile, []StackFinding) {
			for _, rel := range []string{"a.env", "missing.env", "sub/b.env", "../outside.env", "../secrets/c.env", "../ui/folder-only.env"} {
				_, _ = read(ctx, "/p", rel)
			}
			return nil, nil, []StackFinding{{Code: "invalid_value", Path: "services.app.env_file[0]"}}
		}
		ev := &AuditEvent{Operation: "stack_import"}
		if _, err := f.s.ImportStackAudited(t.Context(), f.user, testStackName, input, ev); err == nil {
			t.Fatal("ImportStackAudited() succeeded, want a stack_invalid error")
		}
		ev.Bound()
		if want := []string{"a.env", "b.env", "c.env"}; !slices.Equal(ev.EnvFiles, want) {
			t.Errorf("EnvFiles = %v, want %v (successful reads, names relative to their directory)", ev.EnvFiles, want)
		}
		if ev.EnvFilesSecret != 2 {
			t.Errorf("EnvFilesSecret = %d, want 2 (a count, no path)", ev.EnvFilesSecret)
		}
		if ev.EnvFilesUI != 1 || !slices.Equal(ev.EnvFolderIDs, []string{"folder-a"}) || ev.EnvFilesDropped != 0 {
			t.Errorf("EnvFilesUI = %d, EnvFolderIDs = %v, EnvFilesDropped = %d, want 1, [folder-a] and 0",
				ev.EnvFilesUI, ev.EnvFolderIDs, ev.EnvFilesDropped)
		}
		if ev.EnvFilesRejected != 2 {
			t.Errorf("EnvFilesRejected = %d, want 2 (missing and outside)", ev.EnvFilesRejected)
		}
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("Marshal(ev) = %v", err)
		}
		if strings.Contains(string(b), "secret-sentinel") || strings.Contains(string(b), `"/p`) {
			t.Errorf("audit event leaks contents or the project directory: %s", b)
		}
		// Spec stack-folders §11: of a UI release only count and folder id.
		if strings.Contains(string(b), "folder-only") {
			t.Errorf("audit event names a file of a UI release: %s", b)
		}
	})
}

func TestImportStackRejectsWorkingDirLabelFromImage(t *testing.T) {
	tests := []struct {
		name   string
		images func(f *applyFixture)
	}{
		{"image carries the label", func(f *applyFixture) {
			for ref, raw := range f.e.images {
				var doc map[string]any
				if json.Unmarshal(raw, &doc) != nil {
					continue
				}
				cfg, _ := doc["Config"].(map[string]any)
				if cfg == nil {
					cfg = map[string]any{}
					doc["Config"] = cfg
				}
				cfg["Labels"] = map[string]any{composeWorkingDirLabel: "/etc"}
				f.e.images[ref], _ = json.Marshal(doc)
			}
		}},
		{"image cannot be inspected", func(f *applyFixture) { clear(f.e.images) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newImportFixture(t)
				const input = "raw Compose with external context"
				parse := f.s.StackParse
				f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
					if string(raw) == input {
						return nil, []StackFinding{{Code: "bind_relative", Path: "services.app.volumes[0]"}}, true
					}
					return parse(ctx, raw, name)
				}
				f.s.StackPrepareImported = func(context.Context, []byte, string, map[string]*Inspect, ProjectEnvReader) ([]byte, []StackEnvFile, []StackFinding) {
					t.Error("StackPrepareImported ran although the label is not trustworthy")
					return nil, nil, nil
				}
				tt.images(f)
				if _, _, err := f.s.ImportStack(t.Context(), f.user, testStackName, input); !isCode(err, ErrCodeStackAmbiguous) {
					t.Fatalf("ImportStack() = %v, want %s", err, ErrCodeStackAmbiguous)
				}
			})
		})
	}
}
