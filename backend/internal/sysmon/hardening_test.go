package sysmon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"
)

func TestAppendStr(t *testing.T) {
	tests := []struct{ in, want string }{
		{"eth0", `"eth0"`},
		{`a"b\c`, `"a\"b\\c"`},
		{"grüße-wlan", `"grüße-wlan"`},
		{"tab\there\n", `"tab\u0009here\u000a"`},
		{"del\x7f", `"del\u007f"`},
		{"bad\xffbyte", `"bad�byte"`},
		{"日本", `"日本"`},
	}
	for _, tc := range tests {
		if got := string(appendStr(nil, tc.in)); got != tc.want {
			t.Errorf("appendStr(%q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func FuzzAppendStr(f *testing.F) {
	for _, s := range []string{"", "eth0", "grüße", "\x00\x1f\"\\", "\xff\xfe", " ", "a\xc3"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b := appendStr(nil, s)
		if !utf8.Valid(b) {
			t.Fatalf("appendStr(%q) produced invalid UTF-8: %q", s, b)
		}
		var got string
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("appendStr(%q) = %s: not valid JSON: %v", s, b, err)
		}
		if utf8.ValidString(s) && got != s {
			t.Fatalf("round trip of valid UTF-8 %q = %q", s, got)
		}
	})
}

func TestFrameHasUptime(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{1, 1, 1, 1}, [4]uint64{1, 1, 1, 1})
	f.setNet(1, 1, 1)
	f.setMem()
	w(f.proc, "uptime", "12345.67 999.00\n")
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	c.Sample(context.Background(), time.Unix(0, 0))
	fr, _ := c.Sample(context.Background(), time.Unix(1, 0))
	var m struct {
		Uptime int64 `json:"uptime"`
	}
	if err := json.Unmarshal(fr.AppendJSON(nil), &m); err != nil || m.Uptime != 12345 {
		t.Errorf("uptime = %d (%v), want 12345", m.Uptime, err)
	}
}

func TestStaticHostInfo(t *testing.T) {
	f := newFake(t)
	w(f.proc, "sys/kernel/hostname", "nas\n")
	w(f.proc, "sys/kernel/osrelease", "6.12.0-amd64\n")
	etc, usr := filepath.Join(t.TempDir(), "etc"), filepath.Join(t.TempDir(), "usr")
	w(usr, "os-release", "PRETTY_NAME=\"Fallback\"\n")
	cfg := Config{Proc: f.proc, Sys: f.sys, Etc: etc, UsrLib: usr}
	if s := ReadStatic(cfg); s.Hostname != "nas" || s.Kernel != "6.12.0-amd64" || s.OSPrettyName != "Fallback" {
		t.Errorf("ReadStatic() = %q %q %q", s.Hostname, s.Kernel, s.OSPrettyName)
	}
	w(etc, "os-release", "NAME=Debian\nPRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\n")
	if s := ReadStatic(cfg); s.OSPrettyName != "Debian GNU/Linux 13 (trixie)" {
		t.Errorf("OSPrettyName = %q", s.OSPrettyName)
	}
	w(f.sys, "class/dmi/id/board_vendor", "Example\n")
	w(f.sys, "class/dmi/id/board_name", "Board A\n")
	w(f.sys, "class/dmi/id/board_version", "1.0\n")
	w(f.sys, "class/dmi/id/bios_vendor", "Example Firmware\n")
	w(f.sys, "class/dmi/id/bios_version", "2.0\n")
	w(f.sys, "class/dmi/id/bios_date", "11/26/2026\n")
	s := ReadStatic(cfg)
	if s.BoardVendor != "Example" || s.BoardName != "Board A" || s.BoardVersion != "1.0" ||
		s.BIOSVendor != "Example Firmware" || s.BIOSVersion != "2.0" || s.BIOSDate != "11/26/2026" {
		t.Errorf("unexpected board or BIOS information: %+v", s)
	}
}

func newTestHub(t *testing.T, maxSubs, perOwner int) *Hub {
	d := t.TempDir() // empty /proc: collector tolerates missing files
	return NewHub(Config{Proc: d, Sys: d}, time.Second, maxSubs, perOwner)
}

func TestHubPerOwnerLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t, 10, 2)
		defer h.Close()
		_, c1, err := h.Subscribe("s1", 1)
		if err != nil {
			t.Fatal(err)
		}
		_, c2, _ := h.Subscribe("s1", 1)
		if _, _, err := h.Subscribe("s1", 1); !errors.Is(err, ErrTooManyForOwner) {
			t.Errorf("third stream of s1: %v, want ErrTooManyForOwner", err)
		}
		_, c3, err := h.Subscribe("s2", 1)
		if err != nil {
			t.Errorf("other session: %v", err)
		}
		c1()
		c1() // idempotent
		if _, c4, err := h.Subscribe("s1", 1); err != nil {
			t.Errorf("after unsubscribe: %v", err)
		} else {
			c4()
		}
		c2()
		c3()
	})
}

// A sampler that was stopped must never deliver to subscribers of a newer one.
func TestHubStaleSamplerDoesNotBroadcast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t, 10, 4)
		_, c1, _ := h.Subscribe("a", 1)
		h.mu.Lock()
		old := h.ctx
		h.mu.Unlock()
		c1() // stops generation 1
		s2, c2, _ := h.Subscribe("a", 1)
		h.broadcast(old, []byte("stale"), time.Now())
		synctest.Wait()
		select {
		case f := <-s2.C:
			t.Errorf("received %q from stopped sampler", f)
		default:
		}
		time.Sleep(2 * time.Second) // new sampler delivers
		synctest.Wait()
		select {
		case f := <-s2.C:
			if string(f) == "stale" {
				t.Error("stale frame delivered")
			}
		default:
			t.Error("no frame from current sampler")
		}
		c2()
		h.Close() // waits for all sampler goroutines
		if _, _, err := h.Subscribe("a", 1); err == nil {
			t.Error("Subscribe after Close succeeded")
		}
	})
}

func TestHubResubscribeStress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t, 10, 4)
		for range 50 {
			_, c, err := h.Subscribe("a", 1)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(700 * time.Millisecond)
			c()
		}
		h.Close()
	})
}

const mountsFixture = `sysfs /sys sysfs rw 0 0
proc /proc proc rw 0 0
/dev/sda1 / ext4 rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/sda1 /var/lib/docker/overlay2/x ext4 rw 0 0
overlay /var/lib/docker/overlay2/abc/merged overlay rw 0 0
/dev/sdb1 /mnt/disk\0401 xfs rw 0 0
/dev/sda1 /srv/bind ext4 rw 0 0
nas:/export /mnt/nas nfs4 rw 0 0
//nas/share /mnt/smb cifs rw 0 0
shfs /mnt/user fuse.shfs rw 0 0
/dev/sdc1 /mnt/broken ext4 rw 0 0
`

func TestParseMounts(t *testing.T) {
	got := parseMounts([]byte(mountsFixture))
	want := []string{"/", "/mnt/disk 1", "/mnt/nas", "/mnt/smb", "/mnt/user", "/mnt/broken"}
	if len(got) != len(want) {
		t.Fatalf("parseMounts = %+v, want mounts %v", got, want)
	}
	for i, m := range got {
		if m.mount != want[i] {
			t.Errorf("mount[%d] = %q, want %q", i, m.mount, want[i])
		}
	}
}

func FuzzUnescapeMount(f *testing.F) {
	for _, s := range []string{`/mnt/a\040b`, `\`, `\0`, `\777`, `\134\134`, "/plain"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := unescapeMount(s)
		if len(out) > len(s) {
			t.Fatalf("unescapeMount(%q) grew to %q", s, out)
		}
	})
}

func diskFixture(t *testing.T) Config {
	d := t.TempDir()
	w(d, "self/mounts", mountsFixture)
	return Config{Proc: d}
}

func TestDisksTimeoutDoesNotBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hang := make(chan struct{})
		var nasCalls atomic.Int32
		stat := func(p string) (FSStat, error) {
			switch p {
			case "/mnt/nas":
				nasCalls.Add(1)
				<-hang // hard NFS mount that does not answer
			case "/mnt/broken":
				return FSStat{}, os.ErrPermission
			}
			return FSStat{Total: 1000, Free: 400, Avail: 300}, nil
		}
		r := NewDiskReader(diskFixture(t), stat, 2*time.Second)
		start := time.Now()
		disks, err := r.Disks(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("Disks took %v, want <= timeout", d)
		}
		states := map[string]Disk{}
		for _, d := range disks {
			states[d.Mount] = d
		}
		if d := states["/"]; d.State != DiskOK || d.TotalBytes != 1000 || d.UsedBytes != 600 || d.AvailBytes != 300 {
			t.Errorf("root = %+v", d)
		}
		if states["/mnt/nas"].State != DiskTimeout || states["/mnt/broken"].State != DiskError {
			t.Errorf("nas=%q broken=%q, want timeout/error", states["/mnt/nas"].State, states["/mnt/broken"].State)
		}
		// Second request while the first statfs still hangs: no new call for that mount.
		disks, _ = r.Disks(t.Context())
		if nasCalls.Load() != 1 {
			t.Errorf("statfs on hanging mount called %d times, want 1", nasCalls.Load())
		}
		if len(disks) != 6 {
			t.Errorf("second call returned %d disks, want 6", len(disks))
		}
		close(hang) // the kernel call returns eventually
		synctest.Wait()
		if _, _ = r.Disks(t.Context()); nasCalls.Load() != 2 {
			t.Errorf("after recovery statfs called %d times, want 2", nasCalls.Load())
		}
	})
}

func TestDisksSkipsZeroBlockFS(t *testing.T) {
	r := NewDiskReader(diskFixture(t), func(string) (FSStat, error) { return FSStat{}, nil }, time.Second)
	disks, err := r.Disks(t.Context())
	if err != nil || len(disks) != 0 {
		t.Errorf("Disks() = %+v, %v; want none", disks, err)
	}
}
