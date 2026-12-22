package registryauth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Error codes of the operations (spec §8). Clients branch on them.
const (
	CodeInvalidInput           = dockeredit.ErrCodeInvalid
	CodeRegistryInsecure       = "registry_insecure"
	CodeRegistryAuthFailed     = "registry_auth_failed"
	CodeRegistryUnreachable    = "registry_unreachable"
	CodeCredentialsUnavailable = "credentials_unavailable"
	CodeCredentialsFull        = "credentials_full"
	CodeNotFound               = dockeredit.ErrCodeNotFound
	CodeRateLimited            = "rate_limited"
	CodeDockerUnavailable      = "docker_unavailable"
	CodeInternal               = "internal"
)

// CodeMirror is the lastError of a Docker Hub credential that is not used
// because the daemon has registry mirrors (UR-5).
const CodeMirror = "registry_auth_mirror"

// Bounds of the requests and the list.
const (
	// MaxBody bounds the bodies of set and delete.
	MaxBody      = 8 << 10
	MaxAddresses = 16
	MaxUsedBy    = 50
	setPerMinute = 5
	infoTimeout  = 4 * time.Second
	// loginTimeout stays below the client timeout of dockpitd.
	loginTimeout = 8 * time.Second
	usedByBudget = 8 * time.Second
)

// SetRequest is the body of the helper route that stores a credential.
// Addresses are the addresses of the registry name as dockpitd resolved them;
// the helper has no network of its own (R-1).
type SetRequest struct {
	Username  string   `json:"username"`
	Token     Secret   `json:"token"`
	Addresses []string `json:"addresses"`
}

// DeleteRequest is the body of the delete route; ConfirmName is the registry.
type DeleteRequest struct {
	ConfirmName string `json:"confirmName"`
}

// Results of set.
const (
	ResultCreated  = "created"
	ResultReplaced = "replaced"
)

// SetResult is the answer of set.
type SetResult struct {
	Registry string `json:"registry"`
	Result   string `json:"result"`
	// Unverified: stored although POST /auth could not be asked.
	Unverified bool `json:"unverified"`
	// RegistryAllowed: the credential unlocked a registry the policy does not
	// list (spec §3.1).
	RegistryAllowed bool `json:"registryAllowed"`
}

// UsedBy names the containers with images of one registry (S-18). Complete is
// false if they could not all be read.
type UsedBy struct {
	Count    int      `json:"count"`
	Names    []string `json:"names"`
	Complete bool     `json:"complete"`
}

// Entry is one element of the list answer. It never carries the token, not
// even in part (UR-1).
type Entry struct {
	Registry  string    `json:"registry"`
	Username  string    `json:"username"`
	UpdatedAt time.Time `json:"updatedAt"`
	UpdatedBy string    `json:"updatedBy"`
	LastError string    `json:"lastError"`
	UsedBy    UsedBy    `json:"usedBy"`
}

// Audit operations.
const (
	OpList   = "registry_credential_list"
	OpSet    = "registry_credential_set"
	OpDelete = "registry_credential_delete"
)

// OutcomeRequested marks the record written before a change.
const OutcomeRequested = "requested"

// AuditEvent is one audit record; it has no field for a token.
type AuditEvent struct {
	Operation string
	Outcome   string
	User      string
	Registry  string
	Username  string
	// Result is created or replaced.
	Result          string
	RegistryAllowed bool
	Unverified      bool
}

// Error is a classified failure. Status is the HTTP status for the helper
// socket. It never carries remote text.
type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string { return e.Code }

func fail(status int, code string) *Error { return &Error{Status: status, Code: code} }

// Service runs the credential operations. It is safe for concurrent use.
type Service struct {
	Store  *Store
	Daemon Daemon
	// Policy is the registries key of the host policy; PolicyRejected means
	// the file was rejected, then nothing is effective.
	Policy         *[]string
	PolicyRejected bool
	// Users returns the container names per registry domain; complete is
	// false if some could not be read. Nil means unknown.
	Users func(ctx context.Context) (byDomain map[string][]string, complete bool)
	// Changed is told every stored or removed credential.
	Changed func(registry string, stored bool)
	Log     *slog.Logger
	// Audit receives the outcome records, AuditSync the record that must be
	// written before a change (S-12). A nil AuditSync refuses every change.
	Audit     func(AuditEvent)
	AuditSync func(AuditEvent) error
	Now       func() time.Time // nil = time.Now

	// write serialises set and delete, so the audit names what happened.
	write sync.Mutex

	mu      sync.Mutex
	buckets map[string]bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) audit(ev AuditEvent) {
	if s.Audit != nil {
		s.Audit(ev)
	}
}

// take consumes one of the 5 sets per minute of user.
func (s *Service) take(user string) bool {
	const interval = time.Minute / setPerMinute
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.buckets == nil {
		s.buckets = map[string]bucket{}
	}
	for u, b := range s.buckets { // drop refilled buckets so the map stays small
		if u != user && now.Sub(b.last) >= time.Minute {
			delete(s.buckets, u)
		}
	}
	b, ok := s.buckets[user]
	if !ok {
		b = bucket{tokens: setPerMinute, last: now}
	}
	b.tokens = min(setPerMinute, b.tokens+float64(now.Sub(b.last))/float64(interval))
	b.last = now
	ok = b.tokens >= 1
	if ok {
		b.tokens--
	}
	s.buckets[user] = b
	return ok
}

// List returns the stored credentials without their tokens.
func (s *Service) List(ctx context.Context) ([]Entry, error) {
	list, err := s.Store.Entries()
	if err != nil {
		return nil, storeError(err)
	}
	out := make([]Entry, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	var users map[string][]string
	complete := false
	if s.Users != nil {
		uctx, cancel := context.WithTimeout(ctx, usedByBudget)
		defer cancel()
		users, complete = s.Users(uctx)
	}
	mirrors := false
	if slices.ContainsFunc(list, func(c Credential) bool { return c.Registry == dockeredit.DockerHub }) {
		ictx, cancel := context.WithTimeout(ctx, infoTimeout)
		defer cancel()
		cfg, err := s.Daemon.RegistryConfig(ictx)
		if err != nil {
			s.log().Warn("registry list: docker info failed", "error", err)
		}
		mirrors = len(cfg.Mirrors) > 0
	}
	for _, c := range list {
		names := users[c.Registry]
		e := Entry{Registry: c.Registry, Username: c.Username, UpdatedAt: c.UpdatedAt.UTC(), UpdatedBy: c.UpdatedBy,
			UsedBy: UsedBy{Count: len(names), Names: append([]string{}, names[:min(len(names), MaxUsedBy)]...), Complete: complete}}
		switch {
		case mirrors && c.Registry == dockeredit.DockerHub:
			e.LastError = CodeMirror
		case s.Store.Paused(c.Registry):
			e.LastError = CodeRegistryAuthFailed
		}
		out = append(out, e)
	}
	return out, nil
}

// Set stores the credential of registry after the checks of spec §8. Every
// outcome is audited; on any failure nothing is stored.
func (s *Service) Set(ctx context.Context, user, registry string, req SetRequest) (*SetResult, error) {
	ev := AuditEvent{Operation: OpSet, User: user}
	res, err := s.set(ctx, user, registry, req, &ev)
	ev.Outcome = outcome(err)
	s.audit(ev)
	return res, err
}

func (s *Service) set(ctx context.Context, user, registry string, req SetRequest, ev *AuditEvent) (*SetResult, error) {
	if !s.take(user) {
		return nil, fail(http.StatusTooManyRequests, CodeRateLimited)
	}
	if !ValidRegistry(registry) {
		return nil, fail(http.StatusUnprocessableEntity, CodeInvalidInput)
	}
	ev.Registry = registry
	if !ValidToken(req.Token) || !ValidUsername(req.Username, req.Token) {
		return nil, fail(http.StatusUnprocessableEntity, CodeInvalidInput)
	}
	ev.Username = req.Username
	addrs, ok := parseAddresses(req.Addresses)
	if !ok {
		return nil, fail(http.StatusUnprocessableEntity, CodeInvalidInput)
	}
	s.write.Lock()
	defer s.write.Unlock()
	list, err := s.Store.Entries()
	if err != nil {
		return nil, storeError(err)
	}
	ev.Result = ResultCreated
	if slices.ContainsFunc(list, func(c Credential) bool { return c.Registry == registry }) {
		ev.Result = ResultReplaced
	} else if len(list) >= maxEntries {
		return nil, fail(http.StatusConflict, CodeCredentialsFull)
	}
	ictx, cancel := context.WithTimeout(ctx, infoTimeout)
	defer cancel()
	cfg, err := s.Daemon.RegistryConfig(ictx)
	if err != nil {
		s.log().Warn("registry credential: docker info failed", "error", err)
		return nil, fail(http.StatusServiceUnavailable, CodeDockerUnavailable)
	}
	if insecure(cfg, registry, addrs) {
		return nil, fail(http.StatusUnprocessableEntity, CodeRegistryInsecure)
	}
	c := Credential{Registry: registry, Username: req.Username, Token: req.Token, UpdatedBy: user, UpdatedAt: s.now().UTC()}
	// With mirrors dockerd's POST /auth still asks the registry itself
	// (spec §2.3), so the test is the same for Docker Hub.
	actx, acancel := context.WithTimeout(ctx, loginTimeout)
	defer acancel()
	err = s.Daemon.CheckLogin(actx, c)
	switch {
	case ctx.Err() != nil:
		// The caller gave up: that is not "could not ask", store nothing.
		return nil, fail(http.StatusInternalServerError, CodeInternal)
	case errors.Is(err, ErrDenied):
		return nil, fail(http.StatusUnprocessableEntity, CodeRegistryAuthFailed)
	case err != nil:
		ev.Unverified = true
		s.log().Warn("registry credential stored unverified", "registry", registry)
	}
	ev.RegistryAllowed = s.unlocks(registry)
	if err := s.before(*ev); err != nil {
		return nil, err
	}
	replaced, err := s.Store.Put(c)
	if err != nil {
		return nil, storeError(err)
	}
	if s.Changed != nil {
		s.Changed(registry, true)
	}
	res := &SetResult{Registry: registry, Result: ResultCreated, Unverified: ev.Unverified, RegistryAllowed: ev.RegistryAllowed}
	if replaced {
		res.Result = ResultReplaced
	}
	return res, nil
}

// Delete removes the credential of registry; confirmName must name it.
func (s *Service) Delete(ctx context.Context, user, registry, confirmName string) error {
	ev := AuditEvent{Operation: OpDelete, User: user}
	err := s.delete(registry, confirmName, &ev)
	ev.Outcome = outcome(err)
	s.audit(ev)
	return err
}

func (s *Service) delete(registry, confirmName string, ev *AuditEvent) error {
	if !ValidRegistry(registry) {
		return fail(http.StatusUnprocessableEntity, CodeInvalidInput)
	}
	ev.Registry = registry
	if confirmName != registry {
		return fail(http.StatusUnprocessableEntity, CodeInvalidInput)
	}
	s.write.Lock()
	defer s.write.Unlock()
	list, err := s.Store.Entries()
	if err != nil {
		return storeError(err)
	}
	i := slices.IndexFunc(list, func(c Credential) bool { return c.Registry == registry })
	if i < 0 {
		return fail(http.StatusNotFound, CodeNotFound)
	}
	ev.Username = list[i].Username
	if err := s.before(*ev); err != nil {
		return err
	}
	if err := s.Store.Delete(registry); err != nil {
		return storeError(err)
	}
	if s.Changed != nil {
		s.Changed(registry, false)
	}
	return nil
}

// before writes the record that must exist before a change.
func (s *Service) before(ev AuditEvent) error {
	ev.Outcome = OutcomeRequested
	if s.AuditSync != nil {
		err := s.AuditSync(ev)
		if err == nil {
			return nil
		}
		s.log().Error("registry credential not changed: audit record not written", "error", err)
	}
	return fail(http.StatusInternalServerError, CodeInternal)
}

// unlocks reports whether a credential makes registry effective although the
// policy does not list it (spec §3.1).
func (s *Service) unlocks(registry string) bool {
	if s.PolicyRejected {
		return false
	}
	if s.Policy != nil && slices.Contains(*s.Policy, registry) {
		return false
	}
	return slices.Contains(Effective(s.Policy, []string{registry}), registry)
}

func outcome(err error) string {
	var e *Error
	switch {
	case err == nil:
		return "success"
	case errors.As(err, &e):
		return e.Code
	}
	return CodeInternal
}

func storeError(err error) *Error {
	switch {
	case errors.Is(err, ErrFull):
		return fail(http.StatusConflict, CodeCredentialsFull)
	case errors.Is(err, ErrNotFound):
		return fail(http.StatusNotFound, CodeNotFound)
	case errors.Is(err, ErrInvalid):
		return fail(http.StatusUnprocessableEntity, CodeInvalidInput)
	}
	return fail(http.StatusServiceUnavailable, CodeCredentialsUnavailable)
}

// parseAddresses accepts 1 to 16 IP addresses, IPv4-in-IPv6 unpacked (R-1).
func parseAddresses(in []string) ([]netip.Addr, bool) {
	if len(in) == 0 || len(in) > MaxAddresses {
		return nil, false
	}
	out := make([]netip.Addr, 0, len(in))
	for _, v := range in {
		a, err := netip.ParseAddr(v)
		if err != nil {
			return nil, false
		}
		out = append(out, a.WithZone("").Unmap())
	}
	return out, true
}

// insecure reports whether no credential may be stored for domain: the daemon
// marks it insecure, or one of its addresses lies in an insecure range (UR-6).
// An unreadable range counts as a match.
func insecure(cfg RegistryConfig, domain string, addrs []netip.Addr) bool {
	if ic, ok := cfg.IndexConfigs[domain]; ok && !ic.Secure {
		return true
	}
	for _, c := range cfg.InsecureRegistryCIDRs {
		prefix, err := netip.ParsePrefix(c)
		if err != nil || slices.ContainsFunc(addrs, prefix.Contains) {
			return true
		}
	}
	return false
}
