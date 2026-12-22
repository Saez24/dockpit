package compose

import (
	"strings"
	"unicode/utf8"
)

// Reasons of a skipped line of a .env file.
const (
	SkipSyntax        = "syntax"
	SkipInterpolation = "interpolation"
	SkipReserved      = "reserved_name"
	SkipValue         = "invalid_value"
	SkipExists        = "exists"
	SkipLimit         = "limit"
)

// maxSkipped bounds the reported lines; the count of the audit is complete.
const maxSkipped = 200

// dotenvEntry is one variable of a .env file.
type dotenvEntry struct {
	line       int
	key, value string
}

// parseDotenv reads the lines of a .env file strictly (spec §4, E-2): only
// forms whose value is the same as for Compose on the console. Everything else
// is skipped. A name given twice counts with its last line, also if that one is
// skipped.
func parseDotenv(data []byte) (entries []dotenvEntry, skipped []Skipped) {
	last := map[string]int{} // key -> index in entries, -1 once overruled
	line := 0
	for text := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line++
		text = strings.TrimRight(strings.TrimSuffix(text, "\r"), " \t")
		if trimmed := strings.TrimLeft(text, " \t"); trimmed == "" || trimmed[0] == '#' {
			continue
		}
		key, value, reason := parseLine(text)
		if i, ok := last[key]; ok && i >= 0 {
			entries[i].line = 0
			last[key] = -1
		}
		if reason != "" {
			skipped = append(skipped, Skipped{Line: line, Reason: reason})
			continue
		}
		last[key] = len(entries)
		entries = append(entries, dotenvEntry{line: line, key: key, value: value})
	}
	kept := entries[:0]
	for _, e := range entries {
		if e.line > 0 {
			kept = append(kept, e)
		}
	}
	return kept, skipped
}

// parseLine reads one line. key is "" unless the line has the form KEY=…, and
// reason is "" for a usable line.
func parseLine(text string) (key, value, reason string) {
	k, raw, ok := strings.Cut(text, "=")
	if !ok || !utf8.ValidString(text) || !ValidKeyForm(k) {
		return "", "", SkipSyntax
	}
	if ReservedKey(k) {
		return k, "", SkipReserved
	}
	switch trimmed := strings.TrimLeft(raw, " \t"); {
	case strings.HasPrefix(trimmed, "'"):
		if len(trimmed) < 2 || !strings.HasSuffix(trimmed, "'") || strings.Contains(trimmed[1:len(trimmed)-1], "'") {
			return k, "", SkipSyntax
		}
		value = trimmed[1 : len(trimmed)-1]
	case strings.HasPrefix(trimmed, `"`):
		if len(trimmed) < 2 || !strings.HasSuffix(trimmed, `"`) {
			return k, "", SkipSyntax
		}
		value = trimmed[1 : len(trimmed)-1]
		if strings.Contains(value, "$") {
			return k, "", SkipInterpolation
		}
		if strings.ContainsAny(value, `"\`) {
			return k, "", SkipSyntax
		}
	default:
		value = trimmed
		if strings.Contains(value, "$") {
			return k, "", SkipInterpolation
		}
		// " #" starts a comment for Compose.
		if strings.ContainsAny(value, `"'`) || strings.Contains(raw, " #") || strings.Contains(raw, "\t#") {
			return k, "", SkipSyntax
		}
	}
	if !ValidValue(value) {
		return k, "", SkipValue
	}
	return k, value, ""
}
