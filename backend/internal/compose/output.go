package compose

import (
	"slices"
	"strings"
)

// Bounds of the output of a job (spec §8). It lives in memory only and is never
// logged.
const (
	maxOutputLines = 500
	maxLineBytes   = 1 << 10
	// maxRawLine is what the worker keeps of one line, so that masking sees
	// whole values.
	maxRawLine = 8 << 10
)

// outputRing keeps the last lines and counts all of them. The job guards it.
type outputRing struct {
	lines []string
	// next is the number of the next line.
	next int64
}

func (r *outputRing) add(line string) {
	if len(r.lines) == maxOutputLines {
		r.lines = slices.Delete(r.lines, 0, 1)
	}
	r.lines = append(r.lines, line)
	r.next++
}

// since returns the lines from number from on and the number of the first one.
func (r *outputRing) since(from int64) ([]string, int64) {
	oldest := r.next - int64(len(r.lines))
	from = min(max(from, oldest), r.next)
	return append([]string{}, r.lines[from-oldest:]...), from
}

// maskLine cleans one line of Compose and removes stored values; an aid, no
// guarantee (§8). cut reports that the worker cut the line, which may have left
// a part of a value at its end.
func maskLine(line string, cut bool, vars map[string]string) string {
	s := cleanOutput(line)
	s = maskAll(s, vars)
	if cut {
		s = s[:max(0, len(s)-maxValue)]
	}
	if len(s) > maxLineBytes {
		s = s[:maxLineBytes]
	}
	return strings.ToValidUTF8(s, "")
}
