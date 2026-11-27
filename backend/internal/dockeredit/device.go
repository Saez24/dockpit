package dockeredit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// DeviceInfo is what the device check needs from lstat(2).
type DeviceInfo struct {
	Mode         fs.FileMode
	Major, Minor uint32
}

// DeviceStatFunc lstats a path without following a final symlink. Tests
// inject fakes; production uses [LstatDevice].
type DeviceStatFunc func(path string) (DeviceInfo, error)

// LstatDevice is the production DeviceStatFunc.
func LstatDevice(path string) (DeviceInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return DeviceInfo{}, err
	}
	di := DeviceInfo{Mode: fi.Mode()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		di.Major, di.Minor = splitDev(uint64(st.Rdev))
	}
	return di, nil
}

// splitDev decodes a Linux dev_t (glibc gnu_dev_major/minor layout).
func splitDev(dev uint64) (major, minor uint32) {
	major = uint32((dev>>8)&0xfff) | uint32((dev>>32)&^0xfff)
	minor = uint32(dev&0xff) | uint32((dev>>12)&^0xff)
	return major, minor
}

// ErrDevice reports a device that is not the expected real device node.
var ErrDevice = errors.New("device check failed")

// CheckDevice verifies a released host device (spec §5.1, §9.3): no path
// component is a symlink, /dev/dri/{renderD,card}N is a character device with
// major 226, /dev/net/tun is the character device 10:200. "/dev/dri" itself
// is a real directory (Docker expands it to the device nodes inside).
func CheckDevice(path string, stat DeviceStatFunc) error {
	if !deviceShape(path) {
		return fmt.Errorf("%w: %s not releasable", ErrDevice, path)
	}
	// Every ancestor below / must be a real directory, not a symlink.
	for i := len("/dev"); i < len(path); i++ {
		if path[i] != '/' {
			continue
		}
		di, err := stat(path[:i])
		if err != nil {
			return fmt.Errorf("%w: %w", ErrDevice, err)
		}
		if !di.Mode.IsDir() {
			return fmt.Errorf("%w: %s is not a directory", ErrDevice, path[:i])
		}
	}
	di, err := stat(path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDevice, err)
	}
	if path == "/dev/dri" {
		if !di.Mode.IsDir() {
			return fmt.Errorf("%w: /dev/dri is not a directory", ErrDevice)
		}
		return nil
	}
	if di.Mode&fs.ModeDevice == 0 || di.Mode&fs.ModeCharDevice == 0 {
		return fmt.Errorf("%w: %s is not a character device", ErrDevice, path)
	}
	switch {
	case strings.HasPrefix(path, "/dev/dri/"):
		if di.Major != 226 {
			return fmt.Errorf("%w: %s has major %d", ErrDevice, path, di.Major)
		}
	case path == "/dev/net/tun":
		if di.Major != 10 || di.Minor != 200 {
			return fmt.Errorf("%w: %s is %d:%d", ErrDevice, path, di.Major, di.Minor)
		}
	}
	return nil
}

// CheckDevices runs CheckDevice for every device of s and returns
// device_type violations.
func CheckDevices(s *EditSpec, stat DeviceStatFunc) []Violation {
	var out []Violation
	for _, d := range s.Devices {
		if err := CheckDevice(d.Path, stat); err != nil {
			out = append(out, violation(CodeDeviceType, "devices["+d.Path+"]"))
		}
	}
	return out
}

// DirLister returns the entry names of a directory. Production uses
// [ListDir]; tests inject fakes.
type DirLister func(dir string) ([]string, error)

// ListDir is the production DirLister.
func ListDir(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(es))
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names, nil
}

var reDRINode = regexp.MustCompile(`^(renderD|card)[0-9]{1,4}$`)

// ExpandDevices checks every device and replaces the directory "/dev/dri"
// with its individual card*/renderD* nodes (G2), each verified as a 226:*
// character device. The directory itself never reaches the create body;
// the expansion is returned as an Adjustment for the preview. Entries that
// are already listed explicitly keep their own permissions. Any failed check
// returns ErrDevice (the caller reports device_type).
func ExpandDevices(devs []Device, list DirLister, stat DeviceStatFunc) ([]Device, []Adjustment, error) {
	explicit := map[string]bool{}
	for _, d := range devs {
		explicit[d.Path] = true
	}
	var out []Device
	var adj []Adjustment
	for _, d := range devs {
		if err := CheckDevice(d.Path, stat); err != nil {
			return nil, nil, err
		}
		if d.Path != "/dev/dri" {
			out = append(out, d)
			continue
		}
		names, err := list("/dev/dri")
		if err != nil {
			return nil, nil, fmt.Errorf("%w: list /dev/dri: %w", ErrDevice, err)
		}
		names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !reDRINode.MatchString(n) })
		slices.Sort(names)
		var added []string
		for _, n := range names {
			p := "/dev/dri/" + n
			if err := CheckDevice(p, stat); err != nil {
				return nil, nil, err
			}
			if explicit[p] {
				continue
			}
			out = append(out, Device{Path: p, Permissions: d.Permissions})
			added = append(added, p)
		}
		if len(names) == 0 {
			return nil, nil, fmt.Errorf("%w: /dev/dri has no device nodes", ErrDevice)
		}
		adj = append(adj, Adjustment{Path: "devices[/dev/dri]", Old: "/dev/dri", New: strings.Join(added, ",")})
	}
	if len(out) > maxDevices {
		return nil, nil, fmt.Errorf("%w: more than %d devices", ErrDevice, maxDevices)
	}
	return out, adj, nil
}
