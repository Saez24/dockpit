package dockeredit

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The policy key is optional and off without it (stack folders spec §4.3).
func TestPolicyAllowUISecretRoots(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{{`{}`, false}, {`{"allowUiSecretRoots":false}`, false}, {`{"allowUiSecretRoots":true}`, true}} {
		var p Policy
		if err := DecodeStrict(strings.NewReader(c.in), maxPolicySize, &p); err != nil || p.AllowUISecretRoots != c.want {
			t.Errorf("decode %s = %v, %v; want %v", c.in, p.AllowUISecretRoots, err, c.want)
		}
	}
}

// The import binds the reader to its actor and records UI reads and each
// discarded release once (spec §11).
func TestLoggedHostEnvReaderUI(t *testing.T) {
	var log hostEnvAudit
	read := loggedHostEnvReader(func(_ context.Context, actor, _, rel string) (HostEnvFile, error) {
		if actor != "alice" {
			t.Errorf("actor = %q", actor)
		}
		if rel == "off" {
			return HostEnvFile{Inactive: &InactiveRelease{ID: "b", Reason: "switch_off"}}, ErrHostEnvOutside
		}
		return HostEnvFile{Name: rel, Secret: true, FolderID: "a"}, nil
	}, "alice", &log)
	for _, rel := range []string{"one", "two", "off", "off"} {
		_, _ = read(t.Context(), "/srv/p", rel)
	}
	if log.ui != 2 || !slices.Equal(log.folderIDs, []string{"a"}) || len(log.inactive) != 1 || log.rejected != 2 {
		t.Errorf("audit = %+v", log)
	}
}

// minimalACL builds a POSIX ACL value with the three base entries only.
func minimalACL(user, group, other uint16) []byte {
	b := binary.LittleEndian.AppendUint32(nil, aclVersion)
	for _, e := range [][2]uint16{{0x01, user}, {aclGroupObj, group}, {aclOther, other}} {
		b = binary.LittleEndian.AppendUint16(b, e[0])
		b = binary.LittleEndian.AppendUint16(b, e[1])
		b = binary.LittleEndian.AppendUint32(b, 0xffffffff)
	}
	return b
}

// A minimal default ACL without a mask still grants write to new files; the
// access ACL rule stays as it was.
func TestDefaultACLGrantsWrite(t *testing.T) {
	for _, c := range []struct {
		name         string
		group, other uint16
		want         bool
	}{{"read only", 5, 5, false}, {"other write", 5, 7, true}, {"group write", 7, 0, true}} {
		acl := minimalACL(7, c.group, c.other)
		if got, err := defaultACLGrantsWrite(acl); err != nil || got != c.want {
			t.Errorf("%s: defaultACLGrantsWrite = %v, %v; want %v", c.name, got, err, c.want)
		}
		if got, err := aclGrantsWrite(acl); err != nil || got {
			t.Errorf("%s: aclGrantsWrite = %v, %v; want unchanged false", c.name, got, err)
		}
	}
}

// ACLState on a real default ACL, where the file system supports it.
func TestACLStateDefaultOtherWrite(t *testing.T) {
	dir := t.TempDir()
	err := syscall.Setxattr(dir, "system.posix_acl_default", minimalACL(7, 5, 7), 0)
	if errors.Is(err, syscall.EOPNOTSUPP) {
		t.Skip("file system without POSIX ACLs")
	}
	if err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Open(dir, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if present, write, err := ACLState(fd); err != nil || !present || !write {
		t.Errorf("ACLState = %v, %v, %v; want present and write", present, write, err)
	}
}

// HasDefaultACL tells a default ACL from none, also from an access ACL only.
func TestHasDefaultACL(t *testing.T) {
	for _, c := range []struct {
		name, attr string
		want       bool
	}{
		{"none", "", false},
		{"access only", "system.posix_acl_access", false},
		{"default", "system.posix_acl_default", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.attr != "" {
				err := syscall.Setxattr(dir, c.attr, minimalACL(7, 5, 5), 0)
				if errors.Is(err, syscall.EOPNOTSUPP) {
					t.Skip("file system without POSIX ACLs")
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			fd, err := syscall.Open(dir, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer syscall.Close(fd)
			if got, err := HasDefaultACL(fd); err != nil || got != c.want {
				t.Errorf("HasDefaultACL = %v, %v; want %v", got, err, c.want)
			}
		})
	}
	if _, err := HasDefaultACL(-1); err == nil {
		t.Error("HasDefaultACL(-1) succeeded")
	}
}
