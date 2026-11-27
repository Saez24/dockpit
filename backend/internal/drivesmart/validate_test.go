package drivesmart

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDevicePath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"sata whole disk", "/dev/sda", true},
		{"sata two letters", "/dev/sdaa", true},
		{"sata four letters", "/dev/sdzzzz", true},
		{"nvme namespace", "/dev/nvme0n1", true},
		{"nvme multi digit", "/dev/nvme12n3", true},
		{"empty", "", false},
		{"sata partition", "/dev/sda1", false},
		{"sata five letters", "/dev/sdaaaaa", false},
		{"sata uppercase", "/dev/sdA", false},
		{"nvme partition", "/dev/nvme0n1p1", false},
		{"nvme controller path", "/dev/nvme0c0n1", false},
		{"nvme controller char device", "/dev/nvme0", false},
		{"traversal", "/dev/../etc/shadow", false},
		{"traversal after prefix", "/dev/sda/../../etc/shadow", false},
		{"option injection", "-d", false},
		{"option with device", "-d sat /dev/sda", false},
		{"trailing newline", "/dev/sda\n", false},
		{"leading newline", "\n/dev/sda", false},
		{"embedded newline", "/dev/sda\n/dev/sdb", false},
		{"trailing nul", "/dev/sda\x00", false},
		{"trailing space", "/dev/sda ", false},
		{"mmc", "/dev/mmcblk0", false},
		{"device mapper", "/dev/dm-0", false},
		{"relative", "sda", false},
		{"no dev prefix", "/sda", false},
		{"by-id symlink dir", "/dev/disk/by-id/ata-x", false},
		{"double slash", "/dev//sda", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := devicePath.MatchString(tt.in); got != tt.want {
				t.Errorf("devicePath.MatchString(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// TestProbeRejectsInvalidAndMissing covers the paths that return before any
// process is started: whitelist rejection and a failed Lstat.
func TestProbeRejectsInvalidAndMissing(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plain")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, link} {
		info, err := os.Lstat(path)
		if err != nil || isBlockDevice(info) {
			t.Fatalf("expected a non-block device at %q: %v", path, err)
		}
	}
	for _, device := range []string{
		file,                 // regular file: rejected by whitelist before Lstat
		link,                 // symlink: rejected by whitelist before Lstat
		"/dev/sda1",          // partition
		"/dev/../etc/shadow", // traversal
		"/dev/sdzzzz",        // whitelisted name that does not exist: Lstat fails
		"/dev/nvme999999n999999",
	} {
		if reading, ok := probe(t.Context(), device); ok {
			t.Errorf("probe(%q) = %+v, true, want false", device, reading)
		}
	}
}
