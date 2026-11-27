package dockeredit

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func mustTable(t testing.TB, lines ...string) *MountTable {
	t.Helper()
	es, err := ParseMountinfo(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatalf("ParseMountinfo: %v", err)
	}
	return NewMountTable(es)
}

func TestParseMountinfoLine(t *testing.T) {
	line := `36 35 98:0 /mnt\0401 /mnt/with\040space\011tab rw,noatime master:1 shared:2 - ext3 /dev/root rw,errors=continue`
	e, err := ParseMountinfoLine(line)
	if err != nil {
		t.Fatal(err)
	}
	want := MountEntry{
		ID: 36, ParentID: 35, Major: 98, Minor: 0, Root: "/mnt 1", MountPoint: "/mnt/with space\ttab",
		Options: "rw,noatime", Optional: []string{"master:1", "shared:2"}, FSType: "ext3", Source: "/dev/root",
		SuperOptions: "rw,errors=continue",
	}
	if !reflect.DeepEqual(e, want) {
		t.Errorf("ParseMountinfoLine = %+v, want %+v", e, want)
	}
	e2, err := ParseMountinfoLine(`1 0 8:1 /a\134b\012c / rw - ext4 /dev/sda1 rw`)
	if err != nil || e2.Root != "/a\\b\nc" || len(e2.Optional) != 0 {
		t.Errorf("escapes: %+v, %v", e2, err)
	}

	bad := []string{
		"",
		"1 0 8:1 / / rw ext4 /dev/sda1 rw", // no separator
		"1 0 8:1 / / rw - ext4 /dev/sda1",  // missing super options
		"1 0 8:1 / / rw - ext4 /dev/sda1 rw extra", // extra field
		"x 0 8:1 / / rw - ext4 /dev/sda1 rw",       // id
		"1 0 81 / / rw - ext4 /dev/sda1 rw",        // major:minor
		"1 0 8:+1 / / rw - ext4 /dev/sda1 rw",      // signed minor
		`1 0 8:1 /\04 / rw - ext4 /dev/sda1 rw`,    // truncated escape
		`1 0 8:1 /\089 / rw - ext4 /dev/sda1 rw`,   // non-octal escape
		`1 0 8:1 /\400 / rw - ext4 /dev/sda1 rw`,   // escape > 255
		"1 0 8:1 rel / rw - ext4 /dev/sda1 rw",     // relative root
		"-1 0 8:1 / / rw - ext4 /dev/sda1 rw",      // negative id
	}
	for _, l := range bad {
		if _, err := ParseMountinfoLine(l); !errors.Is(err, ErrMountinfo) {
			t.Errorf("ParseMountinfoLine(%q) err = %v, want ErrMountinfo", l, err)
		}
	}
}

func TestParseMountinfoNetworkNamespace(t *testing.T) {
	const line = "638 28 0:4 net:[4026532670] /run/docker/netns/f0f28443be96 rw shared:428 - nsfs nsfs rw"
	entry, err := ParseMountinfoLine(line)
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatMountinfoLine(entry); got != line {
		t.Errorf("namespace mount round trip = %q, want %q", got, line)
	}
	for _, invalid := range []string{
		strings.Replace(line, " - nsfs ", " - ext4 ", 1),
		strings.Replace(line, "net:[4026532670]", "net:[../root]", 1),
		strings.Replace(line, "/run/docker/netns/", "run/docker/netns/", 1),
	} {
		if _, err := ParseMountinfoLine(invalid); !errors.Is(err, ErrMountinfo) {
			t.Errorf("ParseMountinfoLine(%q) = %v, want ErrMountinfo", invalid, err)
		}
	}
}

func TestParseMountinfoLimits(t *testing.T) {
	line := "1 0 8:1 / / rw - ext4 /dev/sda1 rw\n"
	if _, err := ParseMountinfo(strings.NewReader(strings.Repeat(line, maxMountinfoLines))); err != nil {
		t.Errorf("20000 lines: %v", err)
	}
	if _, err := ParseMountinfo(strings.NewReader(strings.Repeat(line, maxMountinfoLines+1))); !errors.Is(err, ErrMountinfo) {
		t.Errorf("20001 lines err = %v, want ErrMountinfo", err)
	}
	long := "1 0 8:1 /" + strings.Repeat("a", 250<<10) + " / rw - ext4 /dev/sda1 rw\n"
	if _, err := ParseMountinfo(strings.NewReader(strings.Repeat(long, 17))); !errors.Is(err, ErrMountinfo) {
		t.Errorf("> 4 MiB err = %v, want ErrMountinfo", err)
	}
}

func TestMountForStackingAndOvermount(t *testing.T) {
	mt := mustTable(t,
		"1 0 8:1 / / rw - ext4 /dev/sda1 rw",
		"2 1 8:17 / /mnt rw - ext4 /dev/sdb1 rw",
		"3 2 8:33 / /mnt/a rw - ext4 /dev/sdc1 rw",
		"4 1 0:50 / /mnt rw - tmpfs tmpfs rw", // second mount on /mnt hides 2 and 3? no: parent is 1, so it is
		"5 2 0:51 / /mnt rw - tmpfs tmpfs rw", // stacked on 2
	)
	// /mnt: walk from root 1 -> child at /mnt is the last one with parent 1 (4).
	m, _ := mt.MountFor("/mnt/a/x")
	if m.ID != 4 {
		t.Errorf("MountFor(/mnt/a/x) = %d, want 4 (overmounted)", m.ID)
	}
	mt2 := mustTable(t,
		"1 0 8:1 / / rw - ext4 /dev/sda1 rw",
		"2 1 8:17 / /mnt rw - ext4 /dev/sdb1 rw",
		"3 2 8:33 / /mnt/a rw - ext4 /dev/sdc1 rw",
		"5 2 0:51 / /mnt rw - tmpfs tmpfs rw", // stacked on 2: hides /mnt/a
	)
	m, _ = mt2.MountFor("/mnt/a/x")
	if m.ID != 5 {
		t.Errorf("MountFor(/mnt/a/x) = %d, want 5 (stacked)", m.ID)
	}
	id, _ := mt2.IdentityOf("/mnt/a/x")
	if (id != Identity{0, 51, "/a/x"}) {
		t.Errorf("IdentityOf = %v", id)
	}
}

func TestIdentityAndOverlap(t *testing.T) {
	mt := mustTable(t,
		"1 0 0:30 /@ / rw - btrfs /dev/sda2 rw",
		"2 1 0:30 / /mnt/pool rw - btrfs /dev/sda2 rw",
		"3 1 0:30 /@home /home rw - btrfs /dev/sda2 rw",
	)
	cases := map[string]Identity{
		"/":                 {0, 30, "/@"},
		"/etc":              {0, 30, "/@/etc"},
		"/mnt/pool/@/etc":   {0, 30, "/@/etc"},
		"/mnt/pool":         {0, 30, "/"},
		"/home/anna":        {0, 30, "/@home/anna"},
		"/mnt/pool/@home/x": {0, 30, "/@home/x"},
	}
	for p, want := range cases {
		if got, _ := mt.IdentityOf(p); got != want {
			t.Errorf("IdentityOf(%q) = %v, want %v", p, got, want)
		}
	}
	a := Identity{1, 2, "/a"}
	tests := []struct {
		b    Identity
		want bool
	}{
		{Identity{1, 2, "/a"}, true},
		{Identity{1, 2, "/a/b"}, true},
		{Identity{1, 2, "/"}, true},
		{Identity{1, 2, "/ab"}, false},
		{Identity{1, 3, "/a"}, false},
	}
	for _, tc := range tests {
		if got := Overlaps(a, tc.b); got != tc.want {
			t.Errorf("Overlaps(%v, %v) = %v, want %v", a, tc.b, got, tc.want)
		}
	}
}

func FuzzMountinfo(f *testing.F) {
	f.Add(`36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw,errors=continue`)
	f.Add(`1 0 8:1 /a\040b /x\011y\012z\134 rw - ext4 /dev/sda1 rw`)
	f.Add(`1 0 8:1 / /  rw - ext4  rw`)
	f.Add("1 0 8:1 / / rw shared:1 - - - -")
	f.Fuzz(func(t *testing.T, line string) {
		e, err := ParseMountinfoLine(line)
		if err != nil {
			return
		}
		back := FormatMountinfoLine(e)
		e2, err := ParseMountinfoLine(back)
		if err != nil {
			t.Fatalf("re-parse of %q (from %q): %v", back, line, err)
		}
		if !reflect.DeepEqual(e, e2) {
			t.Fatalf("round trip differs:\n%+v\n%+v", e, e2)
		}
		// Whole-file parsing must agree and respect the limits.
		es, err := ParseMountinfo(strings.NewReader(line + "\n"))
		if err == nil && (len(es) != 1 || !reflect.DeepEqual(es[0], e)) {
			t.Fatalf("ParseMountinfo(%q) = %+v, want [%+v]", line, es, e)
		}
		mt := NewMountTable([]MountEntry{e})
		_, _ = mt.MountFor(e.MountPoint) // must not panic
	})
}

func TestMountTableCycle(t *testing.T) {
	// Forged input with a duplicate mount ID closes a stacking cycle
	// 2 -> 3 -> 2 at /a; the walk must terminate.
	mt := mustTable(t,
		"1 0 8:1 / / rw - ext4 /dev/sda1 rw",
		"2 1 8:2 / /a rw - ext4 /dev/sdb rw",
		"3 2 8:3 / /a rw - ext4 /dev/sdc rw",
		"2 3 8:4 / /a rw - ext4 /dev/sdd rw",
	)
	if m, ok := mt.MountFor("/a/b"); !ok || m.ID != 3 {
		t.Errorf("MountFor = %d, %v, want 3", m.ID, ok)
	}
}
