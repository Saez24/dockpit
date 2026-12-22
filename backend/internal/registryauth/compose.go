package registryauth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Why a stored credential is not given to a run.
const (
	SkipMirror      = "mirror"
	SkipInsecure    = "insecure"
	SkipPaused      = "paused"
	SkipUnavailable = "unavailable"
)

// SkippedLogin is a registry whose stored credential a run does not get: its
// name and one of the Skip reasons, never anything of the credential.
type SkippedLogin struct {
	Registry string `json:"registry"`
	Reason   string `json:"reason"`
}

// ComposeAuth is what one compose up run gets of the stored credentials, taken
// from one read of the file (spec §4). The zero value means none.
type ComposeAuth struct {
	// Registries are the names of the registries with a credential, sorted.
	Registries []string
	// Skipped are the registries with a stored credential the run does not
	// get, sorted by name.
	Skipped []SkippedLogin
	// Unreadable reports that the store could not be read: which registries
	// have a credential is unknown.
	Unreadable bool
	config     Secret
	forms      []Secret
}

// Unavailable is the outcome for registries, all of which have a stored
// credential, if it cannot be told whether it may be sent.
func Unavailable(registries []string) ComposeAuth {
	var out ComposeAuth
	for _, r := range slices.Sorted(slices.Values(registries)) {
		out.Skipped = append(out.Skipped, SkippedLogin{r, SkipUnavailable})
	}
	return out
}

// IsZero reports that the run gets no credential.
func (a ComposeAuth) IsZero() bool { return len(a.Registries) == 0 }

// Config is the content of the config.json of the run, nil without a
// credential.
func (a ComposeAuth) Config() []byte {
	if a.IsZero() {
		return nil
	}
	return []byte(a.config.Reveal())
}

// Forms are the spellings of the credentials of the run that may show up in
// output of Compose and are masked there (UR-9).
func (a ComposeAuth) Forms() []Secret { return slices.Clone(a.forms) }

// ForCompose returns the logins of those of domains that have a credential
// which may be sent, with the rules of [Store.Select] (UR-4 to UR-6): an exactly
// equal registry, not Docker Hub while the daemon has mirrors, not an insecure
// or paused one. Those held back are named in Skipped. Anything else, an
// unreadable file included, is anonymous: an empty list of logins is never
// written.
func (s *Store) ForCompose(domains []string, cfg RegistryConfig) ComposeAuth {
	var none ComposeAuth
	if s == nil {
		return none
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked()
	if err != nil {
		return ComposeAuth{Unreadable: true}
	}
	type login struct {
		Auth string `json:"auth"`
	}
	auths := map[string]login{}
	var out ComposeAuth
	for _, c := range list {
		if !slices.Contains(domains, c.Registry) {
			continue
		}
		ic, known := cfg.IndexConfigs[c.Registry]
		skip := func(reason, message string) {
			s.log.Warn(message, "registry", c.Registry)
			out.Skipped = append(out.Skipped, SkippedLogin{c.Registry, reason})
		}
		switch {
		case len(cfg.Mirrors) > 0 && c.Registry == dockeredit.DockerHub:
			skip(SkipMirror, "compose: a mirror is configured, no credential is used")
			continue
		case known && !ic.Secure:
			skip(SkipInsecure, "compose: registry is configured insecure, no credential is used")
			continue
		case s.paused[c.Registry]:
			skip(SkipPaused, "compose: registry refused the credential before, no credential is used")
			continue
		}
		basic := base64.StdEncoding.EncodeToString([]byte(c.Username + ":" + c.Token.Reveal()))
		auths[authConfigOf(c).ServerAddress] = login{basic}
		out.Registries = append(out.Registries, c.Registry)
		out.forms = append(out.forms, maskForms(c)...)
	}
	slices.SortFunc(out.Skipped, func(a, b SkippedLogin) int { return strings.Compare(a.Registry, b.Registry) })
	if len(auths) == 0 {
		return ComposeAuth{Skipped: out.Skipped}
	}
	data, err := json.Marshal(map[string]any{"auths": auths})
	if err != nil {
		return none // strings only, always marshals
	}
	slices.Sort(out.Registries)
	out.config = NewSecret(string(data))
	return out
}

// maskForms are the spellings of one credential: the token, also as it looks
// inside JSON, base64 of "user:token" and the X-Registry-Auth value.
func maskForms(c Credential) []Secret {
	token := c.Token.Reveal()
	out := []Secret{c.Token, authHeader(c)}
	for _, escapeHTML := range []bool{true, false} {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(escapeHTML)
		if enc.Encode(token) == nil {
			quoted := strings.TrimSuffix(buf.String(), "\n")
			out = append(out, NewSecret(quoted[1:len(quoted)-1]))
		}
	}
	basic := []byte(c.Username + ":" + token)
	for _, e := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding} {
		out = append(out, NewSecret(e.EncodeToString(basic)))
	}
	return out
}

var (
	reBearer = regexp.MustCompile(`(?i)\bbearer[ \t]+\S+`)
	// reAuthHeader is the header by name, reJSONBase64 base64 of a JSON
	// object: the form of X-Registry-Auth in any field order, and of a JWT.
	reAuthHeader = regexp.MustCompile(`(?i)(x-registry-auth["']?[ \t]*[:=][ \t]*\[?["']?)[^\s"'\]]+`)
	reJSONBase64 = regexp.MustCompile(`eyJ[A-Za-z0-9+/_-]{8,}={0,2}`)
)

// MaskHeaders replaces what has the form of a login in s, whatever it holds:
// "Bearer …" and X-Registry-Auth values (UR-9).
func MaskHeaders(s, mask string) string {
	s = reAuthHeader.ReplaceAllString(s, "${1}"+mask)
	s = reBearer.ReplaceAllString(s, "Bearer "+mask)
	return reJSONBase64.ReplaceAllString(s, mask)
}
