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
	"unicode/utf8"
)

func numbered(format string, n int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, fmt.Sprintf(format, i))
	}
	return out
}

func TestAuditEventBoundPaths(t *testing.T) {
	paths := numbered("ports[%d/tcp]", MaxAuditPaths+3)
	long := "mounts[/" + strings.Repeat("ä", maxPathLen) + "]"
	tests := []struct {
		name        string
		in          []string
		dropped     int
		want        []string
		wantDropped int
	}{
		{"nil", nil, 0, nil, 0},
		{"exact limit", paths[:MaxAuditPaths], 0, paths[:MaxAuditPaths], 0},
		{"limit plus one", paths[:MaxAuditPaths+1], 0, paths[:MaxAuditPaths], 1},
		{"dedupe before limit", append([]string{paths[0], paths[0], ""}, paths[1:MaxAuditPaths+1]...), 0, paths[:MaxAuditPaths], 1},
		{"duplicates beyond limit not counted", append(slices.Clone(paths), paths[MaxAuditPaths]), 0, paths[:MaxAuditPaths], 3},
		{"long path cut at rune boundary", []string{long}, 0, []string{truncateUTF8(long, maxPathLen)}, 0},
		{"invalid utf8", []string{"image\xff"}, 0, []string{"image�"}, 0},
		{"received count added", paths[:MaxAuditPaths+1], 5, paths[:MaxAuditPaths], 6},
		{"negative received count", nil, -7, nil, 0},
		{"huge received count saturates", paths[:MaxAuditPaths+2], int(^uint(0) >> 1), paths[:MaxAuditPaths], maxAuditDropped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := AuditEvent{Paths: tt.in, PathsDropped: tt.dropped}
			ev.Bound()
			if !slices.Equal(ev.Paths, tt.want) || ev.PathsDropped != tt.wantDropped {
				t.Errorf("Bound(%d paths, dropped %d) = %d paths, dropped %d; want %d, %d",
					len(tt.in), tt.dropped, len(ev.Paths), ev.PathsDropped, len(tt.want), tt.wantDropped)
			}
			for _, p := range ev.Paths {
				if len(p) > maxPathLen || !utf8.ValidString(p) {
					t.Errorf("Bound kept unbounded path of %d bytes", len(p))
				}
			}
		})
	}
}

func TestAuditEventBoundCodes(t *testing.T) {
	codes := numbered("code_%d", MaxAuditCodes+2)
	long := strings.Repeat("€", maxAuditCodeLen)
	tests := []struct {
		name        string
		in          []string
		dropped     int
		want        []string
		wantDropped int
	}{
		{"exact limit", codes[:MaxAuditCodes], 0, codes[:MaxAuditCodes], 0},
		{"limit plus one", codes[:MaxAuditCodes+1], 0, codes[:MaxAuditCodes], 1},
		{"dedupe", []string{"host_network", "host_network", "compose_managed"}, 0, []string{"host_network", "compose_managed"}, 0},
		{"long code cut", []string{strings.Repeat("c", 2*maxAuditCodeLen)}, 0, []string{strings.Repeat("c", maxAuditCodeLen)}, 0},
		{"non-identifier characters replaced", []string{long, "a b\n\"<>&\xff", "Host.net:x-1"}, 0, []string{strings.Repeat("_", maxAuditCodeLen), "a_b______", "Host.net:x-1"}, 0},
		{"replacement may merge codes", []string{"a b", "a\tb"}, 0, []string{"a_b"}, 0},
		{"received count saturates", codes[:MaxAuditCodes+1], 1 << 40, codes[:MaxAuditCodes], maxAuditDropped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := AuditEvent{Codes: tt.in, CodesDropped: tt.dropped}
			ev.Bound()
			if !slices.Equal(ev.Codes, tt.want) || ev.CodesDropped != tt.wantDropped {
				t.Errorf("Bound(%d codes, dropped %d) = %q, %d; want %q, %d",
					len(tt.in), tt.dropped, ev.Codes, ev.CodesDropped, tt.want, tt.wantDropped)
			}
			for _, c := range ev.Codes {
				if len(c) > maxAuditCodeLen || !utf8.ValidString(c) {
					t.Errorf("Bound kept unbounded code of %d bytes", len(c))
				}
			}
			if ev.PathsDropped != 0 {
				t.Errorf("codes counted as paths: PathsDropped = %d", ev.PathsDropped)
			}
		})
	}
}

func TestAuditEventBoundValues(t *testing.T) {
	paths := numbered("ports[%d/tcp]", MaxAuditPaths+1)
	longKey := "mounts[/" + strings.Repeat("a", maxPathLen) + "]"
	cutKey := truncateUTF8(longKey, maxPathLen)
	longValue := strings.Repeat("ö", maxAuditValueLen)
	tests := []struct {
		name        string
		paths       []string
		values      map[string][2]string
		want        map[string][2]string
		wantDropped int // values left out for size (A3-2)
	}{
		{"nil stays nil", []string{"user"}, nil, nil, 0},
		{"empty stays empty", nil, map[string][2]string{}, map[string][2]string{}, 0},
		{"kept path keeps values", []string{"user", "image"}, map[string][2]string{"user": {"0", "1000"}}, map[string][2]string{"user": {"0", "1000"}}, 0},
		{"key not among paths", []string{"image"}, map[string][2]string{"user": {"0", "1000"}}, map[string][2]string{}, 0},
		{"path beyond limit loses values", paths, map[string][2]string{paths[MaxAuditPaths]: {"a", "b"}, paths[0]: {"c", "d"}}, map[string][2]string{paths[0]: {"c", "d"}}, 1},
		{"cut path loses values", []string{longKey}, map[string][2]string{longKey: {"a", "b"}}, map[string][2]string{}, 1},
		{"cut key not attributed to cut path", []string{longKey}, map[string][2]string{cutKey: {"a", "b"}}, map[string][2]string{}, 0},
		{"sensitive path has no values", []string{"env.TOKEN", "labels.x"}, map[string][2]string{"env.TOKEN": {"OLD_SECRET", "NEW_SECRET"}, "labels.x": {"a", "b"}}, map[string][2]string{}, 0},
		{"sensitive path beyond limit not counted", append(slices.Clone(paths), "env.TOKEN"), map[string][2]string{"env.TOKEN": {"OLD_SECRET", "NEW_SECRET"}}, map[string][2]string{}, 0},
		{"invalid UTF-8 path not counted", []string{"image\xff"}, map[string][2]string{"image\xff": {"a", "b"}}, map[string][2]string{}, 0},
		{"long and invalid values cut", []string{"image"}, map[string][2]string{"image": {longValue + "x", "a\xffb"}}, map[string][2]string{"image": {truncateUTF8(longValue, maxAuditValueLen), "a�b"}}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := AuditEvent{Paths: tt.paths, Values: tt.values}
			ev.Bound()
			if !reflect.DeepEqual(ev.Values, tt.want) {
				t.Errorf("Bound values = %d entries %v, want %d entries %v", len(ev.Values), slices.Sorted(maps.Keys(ev.Values)), len(tt.want), slices.Sorted(maps.Keys(tt.want)))
			}
			if ev.ValuesDropped != tt.wantDropped {
				t.Errorf("Bound ValuesDropped = %d, want %d", ev.ValuesDropped, tt.wantDropped)
			}
			for k, v := range ev.Values {
				if !slices.Contains(ev.Paths, k) {
					t.Errorf("value key %q not among kept paths", k)
				}
				for _, s := range v {
					if len(s) > maxAuditValueLen || !utf8.ValidString(s) {
						t.Errorf("Bound kept unbounded value of %d bytes", len(s))
					}
				}
			}
		})
	}
}

func TestAuditEventBoundAdjustments(t *testing.T) {
	adj := numbered("devices[/dev/d%d].permissions", MaxAuditAdjustments+1)
	ev := AuditEvent{AdjustmentPaths: adj, AdjustmentsDropped: -1}
	ev.Bound()
	if !slices.Equal(ev.AdjustmentPaths, adj[:MaxAuditAdjustments]) || ev.AdjustmentsDropped != 1 {
		t.Errorf("Bound adjustments = %d, dropped %d; want %d, 1", len(ev.AdjustmentPaths), ev.AdjustmentsDropped, MaxAuditAdjustments)
	}
}

// TestAuditEventBoundCopy checks that bounding a value copy leaves the
// original event's slices and map untouched (audit.Logger.Edit relies on it).
func TestAuditEventBoundCopy(t *testing.T) {
	orig := AuditEvent{
		Paths:  []string{"image\xff", "image\xff", "user"},
		Values: map[string][2]string{"user": {"0", "1"}, "env.A": {"x", "y"}},
		Codes:  []string{"a", "a"},
	}
	before := AuditEvent{Paths: slices.Clone(orig.Paths), Values: maps.Clone(orig.Values), Codes: slices.Clone(orig.Codes)}
	cp := orig
	cp.Bound()
	if !reflect.DeepEqual(orig, before) {
		t.Errorf("Bound modified the original event: %+v", orig)
	}
}

// TestAuditEventValuesDropped checks A3-2 across repeated Bound calls and
// the helper-to-dockpitd hop: a received counter is clamped and kept, only
// new drops are added, and a bound event adds nothing.
func TestAuditEventValuesDropped(t *testing.T) {
	paths := numbered("ports[%d/tcp]", MaxAuditPaths+2)
	over := map[string][2]string{paths[MaxAuditPaths]: {"a", "b"}, paths[MaxAuditPaths+1]: {"c", "d"}, paths[0]: {"e", "f"}}
	tests := []struct {
		name     string
		received int
		values   map[string][2]string
		want     int
	}{
		{"nothing dropped", 0, map[string][2]string{paths[0]: {"e", "f"}}, 0},
		{"two dropped", 0, over, 2},
		{"received kept", 5, map[string][2]string{paths[0]: {"e", "f"}}, 5},
		{"received plus local", 5, over, 7},
		{"negative clamped", -9, over, 2},
		{"saturated", 1 << 62, over, maxAuditDropped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := AuditEvent{Paths: paths, Values: tt.values, ValuesDropped: tt.received}
			for i := range 3 {
				ev.Bound()
				if ev.ValuesDropped != tt.want {
					t.Fatalf("Bound #%d ValuesDropped = %d, want %d", i+1, ev.ValuesDropped, tt.want)
				}
			}
			// The envelope hop: encode, decode strictly, bound again.
			b, err := json.Marshal(ev)
			if err != nil {
				t.Fatal(err)
			}
			if got := bytes.Contains(b, []byte(`"ValuesDropped"`)); got != (tt.want != 0) {
				t.Errorf("JSON %s ValuesDropped present = %v, want %v", b, got, tt.want != 0)
			}
			dec := json.NewDecoder(bytes.NewReader(b))
			dec.DisallowUnknownFields()
			var hop AuditEvent
			if err := dec.Decode(&hop); err != nil {
				t.Fatalf("strict decode: %v", err)
			}
			hop.Bound()
			if hop.ValuesDropped != tt.want {
				t.Errorf("after hop ValuesDropped = %d, want %d", hop.ValuesDropped, tt.want)
			}
		})
	}
}

func TestAuditEventBoundIdempotent(t *testing.T) {
	ev := AuditEvent{
		Paths:  append(numbered("ports[%d/tcp]", MaxAuditPaths+4), "mounts["+strings.Repeat("x", 2*maxPathLen)+"]"),
		Values: map[string][2]string{"ports[0/tcp]": {"", strings.Repeat("v", 3*maxAuditValueLen)}},
		Codes:  numbered("c%d", MaxAuditCodes+1),
	}
	ev.Bound()
	once := ev
	once.Values = maps.Clone(ev.Values)
	ev.Bound()
	if !reflect.DeepEqual(ev, once) {
		t.Errorf("second Bound changed the event: dropped %d/%d, want %d/%d", ev.PathsDropped, ev.CodesDropped, once.PathsDropped, once.CodesDropped)
	}
}

func FuzzAuditEventBound(f *testing.F) {
	f.Add("image", "user", "x", "host_network")
	f.Add("\xff\xfe", "", "\xff", "")
	f.Add(strings.Repeat("€", maxPathLen), "env.A", strings.Repeat("ö", maxAuditValueLen+1), strings.Repeat("c", 100))
	f.Fuzz(func(t *testing.T, a, b, v, code string) {
		ev := AuditEvent{
			Paths:  []string{a, b, a},
			Values: map[string][2]string{a: {v, v}, b: {v, v}},
			Codes:  []string{code, code},
		}
		ev.Bound()
		if len(ev.Paths) > 2 || len(ev.Codes) > 1 {
			t.Fatalf("Bound kept %d paths, %d codes", len(ev.Paths), len(ev.Codes))
		}
		for k, val := range ev.Values {
			if !slices.Contains(ev.Paths, k) || (k != a && k != b) {
				t.Fatalf("value key %q not a kept original path", k)
			}
			if Sensitive(k) {
				t.Fatalf("values of sensitive path %q kept", k)
			}
			for _, s := range val {
				if len(s) > maxAuditValueLen || !utf8.ValidString(s) {
					t.Fatalf("unbounded value %q", s)
				}
			}
		}
		for _, s := range append(slices.Clone(ev.Paths), ev.Codes...) {
			if s == "" || len(s) > maxPathLen || !utf8.ValidString(s) {
				t.Fatalf("invalid entry %q", s)
			}
		}
	})
}
