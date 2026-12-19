package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/reqinfo"
)

// worstEditEvent returns an edit event with every list and scalar far
// beyond its limit, filled with characters that the JSON encoders escape
// to 6 bytes (\u00XX).
func worstEditEvent() dockeredit.AuditEvent {
	heavy := func(tag string, n int) string { return tag + strings.Repeat("\x01<", n)[:n-len(tag)] }
	big := strings.Repeat("\x1f", 4096)
	ev := dockeredit.AuditEvent{
		Operation: big, Outcome: big, User: big, ContainerID: big, NewID: big, JobID: big,
		BackupName: big, TriggerUser: big, Step: big, Note: big, DurationMS: -1 << 63,
		Name: big, ImageOld: big, ImageNew: big, ImageIDOld: big, ImageIDNew: big,
		Kind: big, DuplicateOfClaimed: big, Action: big, Severity: big,
		Values:       map[string][2]string{},
		PathsDropped: 1 << 62, CodesDropped: 1 << 62, AdjustmentsDropped: 1 << 62,
		ValuesDropped: 1 << 62,
	}
	for i := range dockeredit.MaxAuditPaths + 10 {
		p := heavy(fmt.Sprintf("ports[%d]", i), 1024)
		ev.Paths = append(ev.Paths, p)
		ev.Values[p] = [2]string{big, big}
	}
	for i := range dockeredit.MaxAuditCodes + 10 {
		ev.Codes = append(ev.Codes, heavy(fmt.Sprintf("c%d", i), 256))
	}
	for i := range dockeredit.MaxAuditAdjustments + 10 {
		ev.AdjustmentPaths = append(ev.AdjustmentPaths, heavy(fmt.Sprintf("devices[%d]", i), 1024))
	}
	for i := range dockeredit.MaxAuditPaths + 10 {
		ev.Mounts = append(ev.Mounts, dockeredit.AuditMount{Kind: big, Source: heavy(fmt.Sprintf("/s%d", i), 1024), Target: heavy(fmt.Sprintf("/t%d", i), 1024)})
	}
	ev.MountsDropped = 1 << 62
	return ev
}

// editLine is the decoded part of an edit audit line the tests check.
type editLine struct {
	Audit     string               `json:"audit"`
	Name      string               `json:"name"`
	Paths     []string             `json:"paths"`
	Values    map[string][2]string `json:"values"`
	Codes     []string             `json:"codes"`
	Truncated *bool                `json:"truncated"`
}

// sinks writes ev with both edit sinks and returns their lines.
func sinks(t *testing.T, ev dockeredit.AuditEvent) map[string][]byte {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/docker/containers/x/edit/preview", nil)
	r = r.WithContext(reqinfo.With(r.Context(), reqinfo.NewID(), netip.MustParseAddr("192.0.2.1")))
	out := map[string][]byte{}
	for name, write := range map[string]func(*Logger){
		"Edit":       func(l *Logger) { l.Edit(r, ev) },
		"HelperEdit": func(l *Logger) { l.HelperEdit(ev) },
	} {
		var buf bytes.Buffer
		write(New(&buf))
		if n := strings.Count(buf.String(), "\n"); n != 1 {
			t.Fatalf("%s wrote %d lines, want 1", name, n)
		}
		out[name] = buf.Bytes()
	}
	return out
}

// TestEditWorstCaseLine checks A3 against the real sinks: the worst-case
// event encodes to one line of at most MaxAuditEventBytes, marked
// truncated, with all bounded codes intact.
func TestEditWorstCaseLine(t *testing.T) {
	ev := worstEditEvent()
	bounded := ev
	bounded.Bound()
	for name, line := range sinks(t, ev) {
		t.Run(name, func(t *testing.T) {
			t.Logf("line = %d bytes", len(line))
			if len(line) > dockeredit.MaxAuditEventBytes {
				t.Errorf("line = %d bytes, want <= %d", len(line), dockeredit.MaxAuditEventBytes)
			}
			var got editLine
			if err := json.Unmarshal(line, &got); err != nil {
				t.Fatalf("line is not JSON: %v", err)
			}
			if got.Truncated == nil || !*got.Truncated {
				t.Error("truncated missing or false")
			}
			if len(got.Codes) != dockeredit.MaxAuditCodes || !slices.Equal(got.Codes, bounded.Codes) {
				t.Errorf("codes = %d entries, want the %d bounded codes", len(got.Codes), dockeredit.MaxAuditCodes)
			}
			if got.Name != bounded.Name || got.Name == "" {
				t.Error("name not kept at its limit")
			}
		})
	}
}

// TestEditLineOverhead checks that the fixed part of a line (time, event
// name, request ID, field names, counters at their maximum, duration)
// stays below the 1 KiB that Bound reserves for it.
func TestEditLineOverhead(t *testing.T) {
	ev := dockeredit.AuditEvent{
		PathsDropped: 1 << 62, CodesDropped: 1 << 62, AdjustmentsDropped: 1 << 62,
		ValuesDropped: 1 << 62, DurationMS: -1 << 63, Truncated: true, MountsDropped: 1 << 62,
	}
	for name, line := range sinks(t, ev) {
		// Bound counts the empty strings and null lists itself; 400 bytes
		// is far beyond that.
		if len(line) > 1<<10-400 {
			t.Errorf("%s: empty event line = %d bytes, want <= %d", name, len(line), 1<<10-400)
		}
	}
}

// TestEditSmallEvent checks that an ordinary event is logged unchanged and
// marked truncated=false.
func TestEditSmallEvent(t *testing.T) {
	ev := dockeredit.AuditEvent{
		Operation: "preview", Outcome: "success", User: "admin", Name: "web",
		Paths:  []string{"image", "ports[80/tcp]", "env.TOKEN"},
		Values: map[string][2]string{"image": {"nginx:1.27", "nginx:1.28"}},
		Codes:  []string{"host_network"},
	}
	for name, line := range sinks(t, ev) {
		var got editLine
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatalf("%s: line is not JSON: %v", name, err)
		}
		if got.Truncated == nil || *got.Truncated {
			t.Errorf("%s: truncated = %v, want false", name, got.Truncated)
		}
		if !slices.Equal(got.Paths, ev.Paths) || !slices.Equal(got.Codes, ev.Codes) || got.Values["image"] != ev.Values["image"] || len(got.Values) != 1 {
			t.Errorf("%s: event changed: %+v", name, got)
		}
		if want := map[string]string{"Edit": "docker_edit_preview", "HelperEdit": "helper_docker_edit_preview"}[name]; got.Audit != want {
			t.Errorf("%s: audit = %q, want %q", name, got.Audit, want)
		}
	}
}

// TestEditValuesDropped checks A3-2 in both sinks: values_dropped carries
// the received counter plus the values Bound drops, and is left out when
// nothing was dropped.
func TestEditValuesDropped(t *testing.T) {
	paths := make([]string, 0, dockeredit.MaxAuditPaths+1)
	for i := range dockeredit.MaxAuditPaths + 1 {
		paths = append(paths, fmt.Sprintf("ports[%d/tcp]", i))
	}
	tests := []struct {
		name string
		ev   dockeredit.AuditEvent
		want int // 0: key absent
	}{
		{"nothing dropped", dockeredit.AuditEvent{Operation: "preview", Paths: []string{"image"},
			Values: map[string][2]string{"image": {"a", "b"}}}, 0},
		{"received", dockeredit.AuditEvent{Operation: "preview", ValuesDropped: 4}, 4},
		{"received plus local", dockeredit.AuditEvent{Operation: "preview", Paths: paths, ValuesDropped: 4,
			Values: map[string][2]string{paths[dockeredit.MaxAuditPaths]: {"a", "b"}}}, 5},
		{"saturated", dockeredit.AuditEvent{Operation: "preview", ValuesDropped: 1 << 62}, 1 << 20},
	}
	for _, tt := range tests {
		for name, line := range sinks(t, tt.ev) {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				var got map[string]any
				if err := json.Unmarshal(line, &got); err != nil {
					t.Fatalf("line is not JSON: %v", err)
				}
				n, ok := got["values_dropped"]
				switch {
				case tt.want == 0 && ok:
					t.Errorf("values_dropped = %v, want absent", n)
				case tt.want != 0 && n != float64(tt.want):
					t.Errorf("values_dropped = %v, want %d", n, tt.want)
				}
			})
		}
	}
}

// TestEditCreateEvent checks the create naming of both sinks, the kind
// attribute and the unverified duplicate claim (container-create spec §4,
// §6.2, S-1), and that edit lines carry neither.
func TestEditCreateEvent(t *testing.T) {
	id := strings.Repeat("a", 64)
	ev := dockeredit.AuditEvent{Operation: "create_apply_start", Kind: dockeredit.KindCreate, Outcome: "success", User: "admin",
		Name: "web-2", DuplicateOfClaimed: id}
	for name, line := range sinks(t, ev) {
		var got map[string]any
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatalf("%s: line is not JSON: %v", name, err)
		}
		want := map[string]string{"Edit": "docker_create_apply_start", "HelperEdit": "helper_docker_create_apply_start"}[name]
		if got["audit"] != want || got["kind"] != "create" || got["duplicate_of_claimed"] != id || got["duplicate_of_verified"] != false {
			t.Errorf("%s: line = %s", name, line)
		}
	}
	ev = dockeredit.AuditEvent{Operation: "recover", Kind: dockeredit.KindCreate, Outcome: "applied", User: "system"}
	for name, line := range sinks(t, ev) {
		var got map[string]any
		json.Unmarshal(line, &got)
		if want := map[string]string{"Edit": "docker_edit_recover", "HelperEdit": "helper_docker_edit_recover"}[name]; got["audit"] != want || got["kind"] != "create" {
			t.Errorf("%s: line = %s", name, line)
		}
	}
	for name, line := range sinks(t, dockeredit.AuditEvent{Operation: "preview", Outcome: "success"}) {
		if strings.Contains(string(line), `"kind"`) || strings.Contains(string(line), "duplicate_of") {
			t.Errorf("%s: edit line carries create fields: %s", name, line)
		}
	}
}

// TestEditEventNames covers the existing audit names (RM-13) and the stack operations.
func TestEditEventNames(t *testing.T) {
	tests := []struct {
		op, kind, web, helper string
	}{
		{"inspect", "", "docker_edit_inspect", "helper_docker_edit_inspect"},
		{"preview", "", "docker_edit_preview", "helper_docker_edit_preview"},
		{"apply_start", "", "docker_edit_apply_start", "helper_docker_edit_apply_start"},
		{"apply_end", "", "docker_edit_apply_end", "helper_docker_edit_apply_end"},
		{"status", "", "docker_edit_status", "helper_docker_edit_status"},
		{"recover", "", "docker_edit_recover", "helper_docker_edit_recover"},
		{"backup_cleanup", "", "docker_edit_backup_cleanup", "helper_docker_edit_backup_cleanup"},
		{"locked", "", "docker_edit_locked", "helper_docker_edit_locked"},
		{"create_preview", "create", "docker_create_preview", "helper_docker_create_preview"},
		{"create_apply_start", "create", "docker_create_apply_start", "helper_docker_create_apply_start"},
		{"create_apply_end", "create", "docker_create_apply_end", "helper_docker_create_apply_end"},
		{"checked_start", "", "docker_checked_start", "helper_docker_checked_start"},
		{"remove_preview", "remove", "docker_remove_preview", "helper_docker_remove_preview"},
		{"remove_start", "remove", "docker_remove_start", "helper_docker_remove_start"},
		{"remove", "remove", "docker_remove", "helper_docker_remove"},
		{"stack_get", "stack", "docker_stack_get", "helper_docker_stack_get"},
		{"stack_save", "stack", "docker_stack_save", "helper_docker_stack_save"},
		{"stack_discard_preview", "stack", "docker_stack_discard_preview", "helper_docker_stack_discard_preview"},
		{"stack_discard", "stack", "docker_stack_discard", "helper_docker_stack_discard"},
		{"recover", "stack", "docker_stack_recover", "helper_docker_stack_recover"},
		{"denied", "stack", "docker_stack_denied", "helper_docker_stack_denied"},
		// dockpitd's stack events (stack spec §16).
		{"get", "stack", "docker_stack_get", "helper_docker_stack_get"},
		{"save", "stack", "docker_stack_save", "helper_docker_stack_save"},
		{"validate", "stack", "docker_stack_validate", "helper_docker_stack_validate"},
		{"preview", "stack", "docker_stack_preview", "helper_docker_stack_preview"},
		{"apply_start", "stack", "docker_stack_apply_start", "helper_docker_stack_apply_start"},
		{"apply_end", "stack", "docker_stack_apply_end", "helper_docker_stack_apply_end"},
		{"discard_preview", "stack", "docker_stack_discard_preview", "helper_docker_stack_discard_preview"},
		{"discard", "stack", "docker_stack_discard", "helper_docker_stack_discard"},
		{"stack_update_preview", "stack_update", "docker_stack_update_preview", "helper_docker_stack_update_preview"},
		{"stack_update_apply_start", "stack_update", "docker_stack_update_apply_start", "helper_docker_stack_update_apply_start"},
		{"stack_update_apply_end", "stack_update", "docker_stack_update_apply_end", "helper_docker_stack_update_apply_end"},
		{"update_preview", "stack_update", "docker_stack_update_preview", "helper_docker_stack_update_preview"},
		{"recover", "stack_update", "docker_stack_update_recover", "helper_docker_stack_update_recover"},
	}
	for _, tt := range tests {
		lines := sinks(t, dockeredit.AuditEvent{Operation: tt.op, Kind: tt.kind, Outcome: "success"})
		for sink, want := range map[string]string{"Edit": tt.web, "HelperEdit": tt.helper} {
			var got struct {
				Audit string `json:"audit"`
				Kind  string `json:"kind"`
			}
			if err := json.Unmarshal(lines[sink], &got); err != nil {
				t.Fatal(err)
			}
			if got.Audit != want || got.Kind != tt.kind {
				t.Errorf("%s(%s) = %q kind %q, want %q kind %q", sink, tt.op, got.Audit, got.Kind, want, tt.kind)
			}
		}
	}
}

// TestRemoveEventFields covers RM-17 and the note of the web sink: mounts
// are structured and bounded, edit lines without mounts or note keep their
// fields.
func TestRemoveEventFields(t *testing.T) {
	ev := dockeredit.AuditEvent{Operation: "remove", Kind: "remove", Outcome: "removed", Note: "verified_after_timeout",
		Mounts: []dockeredit.AuditMount{{Kind: "bind", Source: "/srv/media", Target: "/media"}, {Kind: "anon", Source: strings.Repeat("7", 64), Target: "/cache"}}}
	for sink, line := range sinks(t, ev) {
		var got struct {
			Mounts []dockeredit.AuditMount `json:"mounts"`
			Note   string                  `json:"note"`
		}
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Mounts, ev.Mounts) || got.Note != ev.Note {
			t.Errorf("%s: mounts %+v note %q", sink, got.Mounts, got.Note)
		}
	}
	for sink, line := range sinks(t, dockeredit.AuditEvent{Operation: "preview", Outcome: "success"}) {
		if strings.Contains(string(line), `"mounts"`) || (sink == "Edit" && strings.Contains(string(line), `"note"`)) {
			t.Errorf("%s: new fields on an edit line: %s", sink, line)
		}
	}
}

// TestStackEventFields covers the helper request ID and revision fields from §16.
func TestStackEventFields(t *testing.T) {
	ev := dockeredit.AuditEvent{
		Operation: "stack_save", Kind: dockeredit.KindStack, Outcome: "success",
		Name: "media", User: "anna", RequestID: "request-1",
		Revision: strings.Repeat("a", 43), DeployedRevision: strings.Repeat("b", 43),
	}
	line := sinks(t, ev)["HelperEdit"]
	var got map[string]any
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"audit": "helper_docker_stack_save", "kind": "stack", "outcome": "success",
		"name": ev.Name, "request_id": ev.RequestID,
		"revision": ev.Revision, "deployed_revision": ev.DeployedRevision,
	} {
		if got[key] != want {
			t.Errorf("helper audit %s = %q, want %q", key, got[key], want)
		}
	}
}

// TestStackStepOnlyOnStackEvents: the web sink writes step for stack
// events (apply_end, stack spec §16) and leaves edit lines unchanged.
func TestStackStepOnlyOnStackEvents(t *testing.T) {
	for _, tt := range []struct {
		kind string
		want bool
	}{{dockeredit.KindStack, true}, {"", false}, {dockeredit.KindCreate, false}} {
		line := sinks(t, dockeredit.AuditEvent{Operation: "apply_end", Kind: tt.kind, Outcome: "rolled_back", Step: "app:start_new"})["Edit"]
		var got map[string]any
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatal(err)
		}
		if _, ok := got["step"]; ok != tt.want || (ok && got["step"] != "app:start_new") {
			t.Errorf("kind %q: step = %v, want present %v", tt.kind, got["step"], tt.want)
		}
	}
}
