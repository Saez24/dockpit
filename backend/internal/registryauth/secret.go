package registryauth

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
)

const redacted = "***"

// Secret is a string that formats, logs and marshals as "***" (UR-2). The
// value sits behind a pointer, so formatting a struct that holds a Secret in
// an unexported field prints an address, never the value. The zero value is
// empty.
type Secret struct{ v *string }

// NewSecret wraps v.
func NewSecret(v string) Secret {
	if v == "" {
		return Secret{}
	}
	return Secret{&v}
}

// Reveal returns the value. Call it only where the value leaves the process
// on purpose.
func (s Secret) Reveal() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}

// Format implements [fmt.Formatter] for every verb.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// LogValue implements [slog.LogValuer].
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON implements [json.Marshaler]; wire and file formats that need the
// value use [Secret.Reveal].
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// UnmarshalJSON implements [json.Unmarshaler].
func (s *Secret) UnmarshalJSON(b []byte) error {
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return ErrInvalid // no detail: it could quote the value
	}
	*s = NewSecret(v)
	return nil
}
