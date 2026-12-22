package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Limits of the list operation (spec §7.1).
const (
	maxContainers = 1024
	observeTTL    = 10 * time.Second
	observeBudget = 12 * time.Second
	// maxName bounds a container name, so 1024 entries fit the response.
	maxName = 128
	// staleAfter is the age from which a known digest is shown as error.
	staleAfter = 7 * 24 * time.Hour
)

const (
	composeProjectLabel    = "com.docker.compose.project"
	composeServiceLabel    = "com.docker.compose.service"
	dockpitStackLabel      = "io.dockpit.stack"
	composeOneoffLabel     = "com.docker.compose.oneoff"
	composeWorkingDirLabel = "com.docker.compose.project.working_dir"
)

// Config is the host configuration of the check.
type Config struct {
	Engine Engine
	// Policy is nil if the policy file was rejected.
	Policy   *dockeredit.Policy
	StateDir string
	Owner    dockeredit.OwnerFunc // nil = stat; tests inject a fake
	Log      *slog.Logger
	Audit    func(AuditEvent)
	// Credentials are the stored registry logins; nil means none.
	Credentials *registryauth.Store
}

// Service runs the update check. It is safe for concurrent use. Runs stay
// off until [Service.Start]; [Service.Wait] returns once the runner ended.
type Service struct {
	// Stacks names the Dockpit stacks. Set before Start; nil means none, so
	// every Compose container is unmanaged (fail closed).
	Stacks func() map[string]bool
	// Projects names the registered Compose stacks. Set before Start; nil
	// means none.
	Projects func() map[string]ComposeProject

	engine    Engine
	log       *slog.Logger
	auditSink func(AuditEvent)
	// policy is the registries key of the host policy; the effective list
	// also has the registries with a credential and is read per use.
	policy   *[]string
	creds    *registryauth.Store
	interval time.Duration
	// off is why the check can never run, "" if that depends on the
	// registries only.
	off string

	files   *dockeredit.StateFiles // nil if the state directory is unusable
	origins originStore

	// cacheMu guards cache; it is never held during a registry query.
	cacheMu sync.Mutex
	cache   map[string]cacheEntry

	mu         sync.Mutex
	started    bool
	active     bool // a run is in progress
	queued     bool // a manual run waits for the runner
	lastManual time.Time
	lastRun    time.Time
	nextRun    time.Time
	// stale holds registries whose credential was just stored: the next run
	// asks them whatever their last attempt.
	stale  map[string]bool
	manual chan struct{}
	wg     sync.WaitGroup
	// paused holds registry domains skipped after a rate limit until the
	// next scheduled run; pauseMu guards it (runner and update preview).
	pauseMu sync.Mutex
	paused  map[string]bool

	observeMu sync.Mutex
	observeAt time.Time
	snapshot  *snapshot
	flight    *flight
}

// New builds the service and opens its state. It never fails: an unusable
// configuration or state directory keeps the check off (fail closed).
func New(c Config) *Service {
	s := &Service{engine: c.Engine, log: c.Log, auditSink: c.Audit, manual: make(chan struct{}, 1),
		cache: map[string]cacheEntry{}, paused: map[string]bool{}, creds: c.Credentials,
		stale: map[string]bool{}, interval: defaultInterval}
	if s.log == nil {
		s.log = slog.Default()
	}
	if c.Policy != nil {
		s.policy = c.Policy.Registries
		if u := c.Policy.UpdateCheck; u != nil {
			s.interval = time.Duration(u.IntervalHours) * time.Hour
		}
	}
	switch {
	case c.Policy == nil:
		s.off = ReasonUnavailable
	case c.Policy.UpdateCheck == nil:
		s.off = ReasonNotConfigured
	}
	files, err := dockeredit.OpenStateFiles(c.StateDir, c.Owner)
	if err != nil {
		s.log.Warn("update check disabled: state directory unusable", "error", err)
		s.off = ReasonUnavailable
		return s
	}
	s.files, s.origins.files = files, files
	s.loadCache()
	return s
}

// loadCache reads the cache once; anything wrong discards it (spec §6.3).
func (s *Service) loadCache() {
	data, err := s.files.Read(cacheFile, maxCacheSize)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var cache map[string]cacheEntry
	if err == nil {
		cache, err = parseCache(data, s.registries(), time.Now())
	}
	if err != nil {
		s.log.Warn("update cache discarded", "error", err)
		return
	}
	s.cache = cache
	for _, e := range cache {
		if e.AttemptedAt.After(s.lastRun) {
			s.lastRun = e.AttemptedAt
		}
	}
}

// registries returns the effective registry list (registry spec §3.1).
func (s *Service) registries() []string {
	if s.off == ReasonUnavailable {
		return nil
	}
	return registryauth.Effective(s.policy, s.creds.Domains())
}

// reason is why the check is off now, "" if it is on.
func (s *Service) reason() string {
	switch {
	case s.off != "":
		return s.off
	case len(s.registries()) == 0:
		return ReasonNoRegistries
	}
	return ""
}

func (s *Service) enabled() bool { return s.reason() == "" }

// CredentialChanged takes over a stored or removed credential at once. A
// stored one ends the rate limit pause of the registry and starts a run, also
// for the very first credential (R-5).
func (s *Service) CredentialChanged(domain string, stored bool) {
	s.observeMu.Lock()
	s.snapshot = nil // references are classified against the registry list
	s.observeMu.Unlock()
	s.unpause(domain)
	if !stored || !s.enabled() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stale[domain] = true
	if s.started && !s.queued {
		s.queued = true
		s.manual <- struct{}{} // buffered; queued guards a second send
	}
}

// Users returns the names of the containers per registry domain of their
// image; complete is false if not all could be read. No registry is asked.
func (s *Service) Users(ctx context.Context) (map[string][]string, bool) {
	snap, err := s.cachedSnapshot(ctx)
	if err != nil {
		s.log.Warn("registry users: containers unreadable", "error", err)
		return nil, false
	}
	out := map[string][]string{}
	for _, o := range snap.containers {
		if o.domain != "" && reContainerName.MatchString(o.name) {
			out[o.domain] = append(out[o.domain], o.name)
		}
	}
	return out, snap.complete
}

// domainOf returns the registry domain of a container's image reference, "" for
// an image ID or an unreadable reference.
func domainOf(ref string) string {
	if isImageID(ref) {
		return ""
	}
	if !strings.Contains(ref, "@") && !hasTag(ref) {
		ref += ":latest"
	}
	p, code := dockeredit.ParsePullRef(ref)
	if code != "" {
		return ""
	}
	return p.Domain
}

func (s *Service) audit(ev AuditEvent) {
	if s.auditSink != nil {
		s.auditSink(ev)
	}
}

// RecordPull notes that the helper's own pull job loaded canonical (spec
// §5.5). It never fails the pull.
func (s *Service) RecordPull(canonical, user string) {
	if s.files == nil {
		return
	}
	err := s.origins.update(func(list map[string]originEntry) error {
		if _, ok := list[canonical]; !ok {
			list[canonical] = originEntry{Canonical: canonical, Source: OriginPulled, User: user, At: time.Now().UTC()}
		}
		return nil
	})
	if err != nil {
		s.log.Warn("update origin not recorded", "ref", canonical, "error", err)
	}
}

// observed is one container as Docker shows it now.
// ComposeProject tells the containers of a registered Compose stack
// (stack-compose spec §8, SC-19).
type ComposeProject struct {
	// Dir is the registered folder, Confirmed are the containers taken over.
	Dir       string
	Confirmed []string
	// Images is the image reference per service of the deployed state.
	Images map[string]string
}

// owns reports whether the container is an own one of p.
func (p ComposeProject) owns(id string, labels map[string]string) bool {
	return p.Dir != "" && !strings.EqualFold(labels[composeOneoffLabel], "True") &&
		(labels[composeWorkingDirLabel] == p.Dir || slices.Contains(p.Confirmed, id))
}

// stackSet are the stacks of both kinds as one look sees them.
type stackSet struct {
	// registries is the effective list of this look.
	registries []string
	stacks     map[string]bool
	projects   map[string]ComposeProject
}

func (s *Service) known() stackSet {
	out := stackSet{registries: s.registries()}
	if s.Stacks != nil {
		out.stacks = s.Stacks()
	}
	if s.Projects != nil {
		out.projects = s.Projects()
	}
	return out
}

type observed struct {
	compose                  bool
	id, name, stack, service string
	unmanaged                bool
	ref                      reference
	domain                   string   // registry of the image reference, "" if none
	imageID                  string   // C
	tagID                    string   // T, "" if the reference is missing locally
	digestsC, digestsT       []string // RD(C), RD(T)
}

type snapshot struct {
	containers []observed
	// complete is false if containers were left out.
	complete bool
}

type flight struct {
	done chan struct{}
	snap *snapshot
	err  error
}

// cachedSnapshot returns one shared observation of at most 10 s age. The
// first caller observes; the others wait for its result.
func (s *Service) cachedSnapshot(ctx context.Context) (*snapshot, error) {
	s.observeMu.Lock()
	if s.snapshot != nil && time.Since(s.observeAt) < observeTTL {
		snap := s.snapshot
		s.observeMu.Unlock()
		return snap, nil
	}
	if f := s.flight; f != nil {
		s.observeMu.Unlock()
		select {
		case <-f.done:
			return f.snap, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	s.flight = f
	s.observeMu.Unlock()

	// Detached: a caller that gives up must not fail the other waiters.
	octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), observeBudget)
	defer cancel()
	f.snap, f.err = s.observe(octx)
	s.observeMu.Lock()
	defer s.observeMu.Unlock()
	if f.err == nil {
		s.snapshot, s.observeAt = f.snap, time.Now()
	}
	s.flight = nil
	close(f.done)
	return f.snap, f.err
}

// observe inspects every container and its image. Kept old containers are
// left out (spec §6.2).
func (s *Service) observe(ctx context.Context) (*snapshot, error) {
	list, err := s.engine.ContainerList(ctx)
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	var backups map[string]bool
	backupsKnown := false
	if s.files != nil {
		if backups, err = s.files.BackupIDs(); err == nil {
			backupsKnown = true
		} else {
			s.log.Warn("update check: backup list unreadable", "error", err)
		}
	}
	known := s.known()
	snap := &snapshot{complete: true}
	slices.SortFunc(list, func(a, b dockeredit.ContainerSummary) int { return strings.Compare(a.ID, b.ID) })
	if len(list) > maxContainers {
		s.log.Warn("update check: too many containers", "left_out", len(list)-maxContainers)
		list, snap.complete = list[:maxContainers], false
	}
	images := map[string]*image{}
	for _, c := range list {
		if backups[c.ID] {
			continue
		}
		o, err := s.observeOne(ctx, c.ID, known, images)
		if ctx.Err() != nil {
			return nil, fmt.Errorf("observe containers: %w", ctx.Err())
		}
		if errors.Is(err, dockeredit.ErrNotFound) {
			continue // removed meanwhile
		}
		if err != nil {
			s.log.Warn("update check: container skipped", "container", c.ID, "error", err)
			snap.complete = false
			continue
		}
		// Without the backup list the reserved name marks kept containers.
		if !backupsKnown && dockeredit.ReservedName(o.name) {
			continue
		}
		snap.containers = append(snap.containers, o)
	}
	slices.SortFunc(snap.containers, func(a, b observed) int { return strings.Compare(a.name, b.name) })
	return snap, nil
}

type image struct {
	ID          string   `json:"Id"`
	RepoDigests []string `json:"RepoDigests"`
}

// inspectImage returns nil without error for a missing image.
func (s *Service) inspectImage(ctx context.Context, ref string, seen map[string]*image) (*image, error) {
	if img, ok := seen[ref]; ok {
		return img, nil
	}
	raw, err := s.engine.ImageInspect(ctx, ref)
	if errors.Is(err, dockeredit.ErrNotFound) {
		seen[ref] = nil
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("image inspect: %w", err)
	}
	img := &image{}
	if err := json.Unmarshal(raw, img); err != nil || !isImageID(img.ID) {
		return nil, fmt.Errorf("image inspect: %w", errBadResponse)
	}
	seen[ref] = img
	return img, nil
}

func (s *Service) observeOne(ctx context.Context, id string, known stackSet, images map[string]*image) (observed, error) {
	raw, err := s.engine.ContainerInspect(ctx, id, false)
	if err != nil {
		return observed{}, fmt.Errorf("container inspect: %w", err)
	}
	var in struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Image  string `json:"Image"`
		Config struct {
			Image  string            `json:"Image"`
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.ID != id || !isImageID(in.Image) {
		return observed{}, fmt.Errorf("container inspect: %w", errBadResponse)
	}
	name := strings.TrimPrefix(in.Name, "/")
	o := observed{id: id, name: name[:min(len(name), maxName)], imageID: in.Image,
		ref: classifyRef(in.Config.Image, known.registries), domain: domainOf(in.Config.Image)}
	// Rule 1 of spec §5.3.
	labels := in.Config.Labels
	project, compose := labels[composeProjectLabel]
	switch {
	case dockeredit.SwarmManaged(labels):
		o.unmanaged = true
	case compose && known.stacks[project] && labels[dockpitStackLabel] == project:
		o.stack = project
		if svc := labels[composeServiceLabel]; dockeredit.ValidComposeProject(svc) {
			o.service = svc
		}
	case compose && known.projects[project].owns(id, labels):
		o.stack, o.compose = project, true
		svc := labels[composeServiceLabel]
		if dockeredit.ValidComposeProject(svc) {
			o.service = svc
		}
		// A pinned image ID (stack brought back to its earlier state) is
		// judged by the reference it stands for.
		if ref := known.projects[project].Images[svc]; ref != "" && isImageID(in.Config.Image) {
			o.ref, o.domain = classifyRef(ref, known.registries), domainOf(ref)
		}
	case compose:
		o.unmanaged = true
	}
	if o.unmanaged || o.ref.status != "" {
		return o, nil
	}
	c, err := s.inspectImage(ctx, o.imageID, images)
	if err != nil {
		return observed{}, err
	}
	if c != nil {
		o.digestsC = repoDigests(c.RepoDigests, o.ref.repo)
	}
	t, err := s.inspectImage(ctx, o.ref.canonical, images)
	if err != nil {
		return observed{}, err
	}
	if t != nil {
		o.tagID, o.digestsT = t.ID, repoDigests(t.RepoDigests, o.ref.repo)
	}
	return o, nil
}

// status applies the rules of spec §5.3 in their binding order. cached is
// nil for a reference that was never checked.
func (s *Service) status(o observed, origins map[string]originEntry, cached *cacheEntry, now time.Time) Container {
	c := Container{ID: o.id, Name: o.name, Stack: o.stack, Service: o.service, Compose: o.compose, Ref: o.ref.display, Hints: []string{}}
	switch {
	case o.unmanaged:
		c.Status = StatusUnmanagedCompose
		return c
	case o.ref.status != "":
		c.Status = o.ref.status
		c.Hints = append(c.Hints, o.ref.hints...)
		return c
	}
	origin, proven := origins[o.ref.canonical]
	if proven {
		c.Origin = origin.Source
	}
	switch {
	case s.off != "": // an allowed registry implies a non-empty list
		c.Status = StatusUnknown
	case o.isLocal():
		c.Status = StatusLocal
	case !proven:
		c.Status, c.Code = StatusUnknown, CodeOriginUnconfirmed
	case cached == nil:
		c.Status = StatusUnknown
	case cached.RemoteDigest == "":
		c.Status = StatusUnknown
		if cached.Code != "" {
			c.Status, c.Code = StatusError, cached.Code
		}
	default:
		c.RemoteDigest, c.CheckedAt = cached.RemoteDigest, cached.CheckedAt
		if now.Sub(cached.CheckedAt) > staleAfter {
			c.Status, c.Code = StatusError, cached.Code
			if c.Code == "" {
				c.Code = CodeCheckFailed
			}
			return c
		}
		c.Status = StatusUpdateAvailable
		if slices.Contains(o.digestsC, cached.RemoteDigest) {
			c.Status = StatusCurrent
		}
		if o.tagID != o.imageID {
			c.Hints = append(c.Hints, HintTagMoved)
		}
	}
	return c
}

// statuses evaluates a snapshot against the current origins and cache. No
// registry is asked.
func (s *Service) statuses(snap *snapshot) []Container {
	var origins map[string]originEntry
	if s.files != nil {
		var err error
		if origins, err = s.origins.load(); err != nil {
			s.log.Warn("update origins unusable: no reference has a proof", "error", err)
		}
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	now := time.Now()
	out := make([]Container, 0, len(snap.containers))
	for _, o := range snap.containers {
		var cached *cacheEntry
		if e, ok := s.cache[o.ref.canonical]; ok {
			cached = &e
		}
		out = append(out, s.status(o, origins, cached, now))
	}
	return out
}

// List returns the status per container (docker.update.list).
func (s *Service) List(ctx context.Context) (*List, error) {
	snap, err := s.cachedSnapshot(ctx)
	if err != nil {
		return nil, &Error{Status: http.StatusServiceUnavailable, Code: CodeDockerUnavailable, Err: err}
	}
	reason := s.reason()
	res := &List{Enabled: reason == "", Reason: reason, Containers: s.statuses(snap)}
	s.mu.Lock()
	defer s.mu.Unlock()
	res.Running, res.LastRunAt = s.active || s.queued, s.lastRun.UTC()
	if reason == "" {
		res.NextRunAt = s.nextRun.UTC()
	}
	return res, nil
}

func invalid(err error) *Error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: CodeInvalidInput, Err: err}
}

func disabled(err error) *Error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: CodeCheckDisabled, Err: err}
}

// SetOrigins gives or withdraws the consent per reference
// (docker.update.origins.set). Either every reference passes its
// precondition or nothing is written. Every outcome is audited.
func (s *Service) SetOrigins(ctx context.Context, user string, req OriginsRequest) error {
	allowed := req.Allowed != nil && *req.Allowed
	ev := AuditEvent{Operation: OpOriginSet, User: user, Allowed: allowed, Outcome: "success"}
	for _, r := range req.Refs[:min(len(req.Refs), maxOriginRefs)] {
		ev.Refs = append(ev.Refs, dockeredit.SanitizeRef(r))
	}
	err := s.setOrigins(ctx, user, req)
	var e *Error
	if errors.As(err, &e) {
		ev.Outcome = e.Code
		if e.Err != nil {
			s.log.Warn("update origins refused", "code", e.Code, "error", e.Err)
		}
	}
	s.audit(ev)
	return err
}

func (s *Service) setOrigins(ctx context.Context, user string, req OriginsRequest) error {
	if req.Allowed == nil || len(req.Refs) == 0 || len(req.Refs) > maxOriginRefs {
		return invalid(nil)
	}
	for i, r := range req.Refs {
		if slices.Contains(req.Refs[:i], r) {
			return invalid(nil)
		}
	}
	// Withdrawing works while the check is off; consenting does not.
	if s.files == nil || (*req.Allowed && !s.enabled()) {
		return disabled(nil)
	}
	unconfirmed := map[string]bool{}
	if *req.Allowed {
		snap, err := s.cachedSnapshot(ctx)
		if err != nil {
			return &Error{Status: http.StatusServiceUnavailable, Code: CodeDockerUnavailable, Err: err}
		}
		for i, c := range s.statuses(snap) {
			if c.Code == CodeOriginUnconfirmed {
				unconfirmed[snap.containers[i].ref.canonical] = true
			}
		}
	}
	err := s.origins.update(func(list map[string]originEntry) error {
		for _, r := range req.Refs {
			if !*req.Allowed {
				if _, ok := list[r]; !ok {
					return invalid(nil)
				}
				delete(list, r)
				continue
			}
			// Never a free name: only the reference of an existing container
			// that waits for consent.
			if !unconfirmed[r] {
				return invalid(nil)
			}
			if _, ok := list[r]; !ok {
				list[r] = originEntry{Canonical: r, Source: OriginConsent, User: user, At: time.Now().UTC()}
			}
		}
		return nil
	})
	var e *Error
	switch {
	case err == nil || errors.As(err, &e):
		return err
	case errors.Is(err, errOriginsFull):
		return &Error{Status: http.StatusConflict, Code: CodeOriginListFull, Err: err}
	}
	return &Error{Status: http.StatusServiceUnavailable, Code: CodeOriginListUnavailable, Err: err}
}
