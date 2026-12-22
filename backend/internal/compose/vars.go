package compose

import (
	"bytes"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Limits of the variables of one stack (spec §4).
const (
	maxVars       = 128
	maxValue      = 4 << 10
	maxVarsTotal  = 64 << 10
	maxVarsFile   = 128 << 10
	composePrefix = "COMPOSE_"
)

var reKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// reservedKeys would be hidden by the process environment of Compose.
var reservedKeys = []string{"PATH", "HOME", "LANG", "DOCKER_HOST", "DOCKER_CONFIG"}

// ValidKeyForm reports whether k has the form of a variable name.
func ValidKeyForm(k string) bool { return reKey.MatchString(k) }

// ReservedKey reports whether k, in any case, may not be stored.
func ReservedKey(k string) bool {
	return len(k) >= len(composePrefix) && strings.EqualFold(k[:len(composePrefix)], composePrefix) ||
		slices.ContainsFunc(reservedKeys, func(r string) bool { return strings.EqualFold(r, k) })
}

// ValidValue reports whether v can be written as KEY='v' and read back by
// Compose unchanged: one line, not ending in a backslash and without \' (A-12).
func ValidValue(v string) bool {
	return len(v) <= maxValue && utf8.ValidString(v) && !strings.ContainsAny(v, "\x00\r\n") &&
		!strings.HasSuffix(v, `\`) && !strings.Contains(v, `\'`)
}

// keyReason returns why k is no usable variable name, or "".
func keyReason(k string) string {
	switch {
	case !ValidKeyForm(k):
		return ReasonName
	case ReservedKey(k):
		return ReasonReserved
	}
	return ""
}

func variableError(reason, key string) *Error {
	e := &Error{Code: CodeVariable, Reason: reason}
	if ValidKeyForm(key) {
		e.Key = key
	}
	return e
}

// checkVars validates a whole set of variables, including the limits that hold
// for all of them together.
func checkVars(vars map[string]string) error {
	if len(vars) > maxVars {
		return variableError(ReasonLimit, "")
	}
	total := 0
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if reason := keyReason(k); reason != "" {
			return variableError(reason, k)
		}
		if !ValidValue(vars[k]) {
			return variableError(ReasonValue, k)
		}
		total += len(k) + len(vars[k])
	}
	if total > maxVarsTotal {
		return variableError(ReasonLimit, "")
	}
	return nil
}

// decodeEnv reads what encodeEnv wrote, the env file of a deployed state. A
// value neither ends in a backslash nor contains \', so the reading is
// unambiguous. Anything encodeEnv would not have written is an error.
func decodeEnv(data []byte) (map[string]string, error) {
	bad := errors.New("invalid env file")
	out := map[string]string{}
	for line := range strings.Lines(string(data)) {
		line, whole := strings.CutSuffix(line, "\n")
		k, v, has := strings.Cut(line, "='")
		v, closed := strings.CutSuffix(v, "'")
		if !whole || !has || !closed {
			return nil, bad
		}
		out[k] = strings.ReplaceAll(v, `\'`, "'")
	}
	if checkVars(out) != nil || !bytes.Equal(encodeEnv(out), data) {
		return nil, bad
	}
	return out, nil
}

// encodeEnv writes the variables as KEY='value' lines, the form Compose reads
// without interpolation (PL §3). The caller has validated them.
func encodeEnv(vars map[string]string) []byte {
	var b bytes.Buffer
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		b.WriteString(k + "='" + strings.ReplaceAll(vars[k], "'", `\'`) + "'\n")
	}
	return b.Bytes()
}
