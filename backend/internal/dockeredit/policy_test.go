package dockeredit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
const shippedPolicy = `{"bindRoots":["/srv","/mnt","/media","/home"],"allowHostNetwork":false,"allowCapAdd":[],"allowDevices":[],"allowLabelPrefixes":[],"backupRetentionDays":7,"registries":["docker.io","ghcr.io","lscr.io","quay.io"]}`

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

// TestPolicyRegistries covers P-N7: a missing key and [] keep pulling off
// with a valid policy; an invalid entry rejects the whole policy.
func TestPolicyRegistries(t *testing.T) {
	const base = `"bindRoots":["/srv"],"backupRetentionDays":7`
	tests := []struct {
		name    string
		value   string // "" = key missing
		ok      bool
		set     bool
		entries int
	}{
		{"missing", "", true, false, 0},
		{"empty", `[]`, true, true, 0},
		{"shipped", `["docker.io","ghcr.io","lscr.io","quay.io"]`, true, true, 4},
		{"localhost", `["localhost"]`, false, false, 0},
		{"ip", `["1.2.3.4"]`, false, false, 0},
		{"index alias", `["index.docker.io"]`, false, false, 0},
		{"port", `["ghcr.io:443"]`, false, false, 0},
		{"upper", `["GHCR.io"]`, false, false, 0},
		{"no dot", `["nas"]`, false, false, 0},
		{"duplicate", `["ghcr.io","ghcr.io"]`, false, false, 0},
		{"17 entries", `["a1.io","a2.io","a3.io","a4.io","a5.io","a6.io","a7.io","a8.io","a9.io","b1.io","b2.io","b3.io","b4.io","b5.io","b6.io","b7.io","b8.io"]`, false, false, 0},
		{"null", `null`, true, false, 0},
		{"not a list", `"docker.io"`, false, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content := "{" + base + "}"
			if tc.value != "" {
				content = "{" + base + `,"registries":` + tc.value + "}"
			}
			p, err := LoadPolicy(writePolicy(t, content, 0o644), fakeOwner(0, 0))
			if (err == nil) != tc.ok {
				t.Fatalf("LoadPolicy(%s) error = %v, want ok %v", content, err, tc.ok)
			}
			if err != nil {
				return
			}
			regs, set := p.PullRegistries()
			if set != tc.set || len(regs) != tc.entries {
				t.Errorf("PullRegistries() = %v, %v; want %d entries, set %v", regs, set, tc.entries, tc.set)
			}
		})
	}
}

func FuzzPolicyRegistry(f *testing.F) {
	for _, s := range []string{"docker.io", "localhost", "1.2.3.4", "index.docker.io", "a-.io", "x.y.z", "GHCR.io"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, r string) {
		if !validRegistry(r) {
			return
		}
		if strings.ContainsAny(r, ":/@[]ABCDEFGHIJKLMNOPQRSTUVWXYZ") || !strings.Contains(r, ".") || r == "index.docker.io" {
			t.Fatalf("validRegistry(%q) = true", r)
		}
		// Every valid entry is a domain the pull normalisation can produce.
		if p, vs := NormalizePullRef(r+"/app:1", []string{r}); len(vs) != 0 || p.Domain != r {
			t.Fatalf("registry %q not reachable: %+v %v", r, p, vs)
		}
	})
}

// CU-T-6: updateCheck is optional; other intervals, types and unknown fields
// reject the whole policy (container-update spec §6.1).
func TestPolicyUpdateCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		value    string
		ok       bool
		interval int // 0: check off
	}{
		"missing":       {"", true, 0},
		"null":          {"null", true, 0},
		"minimum":       {`{"intervalHours":6}`, true, 6},
		"maximum":       {`{"intervalHours":168}`, true, 168},
		"too short":     {`{"intervalHours":5}`, false, 0},
		"too long":      {`{"intervalHours":169}`, false, 0},
		"empty":         {`{}`, false, 0},
		"text":          {`{"intervalHours":"24"}`, false, 0},
		"fraction":      {`{"intervalHours":24.5}`, false, 0},
		"unknown field": {`{"intervalHours":24,"x":1}`, false, 0},
	} {
		content := shippedPolicy
		if tc.value != "" {
			content = strings.TrimSuffix(shippedPolicy, "}") + `,"updateCheck":` + tc.value + "}"
		}
		var p Policy
		err := decodeStrict(strings.NewReader(content), maxPolicySize, &p)
		if err == nil {
			err = p.validate()
		}
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		got := 0
		if err == nil && p.UpdateCheck != nil {
			got = p.UpdateCheck.IntervalHours
		}
		if tc.ok && got != tc.interval {
			t.Errorf("%s: interval = %d, want %d", name, got, tc.interval)
		}
	}
}
