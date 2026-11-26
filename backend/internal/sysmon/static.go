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

type Static struct {
	CPUModel string      `json:"cpuModel"`
	Threads  int         `json:"threads"`
	Cores    int         `json:"cores"`
	Packages int         `json:"packages"`
	Topology []CPUThread `json:"topology"` // welcher Thread gehört zu welchem physischen Kern
	MemKB    uint64      `json:"memTotalKB"`
}

// ReadStatic liefert unveränderliche Hardwareinfos (einmalig abrufen, nicht im Stream).
func ReadStatic(proc, sys string) Static {
	if proc == "" {
		proc = "/proc"
	}
	if sys == "" {
		sys = "/sys"
	}
	var s Static
	if b, err := os.ReadFile(filepath.Join(proc, "cpuinfo")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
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
