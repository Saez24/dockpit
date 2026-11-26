package sysmon

import (
	"os"
	"strconv"
	"unicode/utf8"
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

// appendStr appends s as a JSON string. Valid UTF-8 passes through unchanged,
// '"' and '\\' are escaped, control characters become \u00XX and invalid UTF-8
// bytes become U+FFFD, so the output is always valid JSON.
func appendStr(b []byte, s string) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"' || c == '\\':
				b = append(b, '\\', c)
			case c < 0x20 || c == 0x7f:
				b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xf])
			default:
				b = append(b, c)
			}
			i++
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			b = utf8.AppendRune(b, utf8.RuneError)
		} else {
			b = append(b, s[i:i+n]...)
		}
		i += n
	}
	return append(b, '"')
}
