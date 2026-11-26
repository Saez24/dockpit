// Package sysmon sammelt Systemmetriken (CPU gesamt und je Thread, RAM, Netzwerk, Energie)
// direkt aus /proc und /sys. Ziel: minimaler Eigenverbrauch - offene Datei-Handles mit pread,
// wiederverwendete Puffer, handgeschriebener Parser und JSON-Encoder, ein gemeinsamer Sampler
// für alle Clients, der nur läuft, solange jemand zuschaut.
package sysmon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/rapl"
)

// PowerHelper liefert RAPL-Zähler, die der unprivilegierte Dienst nicht selbst lesen darf.
type PowerHelper interface {
	PowerCounters(ctx context.Context) ([]rapl.Counter, error)
}

// Config locates the host files. Empty paths select the real system locations.
type Config struct {
	Proc   string // default /proc
	Sys    string // default /sys
	Etc    string // default /etc (os-release)
	UsrLib string // default /usr/lib (fallback os-release)
	Helper PowerHelper
}

func (c Config) withDefaults() Config {
	if c.Proc == "" {
		c.Proc = "/proc"
	}
	if c.Sys == "" {
		c.Sys = "/sys"
	}
	if c.Etc == "" {
		c.Etc = "/etc"
	}
	if c.UsrLib == "" {
		c.UsrLib = "/usr/lib"
	}
	return c
}

type cpuTimes struct{ total, idle, user, sys, iowait, steal uint64 }

type netState struct {
	rx, tx       uint64
	rxBps, txBps float64
	phys, primed bool
	speed        int
	gen          uint32
}

type IfaceRate struct {
	Name      string
	RxBps     float64
	TxBps     float64
	Phys      bool
	SpeedMbps int
}

type Frame struct {
	T, DT  int64 // Unix-ms, Messintervall in ms
	Uptime int64 // seconds since boot, 0 if unknown
	CPU    struct {
		Total, User, System, IOWait, Steal float64
		Cores                              []float64 // je logischem CPU (Thread), -1 = offline
		FreqMHz                            []int     // leer, wenn keine Frequenzen verfügbar
		Load                               [3]float64
	}
	Mem struct {
		TotalKB, UsedKB, AvailKB, CachedKB, SwapTotalKB, SwapUsedKB uint64
	}
	Net struct {
		RxBps, TxBps float64
		Ifaces       []IfaceRate
	}
	Power        PowerFrame
	Temperatures temperatures
}

type Collector struct {
	cfg            Config
	stat, mem, net *reader
	load           *reader
	up             *reader
	prevCPU        []cpuTimes // Index 0 = gesamt, i+1 = cpu i
	curCPU         []cpuTimes
	present        []bool
	freq           []*reader
	freqTried      []bool
	nets           map[string]*netState
	gen            uint32
	prevT          time.Time
	primed         bool
	pw             powerCollector
	sensors        temperatureSensors
	f              Frame
}

// NewCollector returns a Collector; call Close when done.
func NewCollector(cfg Config) *Collector {
	cfg = cfg.withDefaults()
	c := &Collector{
		cfg:  cfg,
		stat: newReader(filepath.Join(cfg.Proc, "stat"), 32<<10),
		mem:  newReader(filepath.Join(cfg.Proc, "meminfo"), 4<<10),
		net:  newReader(filepath.Join(cfg.Proc, "net/dev"), 8<<10),
		load: newReader(filepath.Join(cfg.Proc, "loadavg"), 128),
		up:   newReader(filepath.Join(cfg.Proc, "uptime"), 128),
		nets: map[string]*netState{},
	}
	c.pw = newPowerCollector(cfg)
	c.sensors = findTemperatureSensors(cfg.Sys)
	return c
}

func (c *Collector) Close() {
	for _, r := range []*reader{c.stat, c.mem, c.net, c.load, c.up} {
		r.close()
	}
	for _, r := range c.freq {
		if r != nil {
			r.close()
		}
	}
	c.pw.close()
	c.sensors.close()
}

// Sample liest alle Quellen und berechnet Raten gegenüber dem letzten Aufruf.
// Der erste Aufruf liefert nur Basiswerte (Primed() == false danach false -> Frame nicht senden).
// Das Frame ist nur bis zum nächsten Sample gültig.
func (c *Collector) Sample(ctx context.Context, now time.Time) (*Frame, bool) {
	dt := now.Sub(c.prevT).Seconds()
	first := !c.primed
	f := &c.f
	f.T, f.DT = now.UnixMilli(), int64(dt*1000)

	c.sampleCPU(f, first)
	c.sampleLoad(f)
	c.sampleUptime(f)
	c.sampleMem(f)
	c.sampleNet(f, dt, first)
	c.pw.sample(ctx, &f.Power, dt, first)
	f.Temperatures = c.sensors.sample()

	c.prevT, c.primed = now, true
	return f, !first
}

// ---- CPU ----

func (c *Collector) sampleCPU(f *Frame, first bool) {
	b, err := c.stat.read()
	if err != nil {
		return
	}
	for i := range c.present {
		c.present[i] = false
	}
	lines(b, func(l []byte) {
		if !hasPrefix(l, "cpu") {
			return
		}
		i, idx := 3, 0
		if i < len(l) && l[i] != ' ' { // cpuN
			n, next, ok := scanUint(l, i)
			if !ok {
				return
			}
			idx, i = int(n)+1, next
		}
		var v [8]uint64
		for k := range 8 {
			x, next, ok := scanUint(l, i)
			if !ok {
				break
			}
			v[k], i = x, next
		}
		// user nice system idle iowait irq softirq steal
		t := cpuTimes{
			user: v[0] + v[1], sys: v[2] + v[5] + v[6], iowait: v[4], steal: v[7],
			idle:  v[3] + v[4],
			total: v[0] + v[1] + v[2] + v[3] + v[4] + v[5] + v[6] + v[7],
		}
		for len(c.curCPU) <= idx {
			c.curCPU = append(c.curCPU, cpuTimes{})
			c.prevCPU = append(c.prevCPU, cpuTimes{})
			c.present = append(c.present, false)
		}
		c.curCPU[idx], c.present[idx] = t, true
	})

	pct := func(d, tot uint64) float64 {
		if tot == 0 {
			return 0
		}
		return round1(float64(d) * 100 / float64(tot))
	}
	busy := func(cur, prev cpuTimes) (dt, db uint64) {
		if cur.total < prev.total || cur.idle < prev.idle {
			return 0, 0
		}
		dt = cur.total - prev.total
		return dt, dt - (cur.idle - prev.idle)
	}
	// Gesamtwerte aus der Summe der Thread-Zeilen: konsistent mit den angezeigten Threads
	// (die Sammelzeile "cpu" weicht auf tickless-Kernen/VMs um einzelne Ticks ab).
	var sT, sB, sU, sS, sI, sSt uint64
	f.CPU.Cores = f.CPU.Cores[:0]
	for i := 1; i < len(c.curCPU); i++ {
		v := -1.0
		if c.present[i] {
			v = 0
			cur, prev := c.curCPU[i], c.prevCPU[i]
			if dt, db := busy(cur, prev); !first && dt > 0 {
				v = pct(db, dt)
				sT, sB = sT+dt, sB+db
				sU += sub(cur.user, prev.user)
				sS += sub(cur.sys, prev.sys)
				sI += sub(cur.iowait, prev.iowait)
				sSt += sub(cur.steal, prev.steal)
			}
		}
		f.CPU.Cores = append(f.CPU.Cores, v)
	}
	if sT == 0 && c.present[0] && !first { // keine Thread-Zeilen: Sammelzeile verwenden
		cur, prev := c.curCPU[0], c.prevCPU[0]
		if dt, db := busy(cur, prev); dt > 0 {
			sT, sB = dt, db
			sU, sS = sub(cur.user, prev.user), sub(cur.sys, prev.sys)
			sI, sSt = sub(cur.iowait, prev.iowait), sub(cur.steal, prev.steal)
		}
	}
	f.CPU.Total, f.CPU.User, f.CPU.System, f.CPU.IOWait, f.CPU.Steal = 0, 0, 0, 0, 0
	if sT > 0 {
		f.CPU.Total, f.CPU.User, f.CPU.System = pct(sB, sT), pct(sU, sT), pct(sS, sT)
		f.CPU.IOWait, f.CPU.Steal = pct(sI, sT), pct(sSt, sT)
	}
	copy(c.prevCPU, c.curCPU)

	// Frequenzen (optional)
	f.CPU.FreqMHz = f.CPU.FreqMHz[:0]
	n := len(f.CPU.Cores)
	for len(c.freq) < n {
		c.freq = append(c.freq, nil)
		c.freqTried = append(c.freqTried, false)
	}
	any := false
	for i := range n {
		mhz := 0
		if c.present[i+1] {
			if !c.freqTried[i] {
				c.freqTried[i] = true
				p := filepath.Join(c.cfg.Sys, "devices/system/cpu", "cpu"+strconv.Itoa(i), "cpufreq/scaling_cur_freq")
				if _, err := os.Stat(p); err == nil {
					c.freq[i] = newReader(p, 32)
				}
			}
			if r := c.freq[i]; r != nil {
				if khz, ok := r.uint(); ok {
					mhz, any = int(khz/1000), true
				}
			}
		}
		f.CPU.FreqMHz = append(f.CPU.FreqMHz, mhz)
	}
	if !any {
		f.CPU.FreqMHz = f.CPU.FreqMHz[:0]
	}
}

func (c *Collector) sampleLoad(f *Frame) {
	b, err := c.load.read()
	if err != nil {
		return
	}
	i := 0
	for k := range 3 {
		for i < len(b) && b[i] == ' ' {
			i++
		}
		var v float64
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			v = v*10 + float64(b[i]-'0')
			i++
		}
		if i < len(b) && b[i] == '.' {
			i++
			for s := 0.1; i < len(b) && b[i] >= '0' && b[i] <= '9'; s /= 10 {
				v += float64(b[i]-'0') * s
				i++
			}
		}
		f.CPU.Load[k] = v
	}
}

func (c *Collector) sampleUptime(f *Frame) {
	f.Uptime = 0
	if b, err := c.up.read(); err == nil {
		if v, _, ok := scanUint(b, 0); ok {
			f.Uptime = int64(v)
		}
	}
}

// ---- RAM ----

func (c *Collector) sampleMem(f *Frame) {
	b, err := c.mem.read()
	if err != nil {
		return
	}
	var total, avail, free, buffers, cached, srecl, swT, swF uint64
	var haveAvail bool
	lines(b, func(l []byte) {
		k := 0
		for k < len(l) && l[k] != ':' {
			k++
		}
		if k >= len(l) {
			return
		}
		v, _, ok := scanUint(l, k)
		if !ok {
			return
		}
		switch string(l[:k]) {
		case "MemTotal":
			total = v
		case "MemAvailable":
			avail, haveAvail = v, true
		case "MemFree":
			free = v
		case "Buffers":
			buffers = v
		case "Cached":
			cached = v
		case "SReclaimable":
			srecl = v
		case "SwapTotal":
			swT = v
		case "SwapFree":
			swF = v
		}
	})
	if !haveAvail {
		avail = free + buffers + cached
	}
	m := &f.Mem
	m.TotalKB, m.AvailKB = total, avail
	m.UsedKB = sub(total, avail)
	m.CachedKB = buffers + cached + srecl
	m.SwapTotalKB, m.SwapUsedKB = swT, sub(swT, swF)
}

// ---- Netzwerk ----

func (c *Collector) sampleNet(f *Frame, dt float64, first bool) {
	b, err := c.net.read()
	if err != nil {
		return
	}
	c.gen++
	lines(b, func(l []byte) {
		k := 0
		for k < len(l) && l[k] != ':' {
			k++
		}
		if k >= len(l) || len(l) < 3 {
			return // Kopfzeilen
		}
		s := 0
		for s < k && l[s] == ' ' {
			s++
		}
		name := l[s:k]
		var v [16]uint64
		i := k + 1
		for n := range 16 {
			x, next, ok := scanUint(l, i)
			if !ok {
				break
			}
			v[n], i = x, next
		}
		st := c.nets[string(name)]
		if st == nil {
			st = &netState{}
			ns := string(name)
			c.nets[ns] = st
			if _, err := os.Stat(filepath.Join(c.cfg.Sys, "class/net", ns, "device")); err == nil {
				st.phys = true
				if b, err := os.ReadFile(filepath.Join(c.cfg.Sys, "class/net", ns, "speed")); err == nil {
					if sp, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && sp > 0 {
						st.speed = sp
					}
				}
			}
		}
		rx, tx := v[0], v[8]
		if st.primed && dt > 0 && rx >= st.rx && tx >= st.tx {
			st.rxBps, st.txBps = float64(rx-st.rx)/dt, float64(tx-st.tx)/dt
		} else {
			st.rxBps, st.txBps = 0, 0
		}
		st.rx, st.tx, st.primed, st.gen = rx, tx, true, c.gen
	})
	f.Net.Ifaces = f.Net.Ifaces[:0]
	var physRx, physTx, allRx, allTx float64
	var anyPhys bool
	for name, st := range c.nets {
		if st.gen != c.gen {
			delete(c.nets, name) // Schnittstelle verschwunden (z. B. Container beendet)
			continue
		}
		if name == "lo" || strings.HasPrefix(name, "veth") {
			continue
		}
		f.Net.Ifaces = append(f.Net.Ifaces, IfaceRate{name, st.rxBps, st.txBps, st.phys, st.speed})
		allRx, allTx = allRx+st.rxBps, allTx+st.txBps
		if st.phys {
			anyPhys = true
			physRx, physTx = physRx+st.rxBps, physTx+st.txBps
		}
	}
	slices.SortFunc(f.Net.Ifaces, func(a, b IfaceRate) int { return strings.Compare(a.Name, b.Name) })
	if anyPhys {
		f.Net.RxBps, f.Net.TxBps = physRx, physTx
	} else {
		f.Net.RxBps, f.Net.TxBps = allRx, allTx
	}
}

func sub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

func round1(v float64) float64 { return float64(int64(v*10+0.5)) / 10 }

// ---- JSON ----

// AppendJSON hängt das Frame als kompaktes JSON an b an.
func (f *Frame) AppendJSON(b []byte) []byte {
	b = append(b, `{"t":`...)
	b = strconv.AppendInt(b, f.T, 10)
	b = append(b, `,"dt":`...)
	b = strconv.AppendInt(b, f.DT, 10)
	b = append(b, `,"uptime":`...)
	b = strconv.AppendInt(b, f.Uptime, 10)
	b = append(b, `,"cpu":{"total":`...)
	b = appendF(b, f.CPU.Total, 1)
	b = append(b, `,"user":`...)
	b = appendF(b, f.CPU.User, 1)
	b = append(b, `,"system":`...)
	b = appendF(b, f.CPU.System, 1)
	b = append(b, `,"iowait":`...)
	b = appendF(b, f.CPU.IOWait, 1)
	b = append(b, `,"steal":`...)
	b = appendF(b, f.CPU.Steal, 1)
	b = append(b, `,"threads":[`...)
	for i, v := range f.CPU.Cores {
		if i > 0 {
			b = append(b, ',')
		}
		b = appendF(b, v, 1)
	}
	b = append(b, ']')
	if len(f.CPU.FreqMHz) > 0 {
		b = append(b, `,"freqMHz":[`...)
		for i, v := range f.CPU.FreqMHz {
			if i > 0 {
				b = append(b, ',')
			}
			b = strconv.AppendInt(b, int64(v), 10)
		}
		b = append(b, ']')
	}
	b = append(b, `,"load":[`...)
	for i, v := range f.CPU.Load {
		if i > 0 {
			b = append(b, ',')
		}
		b = appendF(b, v, 2)
	}
	b = append(b, `]},"mem":{"totalKB":`...)
	b = strconv.AppendUint(b, f.Mem.TotalKB, 10)
	b = append(b, `,"usedKB":`...)
	b = strconv.AppendUint(b, f.Mem.UsedKB, 10)
	b = append(b, `,"availKB":`...)
	b = strconv.AppendUint(b, f.Mem.AvailKB, 10)
	b = append(b, `,"cachedKB":`...)
	b = strconv.AppendUint(b, f.Mem.CachedKB, 10)
	b = append(b, `,"swapTotalKB":`...)
	b = strconv.AppendUint(b, f.Mem.SwapTotalKB, 10)
	b = append(b, `,"swapUsedKB":`...)
	b = strconv.AppendUint(b, f.Mem.SwapUsedKB, 10)
	b = append(b, `},"net":{"rxBps":`...)
	b = appendF(b, f.Net.RxBps, 0)
	b = append(b, `,"txBps":`...)
	b = appendF(b, f.Net.TxBps, 0)
	b = append(b, `,"ifaces":[`...)
	for i, n := range f.Net.Ifaces {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, `{"name":`...)
		b = appendStr(b, n.Name)
		b = append(b, `,"rxBps":`...)
		b = appendF(b, n.RxBps, 0)
		b = append(b, `,"txBps":`...)
		b = appendF(b, n.TxBps, 0)
		b = append(b, `,"physical":`...)
		b = strconv.AppendBool(b, n.Phys)
		if n.SpeedMbps > 0 {
			b = append(b, `,"speedMbps":`...)
			b = strconv.AppendInt(b, int64(n.SpeedMbps), 10)
		}
		b = append(b, '}')
	}
	b = append(b, `]},"power":`...)
	b = f.Power.appendJSON(b)
	b = f.Temperatures.appendJSON(b)
	return append(b, '}')
}

var _ = fmt.Sprintf
