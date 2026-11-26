package sysmon

import (
	"os"
	"strconv"
)

// reader hält eine Datei offen und liest sie per pread(offset 0) erneut ein.
// Das funktioniert für /proc und /sys und vermeidet open/close pro Tick.
type reader struct {
	path string
	f    *os.File
	buf  []byte
}

func newReader(path string, size int) *reader { return &reader{path: path, buf: make([]byte, size)} }

// read liefert den aktuellen Inhalt (gültig bis zum nächsten read-Aufruf).
func (r *reader) read() ([]byte, error) {
	if r.f == nil {
		f, err := os.Open(r.path)
		if err != nil {
			return nil, err
		}
		r.f = f
	}
	for {
		n, err := r.f.ReadAt(r.buf, 0)
		if err != nil && n == 0 {
			r.close() // beim nächsten Mal neu öffnen (z. B. Gerät verschwunden)
			return nil, err
		}
		if n < len(r.buf) {
			return r.buf[:n], nil
		}
		r.buf = make([]byte, len(r.buf)*2) // war abgeschnitten: vergrößern und nochmal
	}
}

func (r *reader) close() {
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
}

// uint liest eine Datei mit einer einzelnen Zahl.
func (r *reader) uint() (uint64, bool) {
	b, err := r.read()
	if err != nil {
		return 0, false
	}
	v, _, ok := scanUint(b, 0)
	return v, ok
}

// scanUint überspringt Nicht-Ziffern und liest die nächste Zahl; gibt die Position dahinter zurück.
func scanUint(b []byte, i int) (v uint64, next int, ok bool) {
	for i < len(b) && (b[i] < '0' || b[i] > '9') {
		if b[i] == '\n' {
			return 0, i, false
		}
		i++
	}
	if i >= len(b) {
		return 0, i, false
	}
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		v = v*10 + uint64(b[i]-'0')
		i++
	}
	return v, i, true
}

// lines ruft fn für jede Zeile auf (ohne Allokation).
func lines(b []byte, fn func(line []byte)) {
	for len(b) > 0 {
		j := 0
		for j < len(b) && b[j] != '\n' {
			j++
		}
		fn(b[:j])
		if j >= len(b) {
			return
		}
		b = b[j+1:]
	}
}

func hasPrefix(b []byte, p string) bool {
	if len(b) < len(p) {
		return false
	}
	for i := 0; i < len(p); i++ {
		if b[i] != p[i] {
			return false
		}
	}
	return true
}

// ---- JSON-Ausgabe ohne Reflection ----

func appendF(b []byte, v float64, prec int) []byte {
	if v != v || v > 1e18 || v < -1e18 { // NaN/Inf
		v = 0
	}
	return strconv.AppendFloat(b, v, 'f', prec, 64)
}

func appendStr(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		case c < 0x20 || c >= 0x7f:
			b = append(b, '?') // Gerätenamen sind praktisch ASCII; alles andere neutralisieren
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}
