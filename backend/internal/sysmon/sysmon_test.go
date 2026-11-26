package sysmon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/rapl"
)

type fake struct{ proc, sys string }

func newFake(t *testing.T) *fake {
	d := t.TempDir()
	f := &fake{filepath.Join(d, "proc"), filepath.Join(d, "sys")}
	for _, p := range []string{"proc/net", "sys/class/net/eth0", "sys/class/net/docker0", "sys/class/net/veth1",
		"sys/devices/system/cpu/cpu0/topology", "sys/devices/system/cpu/cpu1/topology", "sys/devices/system/cpu/cpu2/topology",
		"sys/devices/system/cpu/cpu3/topology"} {
		os.MkdirAll(filepath.Join(d, p), 0o755)
	}
	os.MkdirAll(filepath.Join(d, "sys/class/net/eth0/device"), 0o755) // physisch
	os.WriteFile(filepath.Join(d, "sys/class/net/eth0/speed"), []byte("1000\n"), 0o644)
	// 4 Threads = 2 Kerne mit SMT
	for cpu, core := range []int{0, 0, 1, 1} {
		w(f.sys, fmt.Sprintf("devices/system/cpu/cpu%d/topology/core_id", cpu), fmt.Sprint(core))
		w(f.sys, fmt.Sprintf("devices/system/cpu/cpu%d/topology/physical_package_id", cpu), "0")
	}
	w(f.proc, "cpuinfo", "processor\t: 0\nmodel name\t: Test CPU @ 3.00GHz\n")
	w(f.proc, "loadavg", "0.52 1.25 3.07 1/200 1234\n")
	return f
}

func w(root, rel, content string) {
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(content), 0o644)
}

// cpuStat: gesamt + 4 Threads; idle und busy je Thread vorgegeben.
func (f *fake) setCPU(busy, idle [4]uint64) {
	var tb, ti uint64
	var sb strings.Builder
	for i := range busy {
		tb, ti = tb+busy[i], ti+idle[i]
	}
	fmt.Fprintf(&sb, "cpu  %d 0 0 %d 0 0 0 0 0 0\n", tb, ti)
	for i := range busy {
		fmt.Fprintf(&sb, "cpu%d %d 0 0 %d 0 0 0 0 0 0\n", i, busy[i], idle[i])
	}
	sb.WriteString("intr 1 2 3\nctxt 5\n")
	w(f.proc, "stat", sb.String())
}

func (f *fake) setNet(ethRx, ethTx, dockRx uint64) {
	w(f.proc, "net/dev", fmt.Sprintf(`Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 5000 10 0 0 0 0 0 0 5000 10 0 0 0 0 0 0
  eth0: %d 10 0 0 0 0 0 0 %d 10 0 0 0 0 0 0
docker0: %d 10 0 0 0 0 0 0 100 10 0 0 0 0 0 0
 veth1: 99999 10 0 0 0 0 0 0 99999 10 0 0 0 0 0 0
`, ethRx, ethTx, dockRx))
}

func (f *fake) setMem() {
	w(f.proc, "meminfo", `MemTotal:        8000000 kB
MemFree:         1000000 kB
MemAvailable:    5000000 kB
Buffers:          100000 kB
Cached:          2000000 kB
SwapTotal:       1000000 kB
SwapFree:         750000 kB
SReclaimable:     200000 kB
`)
}

func sample(t *testing.T, c *Collector, at time.Time) *Frame {
	f, _ := c.Sample(context.Background(), at)
	return f
}

func TestCPUAndMemAndNet(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{0, 0, 0, 0}, [4]uint64{0, 0, 0, 0})
	f.setNet(1000, 2000, 500)
	f.setMem()
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	t0 := time.Unix(1000, 0)
	_, ok := c.Sample(context.Background(), t0)
	if ok {
		t.Fatal("erstes Sample darf kein sendbares Frame sein")
	}
	// 1 s später: cpu0 100% busy, cpu1 50%, cpu2 0%, cpu3 25%
	f.setCPU([4]uint64{100, 50, 0, 25}, [4]uint64{0, 50, 100, 75})
	f.setNet(1000+125000, 2000+250000, 500+1000)
	fr, ok := c.Sample(context.Background(), t0.Add(time.Second))
	if !ok {
		t.Fatal("zweites Sample muss sendbar sein")
	}
	want := []float64{100, 50, 0, 25}
	for i, v := range want {
		if fr.CPU.Cores[i] != v {
			t.Fatalf("thread %d: %v erwartet %v", i, fr.CPU.Cores[i], v)
		}
	}
	if fr.CPU.Total != 43.8 { // 175 von 400 Ticks
		t.Fatalf("gesamt: %v", fr.CPU.Total)
	}
	if fr.CPU.Load[1] != 1.25 {
		t.Fatalf("load: %v", fr.CPU.Load)
	}
	if fr.Mem.UsedKB != 3000000 || fr.Mem.CachedKB != 2300000 || fr.Mem.SwapUsedKB != 250000 {
		t.Fatalf("mem: %+v", fr.Mem)
	}
	// Netzwerk: nur physische Schnittstelle zählt zur Summe; lo/veth fehlen; docker0 ist sichtbar, aber nicht physisch
	if fr.Net.RxBps != 125000 || fr.Net.TxBps != 250000 {
		t.Fatalf("net summe: %v %v", fr.Net.RxBps, fr.Net.TxBps)
	}
	var names []string
	for _, n := range fr.Net.Ifaces {
		names = append(names, n.Name)
	}
	if strings.Join(names, ",") != "docker0,eth0" {
		t.Fatalf("ifaces: %v", names)
	}
	if !fr.Net.Ifaces[1].Phys || fr.Net.Ifaces[1].SpeedMbps != 1000 || fr.Net.Ifaces[0].Phys {
		t.Fatalf("flags: %+v", fr.Net.Ifaces)
	}
	// JSON gültig und vollständig
	var m map[string]any
	if err := json.Unmarshal(fr.AppendJSON(nil), &m); err != nil {
		t.Fatalf("JSON ungültig: %v\n%s", err, fr.AppendJSON(nil))
	}
	for _, k := range []string{"t", "dt", "cpu", "mem", "net", "power"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("Feld %q fehlt", k)
		}
	}
	if th := m["cpu"].(map[string]any)["threads"].([]any); len(th) != 4 {
		t.Fatalf("threads: %v", th)
	}
}

func TestCPUOfflineAndCounterReset(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{10, 10, 10, 10}, [4]uint64{10, 10, 10, 10})
	f.setNet(1000, 1000, 0)
	f.setMem()
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	t0 := time.Unix(1000, 0)
	c.Sample(context.Background(), t0)
	// cpu3 offline (Zeile fehlt), Netzwerkzähler zurückgesetzt
	w(f.proc, "stat", "cpu  30 0 0 30 0 0 0 0 0 0\ncpu0 20 0 0 20 0 0 0 0 0 0\ncpu1 20 0 0 20 0 0 0 0 0 0\ncpu2 20 0 0 20 0 0 0 0 0 0\n")
	f.setNet(10, 10, 0)
	fr, _ := c.Sample(context.Background(), t0.Add(time.Second))
	if fr.CPU.Cores[3] != -1 {
		t.Fatalf("offline-Thread muss -1 sein: %v", fr.CPU.Cores)
	}
	if fr.Net.RxBps != 0 {
		t.Fatalf("Zähler-Reset darf keine negative/riesige Rate erzeugen: %v", fr.Net.RxBps)
	}
}

func TestInterfaceDisappears(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{}, [4]uint64{})
	f.setNet(1, 1, 1)
	f.setMem()
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	c.Sample(context.Background(), time.Unix(1, 0))
	w(f.proc, "net/dev", "h1\nh2\n  eth0: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n")
	fr := sample(t, c, time.Unix(2, 0))
	if len(fr.Net.Ifaces) != 1 || len(c.nets) != 1 {
		t.Fatalf("verschwundene Schnittstellen müssen entfernt werden: %v %d", fr.Net.Ifaces, len(c.nets))
	}
}

func TestStatic(t *testing.T) {
	f := newFake(t)
	f.setMem()
	w(f.sys, "devices/cpu_core/cpus", "0-1\n")
	w(f.sys, "devices/cpu_atom/cpus", "2\n")
	s := ReadStatic(Config{Proc: f.proc, Sys: f.sys, Etc: filepath.Join(f.proc, "etc"), UsrLib: filepath.Join(f.proc, "usrlib")})
	if s.Threads != 4 || s.Cores != 2 || s.Packages != 1 || s.CPUModel != "Test CPU @ 3.00GHz" || s.MemKB != 8000000 {
		t.Fatalf("%+v", s)
	}
	if s.Topology[1].Core != 0 || s.Topology[2].Core != 1 {
		t.Fatalf("Topologie: %+v", s.Topology)
	}
	if s.Topology[0].CoreType != "performance" || s.Topology[1].CoreType != "performance" ||
		s.Topology[2].CoreType != "efficiency" || s.Topology[3].CoreType != "" {
		t.Fatalf("unexpected hybrid core types: %+v", s.Topology)
	}
}

type fakeHelper struct{ cs []rapl.Counter }

func (h *fakeHelper) PowerCounters(context.Context) ([]rapl.Counter, error) { return h.cs, nil }

func TestPowerRAPLDirect(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{}, [4]uint64{})
	f.setNet(1, 1, 1)
	f.setMem()
	z := "class/powercap/intel-rapl:0/"
	w(f.sys, z+"name", "package-0\n")
	w(f.sys, z+"energy_uj", "1000000\n")
	w(f.sys, z+"max_energy_range_uj", "2000000\n")
	w(f.sys, "class/powercap/intel-rapl:0:0/name", "core\n")
	w(f.sys, "class/powercap/intel-rapl:0:0/energy_uj", "500000\n")
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	c.Sample(context.Background(), time.Unix(0, 0))
	// 1 s später: Package +0,9 J = 0,9 W, core +0,3 J
	w(f.sys, z+"energy_uj", "1900000\n")
	w(f.sys, "class/powercap/intel-rapl:0:0/energy_uj", "800000\n")
	fr := sample(t, c, time.Unix(1, 0))
	if !fr.Power.Available || fr.Power.TotalSource != "rapl-package" || fr.Power.TotalW != 0.9 {
		t.Fatalf("power: %+v", fr.Power)
	}
	if len(fr.Power.Sources) != 2 || !fr.Power.Sources[1].Nested {
		t.Fatalf("sources: %+v", fr.Power.Sources)
	}
	// Überlauf: 1,9 Mio -> 0,1 Mio bei max 2 Mio = 0,2 J in 1 s
	w(f.sys, z+"energy_uj", "100000\n")
	fr = sample(t, c, time.Unix(2, 0))
	if got := fr.Power.TotalW; got < 0.199 || got > 0.201 {
		t.Fatalf("Überlauf falsch behandelt: %v", got)
	}
	var m map[string]any
	if err := json.Unmarshal(fr.AppendJSON(nil), &m); err != nil {
		t.Fatalf("JSON: %v", err)
	}
}

func TestPowerHelperFallbackWhenDenied(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{}, [4]uint64{})
	f.setNet(1, 1, 1)
	f.setMem()
	z := "class/powercap/intel-rapl:0/"
	w(f.sys, z+"name", "package-0\n")
	w(f.sys, z+"energy_uj", "1\n")
	os.Chmod(filepath.Join(f.sys, z+"energy_uj"), 0o000) // wie seit Kernel 5.10: nur root
	if os.Geteuid() == 0 {
		t.Skip("als root ist die Datei trotzdem lesbar - Denied-Pfad nicht testbar")
	}
	h := &fakeHelper{cs: []rapl.Counter{{ID: "intel-rapl:0", Name: "package-0", EnergyUJ: 0, MaxUJ: 1 << 40}}}
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys, Helper: h})
	defer c.Close()
	c.Sample(context.Background(), time.Unix(0, 0))
	h.cs[0].EnergyUJ = 10_000_000
	fr := sample(t, c, time.Unix(1, 0))
	if fr.Power.TotalW != 10 {
		t.Fatalf("über Helper: %+v", fr.Power)
	}
	// ohne Helper: verständlicher Hinweis statt Absturz
	c2 := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c2.Close()
	c2.Sample(context.Background(), time.Unix(0, 0))
	fr = sample(t, c2, time.Unix(1, 0))
	if fr.Power.Available || !strings.Contains(fr.Power.Note, "Helper") {
		t.Fatalf("Hinweis fehlt: %+v", fr.Power)
	}
}

func TestPowerBatteryAndHwmon(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{}, [4]uint64{})
	f.setNet(1, 1, 1)
	f.setMem()
	w(f.sys, "class/power_supply/BAT0/type", "Battery\n")
	w(f.sys, "class/power_supply/BAT0/status", "Discharging\n")
	w(f.sys, "class/power_supply/BAT0/current_now", "1500000\n")  // µA
	w(f.sys, "class/power_supply/BAT0/voltage_now", "11000000\n") // µV -> 16,5 W
	w(f.sys, "class/hwmon/hwmon3/name", "amdgpu\n")
	w(f.sys, "class/hwmon/hwmon3/power1_average", "42000000\n")
	w(f.sys, "class/hwmon/hwmon3/power1_label", "PPT\n")
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	c.Sample(context.Background(), time.Unix(0, 0))
	fr := sample(t, c, time.Unix(1, 0))
	if fr.Power.TotalSource != "battery" || fr.Power.TotalW != 16.5 {
		t.Fatalf("Batterie: %+v", fr.Power)
	}
	var gpu bool
	for _, s := range fr.Power.Sources {
		if s.Kind == "hwmon" && s.Name == "PPT" && s.Watts == 42 {
			gpu = true
		}
	}
	if !gpu {
		t.Fatalf("hwmon fehlt: %+v", fr.Power.Sources)
	}
}

func TestNoPowerSensorsInVM(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{}, [4]uint64{})
	f.setNet(1, 1, 1)
	f.setMem()
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	c.Sample(context.Background(), time.Unix(0, 0))
	fr := sample(t, c, time.Unix(1, 0))
	if fr.Power.Available || fr.Power.Note == "" {
		t.Fatalf("erwartet Hinweis ohne Sensoren: %+v", fr.Power)
	}
}

func TestHubLifecycle(t *testing.T) {
	f := newFake(t)
	f.setCPU([4]uint64{1, 1, 1, 1}, [4]uint64{1, 1, 1, 1})
	f.setNet(1, 1, 1)
	f.setMem()
	h := NewHub(Config{Proc: f.proc, Sys: f.sys}, 250*time.Millisecond, 2, 0)
	s1, cancel1, err := h.Subscribe("a", 1)
	if err != nil {
		t.Fatal(err)
	}
	s2, cancel2, _ := h.Subscribe("b", 2)
	if _, _, err := h.Subscribe("c", 1); err != ErrTooManySubscribers {
		t.Fatalf("Limit: %v", err)
	}
	get := func(s *Sub) []byte {
		select {
		case b := <-s.C:
			return b
		case <-time.After(3 * time.Second):
			t.Fatal("kein Frame empfangen")
			return nil
		}
	}
	var m map[string]any
	if err := json.Unmarshal(get(s1), &m); err != nil {
		t.Fatalf("Frame kein JSON: %v", err)
	}
	get(s2) // every=2: erstes Frame kommt sofort
	cancel1()
	cancel2()
	if h.Subscribers() != 0 {
		t.Fatal("Abonnenten nicht entfernt")
	}
	h.Close()
}

func BenchmarkSampleAndEncode(b *testing.B) {
	f := &fake{}
	d := b.TempDir()
	f.proc, f.sys = filepath.Join(d, "proc"), filepath.Join(d, "sys")
	os.MkdirAll(filepath.Join(f.proc, "net"), 0o755)
	var sb strings.Builder
	sb.WriteString("cpu  1000 0 500 8000 10 0 5 0 0 0\n")
	for i := range 16 {
		fmt.Fprintf(&sb, "cpu%d %d 0 30 500 0 0 0 0 0 0\n", i, 100+i)
	}
	sb.WriteString("intr 1\n")
	w(f.proc, "stat", sb.String())
	w(f.proc, "loadavg", "0.5 0.5 0.5 1/1 1\n")
	w(f.proc, "uptime", "100.5 50.0\n")
	w(f.proc, "meminfo", "MemTotal: 1000 kB\nMemAvailable: 500 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n")
	w(f.proc, "net/dev", "h\nh\n eth0: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n")
	c := NewCollector(Config{Proc: f.proc, Sys: f.sys})
	defer c.Close()
	ctx := context.Background()
	now := time.Unix(0, 0)
	c.Sample(ctx, now)
	buf := make([]byte, 0, 2048)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		now = now.Add(time.Second)
		fr, _ := c.Sample(ctx, now)
		buf = fr.AppendJSON(buf[:0])
	}
}
