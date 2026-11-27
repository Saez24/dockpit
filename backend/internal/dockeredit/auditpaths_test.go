package dockeredit

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAuditPaths(t *testing.T) {
	many := make([]string, 0, MaxAuditAdjustments+5)
	for i := range MaxAuditAdjustments + 5 {
		many = append(many, fmt.Sprintf("devices[/dev/d%d].permissions", i))
	}
	long := "mounts[/" + strings.Repeat("ä", maxPathLen) + "]"
	tests := []struct {
		name        string
		in          []string
		want        []string
		wantDropped int
	}{
		{"nil", nil, nil, 0},
		{"keeps order", []string{"b", "a"}, []string{"b", "a"}, 0},
		{"dedupe", []string{"a", "b", "a", "b"}, []string{"a", "b"}, 0},
		{"skips empty", []string{"", "a", ""}, []string{"a"}, 0},
		{"invalid utf8", []string{"dev\xff"}, []string{"dev�"}, 0},
		{"count cap", many, many[:MaxAuditAdjustments], 5},
		{"duplicates beyond cap not counted", append(slices.Clone(many), many[MaxAuditAdjustments]), many[:MaxAuditAdjustments], 5},
		{"length cap", []string{long}, []string{truncateUTF8(long, maxPathLen)}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, dropped := AuditPaths(tt.in)
			if !slices.Equal(got, tt.want) || dropped != tt.wantDropped {
				t.Errorf("AuditPaths(%d paths) = %q, %d; want %q, %d", len(tt.in), got, dropped, tt.want, tt.wantDropped)
			}
			for _, p := range got {
				if len(p) > maxPathLen || !utf8.ValidString(p) {
					t.Errorf("AuditPaths kept unbounded path of %d bytes (valid UTF-8 %v)", len(p), utf8.ValidString(p))
				}
			}
		})
	}
}

func TestAdjustmentAuditPathsOmitsValues(t *testing.T) {
	adj := markSensitive([]Adjustment{
		{Path: "devices[/dev/dri/renderD128].permissions", Old: "rwm", New: "rw"},
		{Path: "env.SECRET", Old: "OLD_SECRET_VALUE", New: "NEW_SECRET_VALUE"},
		{Path: "env.SECRET", Old: "x", New: "y"},
	})
	got, dropped := AdjustmentAuditPaths(adj)
	want := []string{"devices[/dev/dri/renderD128].permissions", "env.SECRET"}
	if !slices.Equal(got, want) || dropped != 0 {
		t.Fatalf("AdjustmentAuditPaths = %q, %d; want %q, 0", got, dropped, want)
	}
	text := fmt.Sprint(got)
	for _, v := range []string{"rwm", "OLD_SECRET_VALUE", "NEW_SECRET_VALUE"} {
		if strings.Contains(text, v) {
			t.Errorf("adjustment value %q in audit paths %q", v, text)
		}
	}
}

func FuzzAuditPaths(f *testing.F) {
	f.Add("devices[/dev/dri].permissions", "env.A")
	f.Add("\xff\xfe", "")
	f.Add(strings.Repeat("€", maxPathLen), "a\n{\"audit\":\"x\"}")
	f.Fuzz(func(t *testing.T, a, b string) {
		got, _ := AuditPaths([]string{a, b, a})
		if len(got) > 2 {
			t.Fatalf("AuditPaths kept %d paths, want at most 2", len(got))
		}
		for _, p := range got {
			if p == "" || len(p) > maxPathLen || !utf8.ValidString(p) {
				t.Fatalf("AuditPaths kept invalid path %q", p)
			}
		}
	})
}
