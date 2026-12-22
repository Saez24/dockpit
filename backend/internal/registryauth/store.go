package registryauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The token file of spec §2.1.
const (
	fileName    = "registry-auth.json"
	fileVersion = 1
	maxFileSize = 64 << 10
	MaxEntries  = 16
)

// hubServerAddress is the serveraddress Docker expects for Docker Hub.
const hubServerAddress = "https://index.docker.io/v1/"

// Errors of the store and of [Store.Select].
var (
	// ErrInvalid reports a value outside the rules of spec §2.1.
	ErrInvalid = errors.New("invalid registry credential")
	// ErrUnavailable reports a token file that cannot be read, is invalid or
	// cannot be written. No credential is used and the file is left alone.
	ErrUnavailable = errors.New("registry credentials unavailable")
	ErrFull        = errors.New("too many registry credentials")
	ErrNotFound    = errors.New("no credential for this registry")
	// ErrInsecure reports a credential that must not be sent (UR-6).
	ErrInsecure = errors.New("registry is configured insecure")
	// ErrPaused reports a credential the registry refused before (S-12).
	ErrPaused = errors.New("registry refused the credential before")
)

// Credential is the login for one registry.
type Credential struct {
	Registry  string
	Username  string
	Token     Secret
	UpdatedBy string
	UpdatedAt time.Time
}

// Auth is the credential chosen for one Engine API call. The zero value means
// anonymous.
type Auth struct {
	Domain string
	// Header is the value of X-Registry-Auth.
	Header Secret
	gen    uint64
}

// IsZero reports whether the call is anonymous.
func (a Auth) IsZero() bool { return a.Domain == "" }

type fileEntry struct {
	Registry  string    `json:"registry"`
	Username  string    `json:"username"`
	Token     string    `json:"token"`
	UpdatedBy string    `json:"updatedBy"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type fileData struct {
	Version int         `json:"version"`
	Entries []fileEntry `json:"entries"`
}

// How long a confirmed login is remembered, and how long asking may take.
const (
	confirmedFor = 10 * time.Minute
	// confirmTimeout is its own limit: the refused call may have used up most
	// of the time of its caller.
	confirmTimeout = 8 * time.Second
)

// Store is the token file. It is safe for concurrent use. A nil Store has no
// credentials, so every call is anonymous.
type Store struct {
	files *dockeredit.StateFiles // nil if the state directory is unusable
	log   *slog.Logger

	// Login asks the daemon whether a registry accepts a credential
	// ([Daemon.CheckLogin]). Set it before first use; nil leaves every refusal
	// unconfirmed, which pauses.
	Login func(context.Context, Credential) error

	mu     sync.Mutex
	broken bool // the last read failed; logged once per change
	// gen counts the writes per registry, so a late failure of a replaced
	// token does not pause the new one. paused holds refused registries until
	// their credential is stored again; it does not survive a restart.
	gen    map[string]uint64
	paused map[string]bool
	// confirmed holds when a registry last accepted its login although it
	// refused a call; dropped when the credential is stored or removed.
	confirmed map[string]time.Time
}

// Open returns the store in the helper state directory dir. It never fails: an
// unusable directory leaves a store without credentials. owner is nil outside
// tests.
func Open(dir string, owner dockeredit.OwnerFunc, log *slog.Logger) *Store {
	if log == nil {
		log = slog.Default()
	}
	s := &Store{log: log, gen: map[string]uint64{}, paused: map[string]bool{},
		confirmed: map[string]time.Time{}}
	files, err := dockeredit.OpenStateFiles(dir, owner)
	if err != nil {
		log.Warn("registry credentials off: state directory unusable", "error", err)
		return s
	}
	// An interrupted write can have left a copy of the tokens (spec §13).
	if err := files.RemoveTemp(); err != nil {
		log.Warn("registry credentials: temporary state files not removed", "error", err)
	}
	s.files = files
	return s
}

// loadLocked reads the file. A missing file is an empty list. The reason of a
// failure is never logged: a decoder error can quote the content (S-1).
func (s *Store) loadLocked() ([]Credential, error) {
	if s.files == nil {
		return nil, ErrUnavailable
	}
	data, err := s.files.Read(fileName, maxFileSize)
	if errors.Is(err, fs.ErrNotExist) {
		s.broken = false
		return nil, nil
	}
	var out []Credential
	ok := err == nil
	if ok {
		out, ok = parse(data)
	}
	if !ok {
		if !s.broken {
			s.broken = true
			s.log.Warn("registry credential file unreadable or invalid: no credential is used, the file is not overwritten")
		}
		return nil, ErrUnavailable
	}
	s.broken = false
	return out, nil
}

// parse decodes the file strictly; one bad entry rejects all of it.
func parse(data []byte) ([]Credential, bool) {
	var f fileData
	if dockeredit.DecodeStrict(bytes.NewReader(data), maxFileSize, &f) != nil ||
		f.Version != fileVersion || len(f.Entries) > MaxEntries {
		return nil, false
	}
	out := make([]Credential, 0, len(f.Entries))
	for _, e := range f.Entries {
		c := Credential{Registry: e.Registry, Username: e.Username, Token: NewSecret(e.Token),
			UpdatedBy: e.UpdatedBy, UpdatedAt: e.UpdatedAt}
		dup := slices.ContainsFunc(out, func(o Credential) bool { return o.Registry == c.Registry })
		if dup || !c.valid() {
			return nil, false
		}
		out = append(out, c)
	}
	return out, true
}

func (c Credential) valid() bool {
	return ValidRegistry(c.Registry) && ValidToken(c.Token) && ValidUsername(c.Username, c.Token) &&
		dockeredit.ValidActor(c.UpdatedBy) && !c.UpdatedAt.IsZero()
}

func (s *Store) saveLocked(list []Credential) error {
	slices.SortFunc(list, func(a, b Credential) int { return strings.Compare(a.Registry, b.Registry) })
	f := fileData{Version: fileVersion, Entries: []fileEntry{}}
	for _, c := range list {
		f.Entries = append(f.Entries, fileEntry{Registry: c.Registry, Username: c.Username, Token: c.Token.Reveal(),
			UpdatedBy: c.UpdatedBy, UpdatedAt: c.UpdatedAt})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil {
		return ErrUnavailable
	}
	if buf.Len() > maxFileSize {
		return ErrFull
	}
	if err := s.files.Write(fileName, buf.Bytes()); err != nil {
		s.log.Warn("registry credential file not written", "error", err)
		return ErrUnavailable
	}
	return nil
}

// Entries returns the stored credentials, sorted by registry.
func (s *Store) Entries() ([]Credential, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// Domains returns the registries with a usable credential.
func (s *Store) Domains() []string {
	out, _ := s.Stored() // an unreadable store has no usable credential
	return out
}

// Stored returns the registries with a credential, or [ErrUnavailable] if the
// store cannot be read and they are unknown.
func (s *Store) Stored() ([]string, error) {
	list, err := s.Entries()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range list {
		out = append(out, c.Registry)
	}
	return out, nil
}

// Put stores c, replacing the credential of the same registry, and ends its
// pause.
func (s *Store) Put(c Credential) (replaced bool, err error) {
	if s == nil {
		return false, ErrUnavailable
	}
	if !c.valid() {
		return false, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(list, func(o Credential) bool { return o.Registry == c.Registry })
	switch {
	case i >= 0:
		list[i] = c
	case len(list) >= MaxEntries:
		return false, ErrFull
	default:
		list = append(list, c)
	}
	if err := s.saveLocked(list); err != nil {
		return false, err
	}
	s.gen[c.Registry]++
	delete(s.paused, c.Registry)
	delete(s.confirmed, c.Registry)
	return i >= 0, nil
}

// Delete removes the credential of registry. The old bytes are not
// overwritten on disk (spec §2.4).
func (s *Store) Delete(registry string) error {
	if s == nil {
		return ErrUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked()
	if err != nil {
		return err
	}
	n := len(list)
	list = slices.DeleteFunc(list, func(c Credential) bool { return c.Registry == registry })
	if len(list) == n {
		return ErrNotFound
	}
	if err := s.saveLocked(list); err != nil {
		return err
	}
	s.gen[registry]++
	delete(s.paused, registry)
	delete(s.confirmed, registry)
	return nil
}

// Select returns the credential for one call to domain, the domain of a
// normalised reference; only an exactly equal registry matches (UR-4). It is
// anonymous without a usable entry, and for Docker Hub while the daemon has
// registry mirrors, which would receive the credential too (UR-5). insecure is
// the daemon's IndexConfigs verdict on domain.
func (s *Store) Select(domain string, insecure, mirrors bool) (Auth, error) {
	if s == nil {
		return Auth{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked()
	if err != nil {
		return Auth{}, nil // anonymous, public images keep working (spec §2.1)
	}
	i := slices.IndexFunc(list, func(c Credential) bool { return c.Registry == domain })
	switch {
	case i < 0, mirrors && domain == dockeredit.DockerHub:
		return Auth{}, nil
	case insecure:
		return Auth{}, ErrInsecure
	case s.paused[domain]:
		return Auth{}, ErrPaused
	}
	return Auth{Domain: domain, Header: authHeader(list[i]), gen: s.gen[domain]}, nil
}

// Refused decides what a refusal of a call made with a means (S-12). One
// image the login may not read, or that does not exist, is answered like a
// wrong token, so the same login is asked again with POST /auth: if it is
// accepted, only the image is out of reach and Refused returns false. If it is
// refused or nothing can be learned, the registry is paused and Refused returns
// true. A credential stored again meanwhile is never paused.
func (s *Store) Refused(ctx context.Context, a Auth) bool {
	if s == nil || a.IsZero() {
		return false
	}
	s.mu.Lock()
	list, err := s.loadLocked()
	i := slices.IndexFunc(list, func(c Credential) bool { return c.Registry == a.Domain })
	current := err == nil && i >= 0 && s.gen[a.Domain] == a.gen
	paused := s.paused[a.Domain]
	at, known := s.confirmed[a.Domain]
	s.mu.Unlock()
	switch {
	case !current || paused:
		return true
	case known && time.Since(at) < confirmedFor:
		return false
	}
	accepted := false
	if s.Login != nil {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), confirmTimeout)
		defer cancel()
		accepted = s.Login(lctx, list[i]) == nil // the error can quote remote text
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen[a.Domain] == a.gen {
		if accepted {
			s.confirmed[a.Domain] = time.Now()
		} else {
			s.paused[a.Domain] = true
		}
	}
	return !accepted
}

// Paused reports whether the registry refused its stored credential.
func (s *Store) Paused(domain string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused[domain]
}

// authConfig is the AuthConfig of the Engine API.
type authConfig struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	ServerAddress string `json:"serveraddress"`
}

func authConfigOf(c Credential) authConfig {
	addr := c.Registry
	if addr == dockeredit.DockerHub {
		addr = hubServerAddress
	}
	return authConfig{Username: c.Username, Password: c.Token.Reveal(), ServerAddress: addr}
}

// authHeader is the base64url form of the AuthConfig (spec §2.3).
func authHeader(c Credential) Secret {
	b, err := json.Marshal(authConfigOf(c))
	if err != nil {
		return Secret{} // three strings always marshal
	}
	return NewSecret(base64.URLEncoding.EncodeToString(b))
}

// Effective returns the registries images may be pulled from and checked at
// (spec §3.1). policy is the registries key of a readable policy: missing
// means only those with a credential, an empty list means none at all.
func Effective(policy *[]string, credentials []string) []string {
	if policy != nil && len(*policy) == 0 {
		return nil
	}
	var out []string
	if policy != nil {
		out = slices.Clone(*policy)
	}
	for _, c := range credentials {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// Denied reports whether an error answer of the daemon or a registry means
// that the login was refused. msg is only read, never kept.
func Denied(status int, msg string) bool {
	m := strings.ToLower(msg)
	if strings.Contains(m, "permission denied") {
		return false // the daemon's own file system, not the registry
	}
	return status == 401 || strings.Contains(m, "unauthorized") || strings.Contains(m, "denied") ||
		strings.Contains(m, "incorrect username or password") || strings.Contains(m, "authentication required")
}
