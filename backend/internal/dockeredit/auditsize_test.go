package dockeredit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// escapeHeavy returns a string of exactly n bytes, prefixed with tag, whose
// rest consists of characters the JSON encoders escape as \u00XX.
func escapeHeavy(tag string, n int) string {
	return tag + strings.Repeat("\x01<", n)[:n-len(tag)]
}

// worstAuditEvent returns an event with every list and scalar beyond its
// limit, filled with characters that the encoders escape to 6 bytes.
func worstAuditEvent() AuditEvent {
	big := strings.Repeat("\x01", 4096)
	ev := AuditEvent{
		Operation: big, Outcome: big, User: big, ContainerID: big, NewID: big, JobID: big,
		BackupName: big, TriggerUser: big, Step: big, Note: big, DurationMS: 1<<63 - 1,
		Name: big, ImageOld: big, ImageNew: big, ImageIDOld: big, ImageIDNew: big, Kind: big, Action: big, Severity: big,
		Values:       map[string][2]string{},
		PathsDropped: maxAuditDropped, CodesDropped: maxAuditDropped, AdjustmentsDropped: maxAuditDropped,
		ValuesDropped: maxAuditDropped,
	}
	for i := range MaxAuditPaths + 10 {
		p := escapeHeavy(fmt.Sprintf("mounts[%d]", i), maxPathLen)
		ev.Paths = append(ev.Paths, p)
		ev.Values[p] = [2]string{big, big}
	}
	for i := range MaxAuditCodes + 10 {
		ev.Codes = append(ev.Codes, escapeHeavy(fmt.Sprintf("c%d", i), 4*maxAuditCodeLen))
	}
	for i := range MaxAuditAdjustments + 10 {
		ev.AdjustmentPaths = append(ev.AdjustmentPaths, escapeHeavy(fmt.Sprintf("devices[%d]", i), maxPathLen))
	}
	return ev
}

// marshalBoth returns the encodings of v with and without HTML escaping.
func marshalBoth(t testing.TB, v any) (html, plain []byte) {
	t.Helper()
	html, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return html, bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func TestAuditEventBoundScalars(t *testing.T) {
	long := strings.Repeat("ä", 1024)
	ev := AuditEvent{
		Operation: long, Outcome: long, User: long, TriggerUser: long, ContainerID: long,
		NewID: long, JobID: long, ImageIDOld: long, ImageIDNew: long, Step: long, Note: long,
		Name: long, BackupName: long, ImageOld: long, ImageNew: "repo\xff:tag",
	}
	ev.Bound()
	tests := []struct {
		field string
		got   string
		max   int
	}{
		{"Operation", ev.Operation, maxAuditKeywordLen},
		{"Outcome", ev.Outcome, maxAuditKeywordLen},
		{"User", ev.User, maxAuditUserLen},
		{"TriggerUser", ev.TriggerUser, maxAuditUserLen},
		{"ContainerID", ev.ContainerID, maxAuditIDLen},
		{"NewID", ev.NewID, maxAuditIDLen},
		{"JobID", ev.JobID, maxAuditIDLen},
		{"ImageIDOld", ev.ImageIDOld, maxAuditIDLen},
		{"ImageIDNew", ev.ImageIDNew, maxAuditIDLen},
		{"Step", ev.Step, maxAuditStepLen},
		{"Note", ev.Note, maxAuditNoteLen},
		{"Name", ev.Name, maxAuditNameLen},
		{"BackupName", ev.BackupName, maxAuditNameLen},
		{"ImageOld", ev.ImageOld, maxAuditImageLen},
	}
	for _, tt := range tests {
		if want := truncateUTF8(long, tt.max); tt.got != want {
			t.Errorf("Bound %s = %d bytes, want %d (rune boundary)", tt.field, len(tt.got), len(want))
		}
	}
	if ev.ImageNew != "repo�:tag" {
		t.Errorf("Bound ImageNew = %q, want invalid UTF-8 replaced", ev.ImageNew)
	}
	if ev.Truncated {
		t.Error("Bound set Truncated for an event within the size limit")
	}
}

// TestAuditEventBoundSmallUnchanged checks that an ordinary event passes
// unchanged and is not marked truncated.
func TestAuditEventBoundSmallUnchanged(t *testing.T) {
	ev := AuditEvent{
		Operation: "apply_start", Outcome: "success", User: "admin", ContainerID: strings.Repeat("a", 64),
		JobID: "AAAAAAAAAAAAAAAAAAAAAA", Name: "web", ImageOld: "nginx:1.27", ImageNew: "nginx:1.28",
		ImageIDOld: "sha256:" + strings.Repeat("b", 64), DurationMS: 12,
		Paths:           []string{"image", "ports[80/tcp]", "env.TOKEN"},
		Values:          map[string][2]string{"image": {"nginx:1.27", "nginx:1.28"}, "ports[80/tcp]": {"", "8080"}},
		Codes:           []string{"host_network"},
		AdjustmentPaths: []string{"devices[/dev/dri].permissions"},
	}
	want := ev
	want.Paths, want.Values = slices.Clone(ev.Paths), maps.Clone(ev.Values)
	want.Codes, want.AdjustmentPaths = slices.Clone(ev.Codes), slices.Clone(ev.AdjustmentPaths)
	ev.Bound()
	if !reflect.DeepEqual(ev, want) {
		t.Errorf("Bound changed a small event:\n got %+v\nwant %+v", ev, want)
	}
}

// TestAuditEventBoundWorstCase checks A3: an event with every field at its
// limit and full of escaped characters encodes to at most
// MaxAuditEventBytes, is marked truncated and keeps codes and scalars.
func TestAuditEventBoundWorstCase(t *testing.T) {
	orig := worstAuditEvent()
	wantCodes, _ := boundStrings(codeChars(orig.Codes), MaxAuditCodes, maxAuditCodeLen)
	ev := orig
	ev.Bound()

	html, plain := marshalBoth(t, ev)
	for name, b := range map[string][]byte{"html": html, "plain": plain} {
		if len(b) > MaxAuditEventBytes-auditLineReserve {
			t.Errorf("%s encoding = %d bytes, want <= %d", name, len(b), MaxAuditEventBytes-auditLineReserve)
		}
	}
	if !ev.Truncated {
		t.Error("Truncated = false, want true")
	}
	if !slices.Equal(ev.Codes, wantCodes) || len(ev.Codes) != MaxAuditCodes {
		t.Errorf("codes = %d entries, want the %d bounded codes intact", len(ev.Codes), MaxAuditCodes)
	}
	t.Logf("encoded %d bytes (html), %d bytes (plain); kept %d values, %d paths, %d adjustments",
		len(html), len(plain), len(ev.Values), len(ev.Paths), len(ev.AdjustmentPaths))
	// Scalars and codes at their limits leave room for less than one
	// escape-heavy path: values and paths go first, adjustments last.
	if len(ev.Values) != 0 || len(ev.Paths) != 0 || len(ev.AdjustmentPaths) == 0 {
		t.Errorf("trim order: %d values, %d paths, %d adjustments; want values and paths gone before adjustments",
			len(ev.Values), len(ev.Paths), len(ev.AdjustmentPaths))
	}
	if !slices.Equal(ev.AdjustmentPaths, orig.AdjustmentPaths[:len(ev.AdjustmentPaths)]) {
		t.Error("adjustment paths not trimmed from the end")
	}
	if want := maxAuditDropped; ev.PathsDropped != want || ev.AdjustmentsDropped != want {
		t.Errorf("dropped = %d/%d, want saturated %d", ev.PathsDropped, ev.AdjustmentsDropped, want)
	}
	if ev.Name != truncateUTF8(orig.Name, maxAuditNameLen) || ev.ImageOld != truncateUTF8(orig.ImageOld, maxAuditImageLen) {
		t.Error("scalars not kept at their limits")
	}
	again := ev
	again.Paths, again.Values = slices.Clone(ev.Paths), maps.Clone(ev.Values)
	again.Codes, again.AdjustmentPaths = slices.Clone(ev.Codes), slices.Clone(ev.AdjustmentPaths)
	again.Bound()
	if !reflect.DeepEqual(again, ev) {
		t.Error("second Bound changed the worst-case event")
	}
}

// TestAuditEventBoundTrimOrder checks the order values -> paths ->
// adjustment paths, the sorted key order for values and the counters.
func TestAuditEventBoundTrimOrder(t *testing.T) {
	val := strings.Repeat("v", maxAuditValueLen)
	mk := func(nPaths, nAdj int) AuditEvent {
		ev := AuditEvent{Values: map[string][2]string{}, Codes: []string{"host_network"}}
		for i := range nPaths {
			p := fmt.Sprintf("ports[%03d/tcp]", i)
			ev.Paths = append(ev.Paths, p)
			ev.Values[p] = [2]string{val, val}
		}
		for i := range nAdj {
			ev.AdjustmentPaths = append(ev.AdjustmentPaths, escapeHeavy(fmt.Sprintf("devices[%d]", i), maxPathLen))
		}
		return ev
	}
	t.Run("values only", func(t *testing.T) {
		ev := mk(40, 0) // 40 entries of about 2 KiB: some values must go
		ev.Bound()
		if !ev.Truncated || len(ev.Paths) != 40 || ev.PathsDropped != 0 {
			t.Fatalf("truncated %v, %d paths, dropped %d; want values trimmed only", ev.Truncated, len(ev.Paths), ev.PathsDropped)
		}
		keys := slices.Sorted(maps.Keys(ev.Values))
		if len(keys) == 0 || len(keys) == 40 || !slices.Equal(keys, ev.Paths[:len(keys)]) {
			t.Errorf("kept values %v, want a non-empty prefix of the sorted keys", keys)
		}
		if ev.ValuesDropped != 40-len(keys) {
			t.Errorf("ValuesDropped = %d, want %d", ev.ValuesDropped, 40-len(keys))
		}
	})
	t.Run("adjustments after paths", func(t *testing.T) {
		ev := mk(3, MaxAuditAdjustments)
		ev.Bound()
		if !ev.Truncated || len(ev.Values) != 0 || len(ev.Paths) != 0 || ev.PathsDropped != 3 || ev.ValuesDropped != 3 {
			t.Fatalf("%d values, %d paths, dropped %d/%d; want all values and paths gone", len(ev.Values), len(ev.Paths), ev.PathsDropped, ev.ValuesDropped)
		}
		if n := len(ev.AdjustmentPaths); n == 0 || n == MaxAuditAdjustments || ev.AdjustmentsDropped != MaxAuditAdjustments-n {
			t.Errorf("%d adjustments kept, %d dropped", n, ev.AdjustmentsDropped)
		}
		if !slices.Equal(ev.Codes, []string{"host_network"}) {
			t.Errorf("codes = %q, want intact", ev.Codes)
		}
	})
	t.Run("received flag kept", func(t *testing.T) {
		ev := AuditEvent{Truncated: true}
		ev.Bound()
		if !ev.Truncated {
			t.Error("Bound cleared a received Truncated flag")
		}
	})
}

// TestAuditEventBoundCopyTruncated checks that trimming for size does not
// touch the original slices or map either.
func TestAuditEventBoundCopyTruncated(t *testing.T) {
	orig := worstAuditEvent()
	paths, values, adj := slices.Clone(orig.Paths), maps.Clone(orig.Values), slices.Clone(orig.AdjustmentPaths)
	cp := orig
	cp.Bound()
	if !slices.Equal(orig.Paths, paths) || !reflect.DeepEqual(orig.Values, values) || !slices.Equal(orig.AdjustmentPaths, adj) {
		t.Error("Bound modified the original event while trimming")
	}
}

// FuzzJSONStringLen checks that jsonStringLen is an upper bound of both
// encoding/json modes (log/slog escapes like the mode without HTML).
func FuzzJSONStringLen(f *testing.F) {
	for _, s := range []string{"", "plain", "\x00\x1f\"\\\n\r\t", "<>&", "  ", "\xff\xfe", "ä€😀", "\x7f"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		html, plain := marshalBoth(t, s)
		if n := jsonStringLen(s); n < len(html) || n < len(plain) {
			t.Errorf("jsonStringLen(%q) = %d, encodings %d/%d", s, n, len(html), len(plain))
		}
	})
}

func BenchmarkAuditEventBoundWorstCase(b *testing.B) {
	orig := worstAuditEvent()
	for b.Loop() {
		ev := orig
		ev.Bound()
	}
}
