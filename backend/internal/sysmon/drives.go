package sysmon

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/drivesmart"
)

// Drive describes a whole block device and the measured usage of its local mounted filesystems.
type Drive struct {
	Device          string   `json:"device"`
	Model           string   `json:"model,omitempty"`
	CapacityBytes   uint64   `json:"capacityBytes"`
	UsedBytes       *uint64  `json:"usedBytes,omitempty"`
	FilesystemBytes *uint64  `json:"filesystemBytes,omitempty"`
	SMART           string   `json:"smart"`
	TemperatureC    *float64 `json:"temperatureC,omitempty"`
}

// Drives lists disks presented to Linux and attributes mounted filesystem usage where the device mapping is direct.
func (d *DiskReader) Drives(ctx context.Context, cfg Config) ([]Drive, error) {
	cfg = cfg.withDefaults()
	drives, deviceOwners, err := readDrives(ctx, cfg.Sys, true)
	if err != nil || len(drives) == 0 {
		return drives, err
	}
	// Failure to measure mounted filesystems leaves the inventory usable.
	if b, err := os.ReadFile(filepath.Join(cfg.Proc, "self/mountinfo")); err == nil {
		mounts := physicalMounts(b, deviceOwners)
		measurements := d.measure(ctx, mounts)
		attributeDriveUsage(drives, deviceOwners, mounts, measurements)
	}
	if helper, ok := cfg.Helper.(interface {
		DriveSMART(context.Context) (map[string]drivesmart.Reading, error)
	}); ok {
		// Missing tool, older helper or unsupported hardware leave SMART unknown.
		readings, err := helper.DriveSMART(ctx)
		if err != nil && ctx.Err() == nil {
			d.warnSMART(ctx, err)
		}
		for i := range drives {
			drive := &drives[i]
			reading := readings[drive.Device]
			if reading.Passed != nil {
				drive.SMART = "failed"
				if *reading.Passed {
					drive.SMART = "passed"
				}
			}
			if drive.TemperatureC == nil {
				drive.TemperatureC = reading.TemperatureC
			}
		}
	}
	return drives, nil
}

func (d *DiskReader) warnSMART(ctx context.Context, err error) {
	now := time.Now()
	d.mu.Lock()
	if now.Before(d.nextSMARTWarning) {
		d.mu.Unlock()
		return
	}
	d.nextSMARTWarning = now.Add(time.Minute)
	d.mu.Unlock()
	slog.WarnContext(ctx, "SMART helper request failed", "err", err)
}

// DriveDevices discovers whole block device paths for the local SMART reader.
func DriveDevices(ctx context.Context) []string {
	drives, _, _ := readDrives(ctx, "/sys", false)
	devices := make([]string, 0, len(drives))
	for _, drive := range drives {
		devices = append(devices, drive.Device)
	}
	return devices
}

// readDrives indexes whole disks and their partitions by Linux major:minor number.
func readDrives(ctx context.Context, sys string, details bool) ([]Drive, map[string]int, error) {
	class := filepath.Join(sys, "class/block")
	entries, err := os.ReadDir(class)
	drives := make([]Drive, 0)
	if os.IsNotExist(err) {
		return drives, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read block inventory: %w", err)
	}
	deviceOwners := make(map[string]int)
	whole := make(map[string]int)
	partitions := make(map[string]string)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		path := filepath.Join(class, entry.Name())
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !hardwareBlockPath(sys, resolved) {
			continue // includes devices removed during enumeration and software-created block devices
		}
		dev := readFirstLine(filepath.Join(path, "dev"))
		if readFirstLine(filepath.Join(path, "partition")) != "" {
			if dev != "" {
				partitions[dev] = filepath.Dir(resolved)
			}
			continue
		}
		sectors, err := strconv.ParseUint(readFirstLine(filepath.Join(path, "size")), 10, 64)
		if err != nil || sectors == 0 || sectors > math.MaxUint64/512 {
			continue
		}
		index := len(drives)
		drive := Drive{Device: "/dev/" + entry.Name(), CapacityBytes: sectors * 512, SMART: "unknown"}
		if details {
			drive.Model = readFirstLine(filepath.Join(path, "device/model"))
			drive.TemperatureC = driveTemperature(ctx, path)
		}
		drives = append(drives, drive)
		whole[resolved] = index
		if dev != "" {
			deviceOwners[dev] = index
		}
	}
	for dev, parent := range partitions {
		if index, ok := whole[parent]; ok {
			deviceOwners[dev] = index
		}
	}
	return drives, deviceOwners, nil
}

// hardwareBlockPath reports whether the kernel presents the device on a hardware bus rather than as a software block device.
func hardwareBlockPath(sys, path string) bool {
	relative, err := filepath.Rel(filepath.Join(sys, "devices"), path)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return false
	}
	first, _, _ := strings.Cut(relative, string(os.PathSeparator))
	return first != "virtual"
}

// driveTemperature reads the primary hwmon sensor attached to the specific device.
func driveTemperature(ctx context.Context, path string) *float64 {
	for _, pattern := range []string{"device/hwmon/hwmon*/temp1_input", "device/hwmon*/temp1_input"} {
		paths, _ := filepath.Glob(filepath.Join(path, pattern))
		for _, sensor := range paths {
			if ctx.Err() != nil {
				return nil
			}
			value, err := strconv.ParseInt(readFirstLine(sensor), 10, 64)
			if err == nil && value >= -40_000 && value <= 150_000 {
				celsius := float64(value) / 1000
				return &celsius
			}
		}
	}
	return nil
}

// physicalMounts selects distinct filesystem device numbers with an unambiguous local owner.
func physicalMounts(b []byte, deviceOwners map[string]int) []mountEntry {
	var mounts []mountEntry
	seenMounts := make(map[string]bool)
	coveredMounts := make(map[string]bool)
	seenDevices := make(map[string]bool)
	for line := range strings.SplitSeq(string(b), "\n") {
		left, right, found := strings.Cut(line, " - ")
		fields, fs := strings.Fields(left), strings.Fields(right)
		if !found || len(fields) < 6 || len(fs) < 2 {
			continue
		}
		mount := unescapeMount(fields[4])
		if seenMounts[mount] {
			coveredMounts[mount] = true
		}
		seenMounts[mount] = true
		dev := fields[2]
		if _, known := deviceOwners[dev]; !known || len(mounts) >= maxMounts || seenDevices[dev] || fields[3] != "/" ||
			!filepath.IsAbs(mount) || kernelPath(mount) || !directFilesystem(fs[0]) {
			continue
		}
		seenDevices[dev] = true
		mounts = append(mounts, mountEntry{device: dev, mount: mount, fsType: fs[0]})
	}
	filtered := mounts[:0]
	for _, mount := range mounts {
		if !coveredMounts[mount.mount] {
			filtered = append(filtered, mount)
		}
	}
	return filtered
}

// directFilesystem reports whether the mounted filesystem can be attributed to its block device.
func directFilesystem(fs string) bool {
	switch fs {
	case "ext2", "ext3", "ext4", "xfs", "vfat", "exfat", "ntfs", "ntfs3", "f2fs":
		return true
	default:
		return false
	}
}

// attributeDriveUsage combines successful measurements without assuming a missing measurement is zero.
func attributeDriveUsage(drives []Drive, owners map[string]int, mounts []mountEntry, measured []Disk) {
	counts := make(map[string]Disk, len(measured))
	for _, disk := range measured {
		counts[disk.Device] = disk
	}
	skipped := make(map[int]bool)
	for _, mount := range mounts {
		i := owners[mount.device]
		drive := &drives[i]
		stats, ok := counts[mount.device]
		if !ok || stats.State != DiskOK || skipped[i] {
			skipped[i] = true
			drive.UsedBytes, drive.FilesystemBytes = nil, nil
			continue
		}
		if drive.UsedBytes == nil {
			drive.UsedBytes, drive.FilesystemBytes = new(uint64), new(uint64)
		}
		if stats.TotalBytes > drive.CapacityBytes-*drive.FilesystemBytes {
			skipped[i] = true
			drive.UsedBytes, drive.FilesystemBytes = nil, nil
			continue
		}
		*drive.UsedBytes += stats.UsedBytes
		*drive.FilesystemBytes += stats.TotalBytes
	}
}
