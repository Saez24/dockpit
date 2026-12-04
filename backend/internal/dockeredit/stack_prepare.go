package dockeredit

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxStackPrepareBody bounds an escaped YAML draft and its supplied env files.
const MaxStackPrepareBody = 3328 << 10

// StackPrepareRequest contains a draft and explicit Compose inputs.
type StackPrepareRequest struct {
	YAML             string            `json:"yaml"`
	ProjectDirectory string            `json:"projectDirectory,omitempty"`
	EnvFiles         map[string]string `json:"envFiles,omitempty"`
}

// DecodeStackPrepare reads bounded inline inputs. No field authorizes a
// filesystem read of the paths that appear in the Compose document.
func DecodeStackPrepare(r io.Reader) (*StackPrepareRequest, error) {
	var wire struct {
		YAML             *string           `json:"yaml"`
		ProjectDirectory string            `json:"projectDirectory"`
		EnvFiles         map[string]string `json:"envFiles"`
	}
	if err := decodeStrict(r, MaxStackPrepareBody, &wire); err != nil {
		return nil, err
	}
	invalid := fmt.Errorf("%w: stack prepare fields", ErrSpec)
	if wire.YAML == nil || len(*wire.YAML) > maxStackYAML || !utf8.ValidString(*wire.YAML) ||
		len(wire.EnvFiles) > 32 || !validComposeInputPath(wire.ProjectDirectory) {
		return nil, invalid
	}
	var total int
	for ref, value := range wire.EnvFiles {
		total += len(value)
		if ref == "" || !validComposeInputPath(ref) || len(value) > 64<<10 || total > 256<<10 || !utf8.ValidString(value) {
			return nil, invalid
		}
	}
	return &StackPrepareRequest{YAML: *wire.YAML, ProjectDirectory: wire.ProjectDirectory, EnvFiles: wire.EnvFiles}, nil
}

func validComposeInputPath(path string) bool {
	return len(path) <= 1024 && utf8.ValidString(path) && !strings.ContainsFunc(path, unicode.IsControl)
}
