// Package rapl liest die Energiezähler des Linux-Powercap-Interface (Intel/AMD RAPL).
// Seit Kernel 5.10 sind energy_uj-Dateien nur noch für root lesbar; der unprivilegierte
// Web-Dienst lässt sie deshalb vom dockpit-helper lesen (nur diese eine, feste Aufgabe).
package rapl

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Counter struct {
	ID       string `json:"id"`       // z. B. "intel-rapl:0" oder "intel-rapl:0:1"
	Name     string `json:"name"`     // z. B. "package-0", "core", "dram", "psys"
	EnergyUJ uint64 `json:"energyUJ"` // kumulativ, Mikrojoule
	MaxUJ    uint64 `json:"maxUJ"`    // Überlaufgrenze
	Nested   bool   `json:"nested"`   // Unterzone (core/uncore/dram): nicht zur Gesamtsumme addieren
	Denied   bool   `json:"denied"`   // Zähler vorhanden, aber nicht lesbar (Rechte)
}

// Read liest alle Zonen unter <sys>/class/powercap. Fehlt das Verzeichnis, ist das Ergebnis leer.
func Read(sys string) []Counter {
	dir := filepath.Join(sys, "class", "powercap")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Counter
	for _, e := range ents {
		n := e.Name() // intel-rapl:0, intel-rapl:0:0, intel-rapl-mmio:0 (Duplikat, ignorieren)
		if !strings.HasPrefix(n, "intel-rapl:") {
			continue
		}
		zone := filepath.Join(dir, n)
		c := Counter{ID: n, Nested: strings.Count(n, ":") > 1}
		c.Name = readStr(filepath.Join(zone, "name"))
		if c.Name == "" {
			c.Name = n
		}
		v, err := readUint(filepath.Join(zone, "energy_uj"))
		switch {
		case err == nil:
			c.EnergyUJ = v
			c.MaxUJ, _ = readUint(filepath.Join(zone, "max_energy_range_uj"))
		case errors.Is(err, os.ErrPermission):
			c.Denied = true
		default:
			continue
		}
		out = append(out, c)
	}
	return out
}

func readStr(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readUint(p string) (uint64, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}
