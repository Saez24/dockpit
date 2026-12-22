package registryauth

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Limits of one credential (spec §2.1).
const (
	maxUsername = 255
	minToken    = 8
	maxToken    = 2048
)

// tokenPrefixes are the forms of well-known access tokens: a user name that
// starts like one is a token in the wrong field (S-15).
var tokenPrefixes = []string{"ghp_", "github_pat_", "gho_", "ghu_", "ghs_", "ghr_", "glpat-",
	"dckr_pat_", "dckr_oat_"}

// ValidRegistry reports whether r may name the registry of a credential: a
// registry of the host policy form that is not registry-1.docker.io. Docker
// Hub is docker.io (S-2, N-8).
func ValidRegistry(r string) bool {
	return dockeredit.ValidRegistry(r) && r != "registry-1.docker.io"
}

// ValidUsername reports whether name may be the user name of a credential with
// token: 1 to 255 bytes, no control characters, white space or ":", not the
// token itself and not shaped like a token (S-15).
func ValidUsername(name string, token Secret) bool {
	if name == "" || len(name) > maxUsername || !utf8.ValidString(name) || name == token.Reveal() {
		return false
	}
	if slices.ContainsFunc(tokenPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r == ':' || unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
}

// ValidToken reports whether token is 8 to 2048 bytes of printable ASCII
// without space (S-1).
func ValidToken(token Secret) bool {
	v := token.Reveal()
	if len(v) < minToken || len(v) > maxToken {
		return false
	}
	for i := range len(v) {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return true
}
