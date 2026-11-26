// Package system liefert Host-Metriken direkt aus /proc und per statfs.
// Bewusst ohne externe Abhängigkeiten.
package system

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Info struct {
	Hostname  string    `json:"hostname"`
	Kernel    string    `json:"kernel"`
	OS        string    `json:"os"`
	UptimeSec float64   `json:"uptimeSec"`
	Load      [3]string `json:"load"`
	CPUCount  int       `json:"cpuCount"`
	Time      time.Time `json:"time"`
}

type Memory struct {
	TotalKB     uint64 `json:"totalKB"`
	AvailableKB uint64 `json:"availableKB"`
	SwapTotalKB uint64 `json:"swapTotalKB"`
	SwapFreeKB  uint64 `json:"swapFreeKB"`
}

type Disk struct {
	Mount     string `json:"mount"`
	Device    string `json:"device"`
	FSType    string `json:"fsType"`
	TotalByte uint64 `json:"totalBytes"`
	FreeByte  uint64 `json:"freeBytes"`
}

type NetIface struct {
	Name    string `json:"name"`
	RxBytes uint64 `json:"rxBytes"`
	TxBytes uint64 `json:"txBytes"`
}

// CPUSample sind kumulative Jiffies; Auslastung = Delta zweier Samples.
type CPUSample struct {
	Idle  uint64 `json:"idle"`
	Total uint64 `json:"total"`
}

func GetInfo() Info {
	host, _ := os.Hostname()
	i := Info{Hostname: host, Time: time.Now()}
	i.Kernel = readTrim("/proc/sys/kernel/osrelease")
	i.OS = osPrettyName()
	if f := strings.Fields(readTrim("/proc/uptime")); len(f) > 0 {
		i.UptimeSec, _ = strconv.ParseFloat(f[0], 64)
	}
	if f := strings.Fields(readTrim("/proc/loadavg")); len(f) >= 3 {
		copy(i.Load[:], f[:3])
	}
	i.CPUCount = cpuCount()
	return i
}

func GetMemory() Memory {
	var m Memory
	scanKV("/proc/meminfo", func(k string, v uint64) {
		switch k {
		case "MemTotal":
			m.TotalKB = v
		case "MemAvailable":
			m.AvailableKB = v
		case "SwapTotal":
			m.SwapTotalKB = v
		case "SwapFree":
			m.SwapFreeKB = v
		}
	})
	return m
}

func GetCPU() CPUSample {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return CPUSample{}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var total, idle uint64
		for i, s := range fields[1:] {
			v, _ := strconv.ParseUint(s, 10, 64)
			total += v
			if i == 3 || i == 4 { // idle + iowait
				idle += v
			}
		}
		return CPUSample{Idle: idle, Total: total}
	}
	return CPUSample{}
}

var skipFS = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true,
	"cgroup": true, "cgroup2": true, "overlay": true, "squashfs": true, "mqueue": true,
	"securityfs": true, "debugfs": true, "tracefs": true, "pstore": true, "bpf": true,
	"autofs": true, "hugetlbfs": true, "configfs": true, "fusectl": true, "efivarfs": true,
	"binfmt_misc": true, "nsfs": true, "ramfs": true,
}

func GetDisks() []Disk {
	f, err := os.Open("/proc/self/mounts")
	if err != nil {
		return nil
	}
	defer f.Close()
	seen := map[string]bool{}
	var out []Disk
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Fields(sc.Text())
		if len(p) < 3 || skipFS[p[2]] || seen[p[0]] {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(p[1], &st); err != nil || st.Blocks == 0 {
			continue
		}
		seen[p[0]] = true
		bs := uint64(st.Bsize)
		out = append(out, Disk{Mount: p[1], Device: p[0], FSType: p[2],
			TotalByte: st.Blocks * bs, FreeByte: st.Bavail * bs})
	}
	return out
}

func GetNet() []NetIface {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []NetIface
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		rx, _ := strconv.ParseUint(f[0], 10, 64)
		tx, _ := strconv.ParseUint(f[8], 10, 64)
		out = append(out, NetIface{Name: strings.TrimSpace(name), RxBytes: rx, TxBytes: tx})
	}
	return out
}

func readTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

func osPrettyName() string {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

func cpuCount() int {
	n := 0
	scanLines("/proc/cpuinfo", func(l string) {
		if strings.HasPrefix(l, "processor") {
			n++
		}
	})
	return n
}

func scanKV(path string, fn func(string, uint64)) {
	scanLines(path, func(l string) {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			return
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			return
		}
		n, _ := strconv.ParseUint(f[0], 10, 64)
		fn(k, n)
	})
}

func scanLines(path string, fn func(string)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fn(sc.Text())
	}
}
