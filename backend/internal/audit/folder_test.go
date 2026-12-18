package audit

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"testing"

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
