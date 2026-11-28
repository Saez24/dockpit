package dockeredit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// fakeOwner reports every file as owned by uid:gid.
func fakeOwner(uid, gid uint32) OwnerFunc {
	return func(fs.FileInfo) (uint32, uint32, bool) { return uid, gid, true }
}

func writePolicy(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "dockpit")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "container-policy.json")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// shippedPolicy mirrors packaging/container-policy.json.
const shippedPolicy = `{"bindRoots":["/srv","/mnt","/media","/home"],"allowHostNetwork":false,"allowCapAdd":[],"allowDevices":[],"allowLabelPrefixes":[],"backupRetentionDays":7}`

func TestLoadPolicy(t *testing.T) {
	tests := []struct {
		name    string
		content string
		mode    os.FileMode
		owner   OwnerFunc
		ok      bool
	}{
		{"shipped defaults", shippedPolicy, 0o644, fakeOwner(0, 0), true},
		{"with releases", `{"bindRoots":["/srv","/home"],"allowHostNetwork":true,"allowCapAdd":["NET_ADMIN"],"allowDevices":["/dev/dri"],"allowLabelPrefixes":["traefik.","caddy"],"backupRetentionDays":90}`, 0o644, fakeOwner(0, 0), true},
		{"not root owner", shippedPolicy, 0o644, fakeOwner(1000, 0), false},
		{"not root group", shippedPolicy, 0o644, fakeOwner(0, 100), false},
		{"group writable", shippedPolicy, 0o664, fakeOwner(0, 0), false},
		{"other writable", shippedPolicy, 0o646, fakeOwner(0, 0), false},
		{"unknown field", `{"bindRoots":[],"backupRetentionDays":7,"allowPrivileged":true}`, 0o644, fakeOwner(0, 0), false},
		{"duplicate key", `{"bindRoots":[],"backupRetentionDays":7,"backupRetentionDays":8}`, 0o644, fakeOwner(0, 0), false},
		{"retention missing", `{"bindRoots":["/srv"]}`, 0o644, fakeOwner(0, 0), false},
		{"retention 91", `{"bindRoots":[],"backupRetentionDays":91}`, 0o644, fakeOwner(0, 0), false},
		{"root slash", `{"bindRoots":["/"],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"root relative", `{"bindRoots":["srv"],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"root unclean", `{"bindRoots":["/srv/"],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"root dotdot", `{"bindRoots":["/srv/../etc"],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"cap forbidden", `{"bindRoots":[],"allowCapAdd":["SYS_ADMIN"],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"cap with prefix", `{"bindRoots":[],"allowCapAdd":["CAP_NET_ADMIN"],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"device not in set", `{"bindRoots":[],"allowDevices":["/dev/sda"],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"label prefix not in set", `{"bindRoots":[],"allowLabelPrefixes":["com.docker."],"backupRetentionDays":7}`, 0o644, fakeOwner(0, 0), false},
		{"trailing data", shippedPolicy + `{}`, 0o644, fakeOwner(0, 0), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := writePolicy(t, tc.content, tc.mode)
			pol, err := LoadPolicy(p, tc.owner)
			if (err == nil) != tc.ok {
				t.Fatalf("LoadPolicy() err = %v, want ok=%v", err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrPolicy) {
				t.Errorf("LoadPolicy() err = %v, want ErrPolicy", err)
			}
			if err == nil && pol == nil {
				t.Error("LoadPolicy() returned nil policy without error")
			}
		})
	}
}

func TestLoadPolicyFileSystem(t *testing.T) {
	root := fakeOwner(0, 0)
	t.Run("symlink file", func(t *testing.T) {
		p := writePolicy(t, shippedPolicy, 0o644)
		link := filepath.Join(filepath.Dir(p), "link.json")
		if err := os.Symlink(p, link); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPolicy(link, root); !errors.Is(err, ErrPolicy) {
			t.Errorf("LoadPolicy(symlink) err = %v, want ErrPolicy", err)
		}
	})
	t.Run("symlink directory", func(t *testing.T) {
		p := writePolicy(t, shippedPolicy, 0o644)
		linkDir := filepath.Join(t.TempDir(), "etc-link")
		if err := os.Symlink(filepath.Dir(p), linkDir); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPolicy(filepath.Join(linkDir, filepath.Base(p)), root); !errors.Is(err, ErrPolicy) {
			t.Errorf("LoadPolicy(symlinked dir) err = %v, want ErrPolicy", err)
		}
	})
	t.Run("writable directory", func(t *testing.T) {
		p := writePolicy(t, shippedPolicy, 0o644)
		if err := os.Chmod(filepath.Dir(p), 0o775); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPolicy(p, root); !errors.Is(err, ErrPolicy) {
			t.Errorf("LoadPolicy(writable dir) err = %v, want ErrPolicy", err)
		}
	})
	t.Run("directory instead of file", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(dir, "p.json")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPolicy(sub, root); !errors.Is(err, ErrPolicy) {
			t.Errorf("LoadPolicy(dir) err = %v, want ErrPolicy", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := LoadPolicy(filepath.Join(t.TempDir(), "nope.json"), root); !errors.Is(err, ErrPolicy) {
			t.Errorf("LoadPolicy(missing) err = %v, want ErrPolicy", err)
		}
	})
	t.Run("too large", func(t *testing.T) {
		big := `{"bindRoots":[],"backupRetentionDays":7}` + string(make([]byte, 70<<10))
		p := writePolicy(t, big, 0o644)
		if _, err := LoadPolicy(p, root); !errors.Is(err, ErrPolicy) {
			t.Errorf("LoadPolicy(too large) err = %v, want ErrPolicy", err)
		}
	})
}

func TestPolicyAllowsDevice(t *testing.T) {
	tests := []struct {
		allow []string
		dev   string
		want  bool
	}{
		{[]string{"/dev/dri"}, "/dev/dri", true},
		{[]string{"/dev/dri"}, "/dev/dri/renderD128", true},
		{[]string{"/dev/dri/renderD*"}, "/dev/dri/renderD128", true},
		{[]string{"/dev/dri/renderD*"}, "/dev/dri/card0", false},
		{[]string{"/dev/dri/renderD*"}, "/dev/dri", false},
		{[]string{"/dev/net/tun"}, "/dev/net/tun", true},
		{[]string{"/dev/dri"}, "/dev/net/tun", false},
		{nil, "/dev/dri/card0", false},
	}
	for _, tc := range tests {
		p := &Policy{AllowDevices: tc.allow}
		if got := p.allowsDevice(tc.dev); got != tc.want {
			t.Errorf("Policy%v.allowsDevice(%q) = %v, want %v", tc.allow, tc.dev, got, tc.want)
		}
	}
}

func TestCheckDevice(t *testing.T) {
	dir := DeviceInfo{Mode: fs.ModeDir | 0o755}
	char := func(maj, min uint32) DeviceInfo {
		return DeviceInfo{Mode: fs.ModeDevice | fs.ModeCharDevice | 0o660, Major: maj, Minor: min}
	}
	base := map[string]DeviceInfo{"/dev": dir, "/dev/dri": dir, "/dev/net": dir}
	stat := func(extra map[string]DeviceInfo) DeviceStatFunc {
		return func(p string) (DeviceInfo, error) {
			if d, ok := extra[p]; ok {
				return d, nil
			}
			if d, ok := base[p]; ok {
				return d, nil
			}
			return DeviceInfo{}, fs.ErrNotExist
		}
	}
	tests := []struct {
		name  string
		path  string
		extra map[string]DeviceInfo
		ok    bool
	}{
		{"render node", "/dev/dri/renderD128", map[string]DeviceInfo{"/dev/dri/renderD128": char(226, 128)}, true},
		{"card", "/dev/dri/card0", map[string]DeviceInfo{"/dev/dri/card0": char(226, 0)}, true},
		{"wrong major", "/dev/dri/card0", map[string]DeviceInfo{"/dev/dri/card0": char(8, 0)}, false},
		{"block device", "/dev/dri/card0", map[string]DeviceInfo{"/dev/dri/card0": {Mode: fs.ModeDevice, Major: 226}}, false},
		{"symlink", "/dev/dri/card0", map[string]DeviceInfo{"/dev/dri/card0": {Mode: fs.ModeSymlink}}, false},
		{"regular file", "/dev/dri/card0", map[string]DeviceInfo{"/dev/dri/card0": {}}, false},
		{"symlinked dri dir", "/dev/dri/card0", map[string]DeviceInfo{"/dev/dri": {Mode: fs.ModeSymlink}, "/dev/dri/card0": char(226, 0)}, false},
		{"tun", "/dev/net/tun", map[string]DeviceInfo{"/dev/net/tun": char(10, 200)}, true},
		{"tun wrong minor", "/dev/net/tun", map[string]DeviceInfo{"/dev/net/tun": char(10, 229)}, false},
		{"dri dir", "/dev/dri", nil, true},
		{"dri dir symlink", "/dev/dri", map[string]DeviceInfo{"/dev/dri": {Mode: fs.ModeSymlink}}, false},
		{"by-path", "/dev/dri/by-path/x", nil, false},
		{"missing", "/dev/dri/card9", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckDevice(tc.path, stat(tc.extra))
			if (err == nil) != tc.ok {
				t.Errorf("CheckDevice(%q) err = %v, want ok=%v", tc.path, err, tc.ok)
			}
		})
	}
}

func TestSplitDev(t *testing.T) {
	// makedev(226, 128) and makedev(259, 70000) in the glibc layout.
	mk := func(maj, min uint64) uint64 {
		return (min & 0xff) | ((maj & 0xfff) << 8) | ((min &^ 0xff) << 12) | ((maj &^ 0xfff) << 32)
	}
	for _, c := range [][2]uint32{{226, 128}, {10, 200}, {259, 70000}, {4095, 1 << 19}} {
		maj, min := splitDev(mk(uint64(c[0]), uint64(c[1])))
		if maj != c[0] || min != c[1] {
			t.Errorf("splitDev(makedev(%d,%d)) = %d:%d", c[0], c[1], maj, min)
		}
	}
}

func TestExpandDevices(t *testing.T) {
	dir := DeviceInfo{Mode: fs.ModeDir | 0o755}
	char := func(maj, min uint32) DeviceInfo {
		return DeviceInfo{Mode: fs.ModeDevice | fs.ModeCharDevice | 0o660, Major: maj, Minor: min}
	}
	nodes := map[string]DeviceInfo{
		"/dev": dir, "/dev/dri": dir, "/dev/net": dir,
		"/dev/dri/card0": char(226, 0), "/dev/dri/renderD128": char(226, 128), "/dev/net/tun": char(10, 200),
	}
	stat := func(p string) (DeviceInfo, error) {
		if d, ok := nodes[p]; ok {
			return d, nil
		}
		return DeviceInfo{}, fs.ErrNotExist
	}
	list := func(names ...string) DirLister {
		return func(string) ([]string, error) { return names, nil }
	}

	got, adj, err := ExpandDevices([]Device{{"/dev/dri", "rw"}, {"/dev/net/tun", "rw"}}, list("by-path", "renderD128", "card0"), stat)
	if err != nil {
		t.Fatal(err)
	}
	want := []Device{{"/dev/dri/card0", "rw"}, {"/dev/dri/renderD128", "rw"}, {"/dev/net/tun", "rw"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ExpandDevices = %v, want %v", got, want)
	}
	if len(adj) != 1 || adj[0].Old != "/dev/dri" || adj[0].New != "/dev/dri/card0,/dev/dri/renderD128" {
		t.Errorf("adjustments = %v", adj)
	}
	// Explicit entries keep their own permissions.
	got, _, err = ExpandDevices([]Device{{"/dev/dri", "rw"}, {"/dev/dri/card0", "r"}}, list("card0", "renderD128"), stat)
	if err != nil || !reflect.DeepEqual(got, []Device{{"/dev/dri/renderD128", "rw"}, {"/dev/dri/card0", "r"}}) {
		t.Errorf("explicit entry: %v, %v", got, err)
	}

	nodes["/dev/dri/card1"] = DeviceInfo{Mode: fs.ModeSymlink}
	if _, _, err := ExpandDevices([]Device{{"/dev/dri", "rw"}}, list("card0", "card1"), stat); !errors.Is(err, ErrDevice) {
		t.Errorf("symlinked node inside /dev/dri: err = %v, want ErrDevice", err)
	}
	if _, _, err := ExpandDevices([]Device{{"/dev/dri", "rw"}}, list(), stat); !errors.Is(err, ErrDevice) {
		t.Errorf("empty /dev/dri: err = %v, want ErrDevice", err)
	}
	if _, _, err := ExpandDevices([]Device{{"/dev/dri", "rw"}}, func(string) ([]string, error) { return nil, fs.ErrPermission }, stat); !errors.Is(err, ErrDevice) {
		t.Errorf("list error: err = %v, want ErrDevice", err)
	}

	// The directory itself never reaches the create body.
	s := validSpec()
	s.Devices = []Device{{"/dev/dri", "rw"}}
	if _, err := Build(s, testJobID, nil); !errors.Is(err, ErrBuild) {
		t.Errorf("Build with /dev/dri: err = %v, want ErrBuild", err)
	}
}
