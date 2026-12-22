package compose

import (
	"slices"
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

// dotenvSpace is the white space Compose skips before a value.
const dotenvSpace = " \t\v\f\r\u0085\u00a0"

// dotenvEntry is one variable of a .env file.
type dotenvEntry struct {
	line       int
	key, value string
}

// parseDotenv reads the lines of a .env file strictly (spec §4, E-2): only
// forms whose value is the same as for Compose on the console. Everything else
// is skipped. A name given twice counts with its last line, also if that one is
// skipped.
//
// A quote that stays open continues the value on the following lines for
// Compose. Those lines are part of one skipped statement: nothing in them is a
// variable, and nothing of them is reported.
func parseDotenv(data []byte) (entries []dotenvEntry, skipped []Skipped) {
	last := map[string]int{} // key -> index in entries, -1 once overruled
	line := 0
	var open byte // quote of a value that is still open
	for text := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line++
		text = strings.TrimRight(strings.TrimSuffix(text, "\r"), " \t")
		if open != 0 {
			if end := closingQuote(text, open); end >= 0 {
				open = openQuote(text[end+1:])
			}
			continue
		}
		if trimmed := strings.TrimLeft(text, " \t"); trimmed == "" || trimmed[0] == '#' {
			continue
		}
		key, value, reason := parseLine(text)
		if open = openQuote(text); open != 0 {
			reason = SkipSyntax
		}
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

// openQuote returns the quote with which a value in text starts that is not
// closed in text, or 0. As for Compose, a value follows "=" or ":", and another
// statement may follow a closing quote.
func openQuote(text string) byte {
	for {
		if strings.HasPrefix(strings.TrimLeft(text, dotenvSpace), "#") {
			return 0
		}
		i := strings.IndexAny(text, "=:")
		if i < 0 {
			return 0
		}
		value := strings.TrimLeft(text[i+1:], dotenvSpace)
		if value == "" || value[0] != '\'' && value[0] != '"' {
			return 0
		}
		end := closingQuote(value[1:], value[0])
		if end < 0 {
			return value[0]
		}
		text = value[end+2:]
	}
}

// closingQuote returns the index of the first quote in s that no backslash
// escapes, or -1.
func closingQuote(s string, quote byte) int {
	escaped := false
	for i := range len(s) {
		if s[i] == quote && !escaped {
			return i
		}
		escaped = !escaped && s[i] == '\\'
	}
	return -1
}

// DotenvDiff names the variables in which a .env file differs from the stored
// ones: other value, or only on one side. Lines it cannot read are ignored.
func DotenvDiff(data []byte, vars map[string]string) []string {
	entries, _ := parseDotenv(data)
	file := map[string]string{}
	for _, e := range entries {
		file[e.key] = e.value
	}
	out := []string{}
	for k, v := range file {
		if stored, ok := vars[k]; !ok || stored != v {
			out = append(out, k)
		}
	}
	for k := range vars {
		if _, ok := file[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// EncodeEnv writes validated variables as the env file Compose reads.
func EncodeEnv(vars map[string]string) []byte { return encodeEnv(vars) }
