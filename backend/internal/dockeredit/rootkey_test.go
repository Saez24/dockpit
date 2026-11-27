package dockeredit

import "testing"

// rootEntry builds a mountinfo entry for the rootMountKey and checkC2 tests.
func rootEntry(id, parent int, major, minor uint32, root, mp string) MountEntry {
	return MountEntry{ID: id, ParentID: parent, Major: major, Minor: minor, Root: root, MountPoint: mp,
		Options: "rw", FSType: "ext4", Source: "/dev/sda1", SuperOptions: "rw"}
}

func TestRootMountKey(t *testing.T) {
	tests := []struct {
		name   string
		es     []MountEntry
		want   rootKey
		wantOK bool
	}{
		{
			name:   "a single root",
			es:     []MountEntry{rootEntry(30, 1, 8, 1, "/", "/"), rootEntry(31, 30, 0, 22, "/", "/proc")},
			want:   rootKey{ID: 30, Major: 8, Minor: 1, Root: "/"},
			wantOK: true,
		},
		{
			name: "b no root",
			es:   []MountEntry{rootEntry(31, 30, 0, 22, "/", "/proc")},
		},
		{
			name:   "c overmount listed after base",
			es:     []MountEntry{rootEntry(30, 1, 8, 1, "/", "/"), rootEntry(40, 30, 8, 2, "/sub", "/")},
			want:   rootKey{ID: 40, Major: 8, Minor: 2, Root: "/sub"},
			wantOK: true,
		},
		{
			name:   "c overmount listed first",
			es:     []MountEntry{rootEntry(40, 30, 8, 2, "/sub", "/"), rootEntry(30, 1, 8, 1, "/", "/")},
			want:   rootKey{ID: 40, Major: 8, Minor: 2, Root: "/sub"},
			wantOK: true,
		},
		{
			name: "d two unrelated roots",
			es:   []MountEntry{rootEntry(30, 1, 8, 1, "/", "/"), rootEntry(50, 2, 8, 1, "/", "/")},
		},
		{
			name: "d self-parent does not hide itself",
			es:   []MountEntry{rootEntry(30, 30, 8, 1, "/", "/"), rootEntry(50, 2, 8, 1, "/", "/")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := rootMountKey(tt.es)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("rootMountKey() = %+v, %v, want %+v, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestRootMountKeyComparison(t *testing.T) {
	base := []MountEntry{rootEntry(30, 1, 8, 1, "/", "/")}
	tests := []struct {
		name  string
		other []MountEntry
		equal bool
	}{
		{name: "identical", other: []MountEntry{rootEntry(30, 1, 8, 1, "/", "/")}, equal: true},
		{name: "only parent differs", other: []MountEntry{rootEntry(30, 7, 8, 1, "/", "/")}, equal: true},
		{name: "e only root differs", other: []MountEntry{rootEntry(30, 1, 8, 1, "/srv/jail", "/")}},
		{name: "f only major differs", other: []MountEntry{rootEntry(30, 1, 9, 1, "/", "/")}},
		{name: "f only minor differs", other: []MountEntry{rootEntry(30, 1, 8, 2, "/", "/")}},
		{name: "only id differs", other: []MountEntry{rootEntry(31, 1, 8, 1, "/", "/")}},
	}
	a, ok := rootMountKey(base)
	if !ok {
		t.Fatal("rootMountKey(base) not ok")
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, ok := rootMountKey(tt.other)
			if !ok {
				t.Fatalf("rootMountKey(%+v) not ok", tt.other)
			}
			if got := a == b; got != tt.equal {
				t.Errorf("%+v == %+v is %v, want %v", a, b, got, tt.equal)
			}
		})
	}
}
