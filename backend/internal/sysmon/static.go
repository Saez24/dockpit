package sysmon

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type CPUThread struct {
	CPU     int `json:"cpu"`
	Core    int `json:"core"`
	Package int `json:"package"`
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
}

// ReadStatic returns host and hardware information (read once, not part of the stream).
// Missing files leave the corresponding fields empty.
func ReadStatic(cfg Config) Static {
	cfg = cfg.withDefaults()
	proc, sys := cfg.Proc, cfg.Sys
	var s Static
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
	type key struct{ pkg, core int }
	cores, pkgs := map[key]bool{}, map[int]bool{}
	for _, d := range dirs {
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(d), "cpu"))
		if err != nil {
			continue
		}
		core := readInt(filepath.Join(d, "topology/core_id"), n)
		pkg := readInt(filepath.Join(d, "topology/physical_package_id"), 0)
		s.Topology = append(s.Topology, CPUThread{CPU: n, Core: core, Package: pkg})
		cores[key{pkg, core}], pkgs[pkg] = true, true
	}
	sort.Slice(s.Topology, func(i, j int) bool { return s.Topology[i].CPU < s.Topology[j].CPU })
	s.Threads, s.Cores, s.Packages = len(s.Topology), len(cores), len(pkgs)
	return s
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
