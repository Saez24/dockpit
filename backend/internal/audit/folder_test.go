package audit

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/secretfolder"
)

// SF-T-18: a folder event has exactly the fields of spec §11.
func TestHelperFolderFields(t *testing.T) {
	var buf bytes.Buffer
	New(&buf).HelperFolder(secretfolder.AuditEvent{Operation: "revoke", Outcome: "success", User: "bob",
		RequestID: "r", Path: "a", ID: "0123456789abcdef", Owner: "alice", OwnerUID: 1000})
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"audit", "changed", "codes", "create", "created", "fix", "id", "outcome", "owner", "owner_uid",
		"path", "request_id", "rolled_back", "time", "user"}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
		t.Errorf("fields = %v, want %v", keys, want)
	}
	if got["audit"] != "helper_docker_stack_folder_revoke" || got["user"] != "bob" || got["owner"] != "alice" {
		t.Errorf("event = %v", got)
	}
}

// unit_stopped appears only if the folder unit ran.
func TestHelperFolderUnitStopped(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		var buf bytes.Buffer
		New(&buf).HelperFolder(secretfolder.AuditEvent{Operation: "apply", UnitStopped: &stopped})
		var got map[string]any
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["unit_stopped"] != stopped {
			t.Errorf("unit_stopped = %v, want %v", got["unit_stopped"], stopped)
		}
	}
}

// SF-T-18: every event of spec §11, from the helper and from dockpitd, has the
// same fields; unit_stopped and reason only where there is something to say.
// dockpitd adds the client address, as on all of its events.
func TestFolderEventFields(t *testing.T) {
	stopped := true
	fields := []string{"audit", "changed", "codes", "create", "created", "fix", "id", "outcome", "owner", "owner_uid",
		"path", "request_id", "rolled_back", "time", "user"}
	for _, c := range []struct {
		op    string
		ev    secretfolder.AuditEvent
		extra []string
	}{
		{secretfolder.OpPreview, secretfolder.AuditEvent{}, nil},
		{secretfolder.OpApplyStart, secretfolder.AuditEvent{}, nil},
		{secretfolder.OpApply, secretfolder.AuditEvent{UnitStopped: &stopped, Reason: secretfolder.AbortTimeout},
			[]string{"reason", "unit_stopped"}},
		{secretfolder.OpRevokePreview, secretfolder.AuditEvent{}, nil},
		{secretfolder.OpRevoke, secretfolder.AuditEvent{}, nil},
		{secretfolder.OpDenied, secretfolder.AuditEvent{}, nil},
		{secretfolder.OpApplyInterrupted, secretfolder.AuditEvent{}, nil},
		{secretfolder.OpStoreRejected, secretfolder.AuditEvent{Reason: secretfolder.ReasonPendingInvalid}, []string{"reason"}},
		{secretfolder.OpReleaseInactive, secretfolder.AuditEvent{Reason: secretfolder.ReasonSwitchOff}, []string{"reason"}},
	} {
		c.ev.Operation = c.op
		for _, sink := range []struct {
			name, event string
			extra       []string
			write       func(*Logger)
		}{
			{"helper", "helper_docker_stack_folder_" + c.op, nil, func(l *Logger) { l.HelperFolder(c.ev) }},
			{"dockpitd", "docker_stack_folder_" + c.op, []string{"ip"},
				func(l *Logger) { l.Folder(httptest.NewRequest("POST", "/", nil), c.ev) }},
		} {
			var buf bytes.Buffer
			sink.write(New(&buf))
			var got map[string]any
			if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			want := slices.Sorted(slices.Values(slices.Concat(fields, c.extra, sink.extra)))
			if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
				t.Errorf("%s %s: fields = %v, want %v", sink.name, c.op, keys, want)
			}
			if got["audit"] != sink.event {
				t.Errorf("%s %s: audit = %v", sink.name, c.op, got["audit"])
			}
		}
	}
}

// §11: a stack import names the number of files read from UI releases and the
// IDs of those folders, nothing else about them.
func TestStackImportFolderFields(t *testing.T) {
	for n, want := range map[int][]string{0: nil, 2: {"env_files_ui", "env_folder_ids"}} {
		ev := dockeredit.AuditEvent{Kind: dockeredit.KindStack, Operation: "stack_import", EnvFilesUI: n}
		if n > 0 {
			ev.EnvFolderIDs = []string{"0123456789abcdef"}
		}
		var buf bytes.Buffer
		New(&buf).HelperEdit(ev)
		var got map[string]any
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		var folder []string
		for _, k := range slices.Sorted(maps.Keys(got)) {
			if strings.Contains(k, "folder") || k == "env_files_ui" {
				folder = append(folder, k)
			}
		}
		if !slices.Equal(folder, want) {
			t.Errorf("%d files: fields = %v, want %v", n, folder, want)
		}
	}
}
