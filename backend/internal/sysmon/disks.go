package sysmon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Disk is one mounted filesystem.
type Disk struct {
	Mount      string `json:"mount"`
	Device     string `json:"device"`
	FSType     string `json:"fsType"`
	TotalBytes uint64 `json:"totalBytes"`
	UsedBytes  uint64 `json:"usedBytes"`
	AvailBytes uint64 `json:"availBytes"` // available to unprivileged users
	State      string `json:"state"`      // "ok", "timeout" (mount hangs) or "error"
}

// Disk states.
const (
	DiskOK      = "ok"
	DiskTimeout = "timeout"
	DiskError   = "error"
)

// FSStat is the result of a statfs call in bytes.
type FSStat struct{ Total, Free, Avail uint64 }

// StatFunc returns filesystem usage for the mount point path.
type StatFunc func(path string) (FSStat, error)

// maxMounts bounds the work per request on hosts with many mounts.
const maxMounts = 256

// pseudoFS lists filesystem types that carry no user data.
var pseudoFS = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true, "ramfs": true,
	"cgroup": true, "cgroup2": true, "overlay": true, "squashfs": true, "mqueue": true,
	"securityfs": true, "debugfs": true, "tracefs": true, "pstore": true, "bpf": true,
	"autofs": true, "hugetlbfs": true, "configfs": true, "fusectl": true, "efivarfs": true,
	"binfmt_misc": true, "nsfs": true, "rpc_pipefs": true, "nfsd": true, "selinuxfs": true,
	"fuse.lxcfs": true, "fuse.gvfsd-fuse": true, "fuse.portal": true, "fuse.snapfuse": true,
}

// DiskReader lists mounted filesystems with their usage. statfs on a hanging
// network mount (NFS/CIFS hard mount) blocks in the kernel and cannot be
// cancelled, so every call runs in its own goroutine and the reader stops waiting
// after the timeout. Such a goroutine ends only when the kernel call returns;
// at most one is outstanding per mount point because further requests report
// "timeout" for that mount without calling statfs again. It is safe for concurrent use.
type DiskReader struct {
	mounts  string
	stat    StatFunc
	timeout time.Duration

	mu               sync.Mutex
	pending          map[string]bool
	nextSMARTWarning time.Time
}

// NewDiskReader returns a DiskReader. stat == nil uses statfs(2); timeout <= 0 selects 2 s.
func NewDiskReader(cfg Config, stat StatFunc, timeout time.Duration) *DiskReader {
	cfg = cfg.withDefaults()
	if stat == nil {
		stat = statfs
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &DiskReader{mounts: filepath.Join(cfg.Proc, "self/mounts"), stat: stat, timeout: timeout,
		pending: map[string]bool{}}
}

type mountEntry struct{ device, mount, fsType string }

// parseMounts parses /proc/self/mounts and drops pseudo filesystems, kernel
// mount points and duplicate devices (bind mounts).
func parseMounts(b []byte) []mountEntry {
	var out []mountEntry
	seen := map[string]bool{}
	for l := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		m := mountEntry{device: unescapeMount(f[0]), mount: unescapeMount(f[1]), fsType: f[2]}
		if pseudoFS[m.fsType] || seen[m.device] || !strings.HasPrefix(m.mount, "/") || kernelPath(m.mount) {
			continue
		}
		seen[m.device] = true
		out = append(out, m)
		if len(out) >= maxMounts {
			break
		}
	}
	return out
}

func kernelPath(p string) bool {
	for _, pre := range []string{"/proc", "/sys", "/dev", "/run/docker/netns", "/var/lib/docker/"} {
		if p == pre || strings.HasPrefix(p, strings.TrimSuffix(pre, "/")+"/") {
			return true
		}
	}
	return false
}

// unescapeMount decodes the octal escapes (\040 etc.) used in /proc/self/mounts.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && isOct(s, i+1) {
			b.WriteByte((s[i+1]-'0')<<6 | (s[i+2]-'0')<<3 | (s[i+3] - '0'))
			i += 3
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isOct(s string, i int) bool {
	if i+3 > len(s) {
		return false
	}
	for _, c := range []byte(s[i : i+3]) {
		if c < '0' || c > '7' {
			return false
		}
	}
	return s[i] <= '3' // value must fit in one byte
}

type statResult struct {
	st  FSStat
	err error
}

// Disks returns the mounted filesystems. It returns within the timeout even if
// mounts hang; those are reported with State "timeout".
func (d *DiskReader) Disks(ctx context.Context) ([]Disk, error) {
	b, err := os.ReadFile(d.mounts)
	if err != nil {
		return nil, fmt.Errorf("read mounts: %w", err)
	}
	mounts := parseMounts(b)
	return d.measure(ctx, mounts), nil
}

// measure bounds statfs work for callers that select their own set of mounts.
func (d *DiskReader) measure(ctx context.Context, mounts []mountEntry) []Disk {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()

	results := make([]chan statResult, len(mounts))
	d.mu.Lock()
	for i, m := range mounts {
		if d.pending[m.mount] {
			continue // previous call still stuck in the kernel
		}
		d.pending[m.mount] = true
		ch := make(chan statResult, 1)
		results[i] = ch
		go func() { // owner: the kernel call; see DiskReader doc
			st, err := d.stat(m.mount)
			ch <- statResult{st, err}
			d.mu.Lock()
			delete(d.pending, m.mount)
			d.mu.Unlock()
		}()
	}
	d.mu.Unlock()

	out := make([]Disk, 0, len(mounts))
	for i, m := range mounts {
		disk := Disk{Mount: m.mount, Device: m.device, FSType: m.fsType, State: DiskTimeout}
		if results[i] != nil {
			var r statResult
			var ok bool
			select { // prefer a result that is already there over an expired deadline
			case r = <-results[i]:
				ok = true
			default:
				select {
				case r = <-results[i]:
					ok = true
				case <-ctx.Done():
				}
			}
			if ok {
				switch {
				case r.err != nil:
					disk.State = DiskError
				case r.st.Total == 0:
					continue // pseudo filesystem without blocks
				default:
					disk.State = DiskOK
					disk.TotalBytes, disk.AvailBytes = r.st.Total, r.st.Avail
					disk.UsedBytes = r.st.Total - min(r.st.Free, r.st.Total)
				}
			}
		}
		out = append(out, disk)
	}
	return out
}

func statfs(path string) (FSStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return FSStat{}, fmt.Errorf("statfs %s: %w", path, err)
	}
	bs := uint64(st.Frsize)
	if bs == 0 {
		bs = uint64(st.Bsize)
	}
	return FSStat{Total: st.Blocks * bs, Free: st.Bfree * bs, Avail: st.Bavail * bs}, nil
}
