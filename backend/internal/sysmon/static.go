package sysmon

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type CPUThread struct {
	CPU      int    `json:"cpu"`
	Core     int    `json:"core"`
	Package  int    `json:"package"`
	CoreType string `json:"coreType,omitempty"`
}

// Static holds host information that does not change while dockpitd runs.
type Static struct {
	Hostname     string      `json:"hostname"`
	OSPrettyName string      `json:"osPrettyName"` // PRETTY_NAME from os-release, "" if unknown
	Kernel       string      `json:"kernel"`       // kernel release (uname -r)
	CPUModel     string      `json:"cpuModel"`
	Threads      int         `json:"threads"`
	Cores        int         `json:"cores"`
	Packages     int         `json:"packages"`
	Topology     []CPUThread `json:"topology"` // welcher Thread gehört zu welchem physischen Kern
	MemKB        uint64      `json:"memTotalKB"`
	BoardVendor  string      `json:"boardVendor,omitempty"`
	BoardName    string      `json:"boardName,omitempty"`
	BoardVersion string      `json:"boardVersion,omitempty"`
	BIOSVendor   string      `json:"biosVendor,omitempty"`
	BIOSVersion  string      `json:"biosVersion,omitempty"`
	BIOSDate     string      `json:"biosDate,omitempty"`
}

// ReadStatic returns host and hardware information (read once, not part of the stream).
// Missing files leave the corresponding fields empty.
func ReadStatic(cfg Config) Static {
	cfg = cfg.withDefaults()
	proc, sys := cfg.Proc, cfg.Sys
	var s Static
	dmi := filepath.Join(sys, "class/dmi/id")
	s.BoardVendor = readFirstLine(filepath.Join(dmi, "board_vendor"))
	s.BoardName = readFirstLine(filepath.Join(dmi, "board_name"))
	s.BoardVersion = readFirstLine(filepath.Join(dmi, "board_version"))
	s.BIOSVendor = readFirstLine(filepath.Join(dmi, "bios_vendor"))
	s.BIOSVersion = readFirstLine(filepath.Join(dmi, "bios_version"))
	s.BIOSDate = readFirstLine(filepath.Join(dmi, "bios_date"))
	s.Hostname = readFirstLine(filepath.Join(proc, "sys/kernel/hostname"))
	s.Kernel = readFirstLine(filepath.Join(proc, "sys/kernel/osrelease"))
	s.OSPrettyName = osPrettyName(filepath.Join(cfg.Etc, "os-release"), filepath.Join(cfg.UsrLib, "os-release"))
	if b, err := os.ReadFile(filepath.Join(proc, "cpuinfo")); err == nil {
		for l := range strings.SplitSeq(string(b), "\n") {
			k, v, ok := strings.Cut(l, ":")
			if !ok {
				continue
			}
			switch strings.TrimSpace(k) {
			case "model name", "Model Name", "Hardware", "cpu model":
				if s.CPUModel == "" {
					s.CPUModel = strings.TrimSpace(v)
				}
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(proc, "meminfo")); err == nil {
		lines(b, func(l []byte) {
			if hasPrefix(l, "MemTotal:") {
				s.MemKB, _, _ = scanUint(l, 9)
			}
		})
	}
	dirs, _ := filepath.Glob(filepath.Join(sys, "devices/system/cpu/cpu[0-9]*"))
	performanceCPUs := readFirstLine(filepath.Join(sys, "devices/cpu_core/cpus"))
	efficiencyCPUs := readFirstLine(filepath.Join(sys, "devices/cpu_atom/cpus"))
	type key struct{ pkg, core int }
	cores, pkgs := map[key]bool{}, map[int]bool{}
	for _, d := range dirs {
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(d), "cpu"))
		if err != nil {
			continue
		}
		core := readInt(filepath.Join(d, "topology/core_id"), n)
		pkg := readInt(filepath.Join(d, "topology/physical_package_id"), 0)
		thread := CPUThread{CPU: n, Core: core, Package: pkg}
		performance, efficiency := cpuListContains(performanceCPUs, n), cpuListContains(efficiencyCPUs, n)
		switch {
		case performance && !efficiency:
			thread.CoreType = "performance"
		case efficiency && !performance:
			thread.CoreType = "efficiency"
		}
		s.Topology = append(s.Topology, thread)
		cores[key{pkg, core}], pkgs[pkg] = true, true
	}
	sort.Slice(s.Topology, func(i, j int) bool { return s.Topology[i].CPU < s.Topology[j].CPU })
	s.Threads, s.Cores, s.Packages = len(s.Topology), len(cores), len(pkgs)
	return s
}

// cpuListContains checks Linux cpulist entries such as "0-3,8,10-12".
func cpuListContains(list string, cpu int) bool {
	for entry := range strings.SplitSeq(list, ",") {
		first, last, ranged := strings.Cut(entry, "-")
		low, err := strconv.Atoi(first)
		if err != nil || low < 0 {
			continue
		}
		high := low
		if ranged {
			high, err = strconv.Atoi(last)
		}
		if err == nil && low <= cpu && cpu <= high {
			return true
		}
	}
	return false
}

func readInt(p string, def int) int {
	if v, err := strconv.Atoi(readFirstLine(p)); err == nil {
		return v
	}
	return def
}

// osPrettyName reads PRETTY_NAME from the first readable os-release file.
func osPrettyName(paths ...string) string {
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for l := range strings.SplitSeq(string(b), "\n") {
			v, ok := strings.CutPrefix(strings.TrimSpace(l), "PRETTY_NAME=")
			if !ok {
				continue
			}
			if u, err := strconv.Unquote(v); err == nil && strings.HasPrefix(v, `"`) {
				return u
			}
			return strings.Trim(v, `"'`)
		}
		return ""
	}
	return ""
}
