package sysmon

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/rapl"
)

type PowerSrc struct {
	ID, Name, Kind string  // Kind: rapl, hwmon, battery
	Watts          float64 // Batterie: positiv = Entladen/Verbrauch
	Nested         bool    // Unterzone: nicht zur Summe addieren
	State          string  // nur Batterie: charging/discharging/full
}

type PowerFrame struct {
	Available   bool
	TotalW      float64
	TotalSource string // "rapl-psys", "rapl-package", "battery" oder ""
	Sources     []PowerSrc
	Note        string
}

func (p *PowerFrame) appendJSON(b []byte) []byte {
	b = append(b, `{"available":`...)
	b = strconv.AppendBool(b, p.Available)
	if p.TotalSource != "" {
		b = append(b, `,"totalW":`...)
		b = appendF(b, p.TotalW, 2)
		b = append(b, `,"totalSource":`...)
		b = appendStr(b, p.TotalSource)
	}
	if p.Note != "" {
		b = append(b, `,"note":`...)
		b = appendStr(b, p.Note)
	}
	b = append(b, `,"sources":[`...)
	for i, s := range p.Sources {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, `{"id":`...)
		b = appendStr(b, s.ID)
		b = append(b, `,"name":`...)
		b = appendStr(b, s.Name)
		b = append(b, `,"kind":`...)
		b = appendStr(b, s.Kind)
		b = append(b, `,"watts":`...)
		b = appendF(b, s.Watts, 2)
		if s.Nested {
			b = append(b, `,"nested":true`...)
		}
		if s.State != "" {
			b = append(b, `,"state":`...)
			b = appendStr(b, s.State)
		}
		b = append(b, '}')
	}
	return append(b, "]}"...)
}

// ---- Quellen ----

type energyState struct {
	id, name string
	nested   bool
	r        *reader // nil bei Zugriff über den Helper
	prev     uint64
	max      uint64
	has      bool
}

type hwmonSrc struct {
	id, name string
	r        *reader
	energy   bool // true: energyN_input (µJ), false: powerN_* (µW)
	prev     uint64
	has      bool
}

type batSrc struct {
	name      string
	power     *reader // power_now (µW)
	cur, volt *reader // Alternative: current_now (µA) * voltage_now (µV)
	status    *reader
}

type powerCollector struct {
	cfg      Config
	rapl     []*energyState
	needHelp bool
	hw       []*hwmonSrc
	bat      []*batSrc
	helpErr  string
}

func newPowerCollector(cfg Config) powerCollector {
	p := powerCollector{cfg: cfg}
	for _, c := range rapl.Read(cfg.Sys) {
		e := &energyState{id: c.ID, name: c.Name, nested: c.Nested, max: c.MaxUJ}
		if c.Denied {
			p.needHelp = true
		} else {
			e.r = newReader(filepath.Join(cfg.Sys, "class/powercap", c.ID, "energy_uj"), 32)
		}
		p.rapl = append(p.rapl, e)
	}
	// hwmon: power*_input / power*_average (µW) und energy*_input (µJ)
	hm, _ := filepath.Glob(filepath.Join(cfg.Sys, "class/hwmon/hwmon*"))
	for _, d := range hm {
		name := readFirstLine(filepath.Join(d, "name"))
		seen := map[string]bool{}
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			fn := e.Name()
			var idx string
			var energy bool
			switch {
			case strings.HasPrefix(fn, "power") && strings.HasSuffix(fn, "_input"):
				idx = strings.TrimSuffix(strings.TrimPrefix(fn, "power"), "_input")
			case strings.HasPrefix(fn, "power") && strings.HasSuffix(fn, "_average"):
				idx = strings.TrimSuffix(strings.TrimPrefix(fn, "power"), "_average")
			case strings.HasPrefix(fn, "energy") && strings.HasSuffix(fn, "_input"):
				idx, energy = strings.TrimSuffix(strings.TrimPrefix(fn, "energy"), "_input"), true
			default:
				continue
			}
			key := fn[:5] + idx // power1 / energy1 (nur einmal je Index)
			if energy {
				key = "e" + idx
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			label := readFirstLine(filepath.Join(d, strings.TrimSuffix(strings.TrimSuffix(fn, "_input"), "_average")+"_label"))
			if label == "" {
				label = name + " " + idx
			}
			p.hw = append(p.hw, &hwmonSrc{id: filepath.Base(d) + "/" + fn, name: label, energy: energy,
				r: newReader(filepath.Join(d, fn), 32)})
		}
	}
	// Batterien
	ps, _ := filepath.Glob(filepath.Join(cfg.Sys, "class/power_supply/*"))
	for _, d := range ps {
		if readFirstLine(filepath.Join(d, "type")) != "Battery" {
			continue
		}
		b := &batSrc{name: filepath.Base(d), status: newReader(filepath.Join(d, "status"), 32)}
		if _, err := os.Stat(filepath.Join(d, "power_now")); err == nil {
			b.power = newReader(filepath.Join(d, "power_now"), 32)
		} else if _, err := os.Stat(filepath.Join(d, "current_now")); err == nil {
			b.cur = newReader(filepath.Join(d, "current_now"), 32)
			b.volt = newReader(filepath.Join(d, "voltage_now"), 32)
		} else {
			continue
		}
		p.bat = append(p.bat, b)
	}
	return p
}

func (p *powerCollector) close() {
	for _, e := range p.rapl {
		if e.r != nil {
			e.r.close()
		}
	}
	for _, h := range p.hw {
		h.r.close()
	}
	for _, b := range p.bat {
		for _, r := range []*reader{b.power, b.cur, b.volt, b.status} {
			if r != nil {
				r.close()
			}
		}
	}
}

func (p *powerCollector) sample(ctx context.Context, out *PowerFrame, dt float64, first bool) {
	out.Sources, out.Available, out.Note, out.TotalSource, out.TotalW = out.Sources[:0], false, "", "", 0

	// RAPL (ggf. teilweise über den Helper)
	var helper map[string]rapl.Counter
	if p.needHelp {
		if p.cfg.Helper == nil {
			p.helpErr = "Energiezähler (RAPL) vorhanden, aber nur für root lesbar und kein Helper verfügbar"
		} else {
			cctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
			cs, err := p.cfg.Helper.PowerCounters(cctx)
			cancel()
			if err != nil {
				p.helpErr = "Energiezähler konnten nicht über den Helper gelesen werden"
			} else {
				p.helpErr = ""
				helper = make(map[string]rapl.Counter, len(cs))
				for _, c := range cs {
					helper[c.ID] = c
				}
			}
		}
	}
	var psys, pkgSum float64
	var havePsys, havePkg bool
	for _, e := range p.rapl {
		var cur uint64
		ok := false
		if e.r != nil {
			cur, ok = e.r.uint()
		} else if c, found := helper[e.id]; found && !c.Denied {
			cur, ok = c.EnergyUJ, true
			if e.max == 0 {
				e.max = c.MaxUJ
			}
		}
		if !ok {
			continue
		}
		if e.has && !first && dt > 0 {
			w := float64(deltaWrap(cur, e.prev, e.max)) / 1e6 / dt
			out.Sources = append(out.Sources, PowerSrc{ID: e.id, Name: e.name, Kind: "rapl", Watts: w, Nested: e.nested})
			switch {
			case e.name == "psys":
				psys, havePsys = w, true
			case !e.nested && strings.HasPrefix(e.name, "package"):
				pkgSum, havePkg = pkgSum+w, true
			}
		}
		e.prev, e.has = cur, true
	}
	if havePsys {
		out.TotalW, out.TotalSource = psys, "rapl-psys"
	} else if havePkg {
		out.TotalW, out.TotalSource = pkgSum, "rapl-package"
	}

	// hwmon
	for _, h := range p.hw {
		v, ok := h.r.uint()
		if !ok {
			continue
		}
		if !h.energy {
			out.Sources = append(out.Sources, PowerSrc{ID: h.id, Name: h.name, Kind: "hwmon", Watts: float64(v) / 1e6})
			continue
		}
		if h.has && !first && dt > 0 {
			out.Sources = append(out.Sources, PowerSrc{ID: h.id, Name: h.name, Kind: "hwmon", Watts: float64(deltaWrap(v, h.prev, 0)) / 1e6 / dt})
		}
		h.prev, h.has = v, true
	}

	// Batterie (Laptops): Entladeleistung ≈ Gesamtverbrauch des Systems
	for _, b := range p.bat {
		var w float64
		if b.power != nil {
			if v, ok := b.power.uint(); ok {
				w = float64(v) / 1e6
			}
		} else if b.cur != nil && b.volt != nil {
			c, ok1 := b.cur.uint()
			v, ok2 := b.volt.uint()
			if ok1 && ok2 {
				w = float64(c) * float64(v) / 1e12
			}
		}
		state := ""
		if sb, err := b.status.read(); err == nil {
			state = strings.ToLower(strings.TrimSpace(string(sb)))
		}
		out.Sources = append(out.Sources, PowerSrc{ID: b.name, Name: b.name, Kind: "battery", Watts: w, State: state})
		if out.TotalSource == "" && state == "discharging" {
			out.TotalW, out.TotalSource = w, "battery"
		}
	}

	out.Available = len(out.Sources) > 0
	switch {
	case !out.Available && p.helpErr != "":
		out.Note = p.helpErr
	case !out.Available && first:
		// noch keine Rate bekannt
	case !out.Available:
		out.Note = "Keine Energiesensoren gefunden (typisch in virtuellen Maschinen)"
	}
}

func deltaWrap(cur, prev, max uint64) uint64 {
	if cur >= prev {
		return cur - prev
	}
	if max > prev {
		return max - prev + cur // Zähler übergelaufen
	}
	return 0
}

func readFirstLine(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	s := string(b)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
