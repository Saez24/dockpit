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
		ValuesDropped: 1 << 62, DurationMS: -1 << 63, Truncated: true,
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
