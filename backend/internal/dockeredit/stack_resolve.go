package dockeredit

import (
	"context"
	"errors"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits of the env files of one editor check, the same as for the import
// (stack-apply §7.5.1).
const (
	maxStackEnvFileCount = 32
	maxStackEnvBytes     = 256 << 10
	maxStackEnvEntries   = 256 // per service
	stackEnvBudget       = 5 * time.Second
)

// maxProjectDirectory bounds a project directory, so an audit line never
// cuts it. maxStackBodyDirectory only bounds what is decoded.
const (
	maxProjectDirectory   = 512
	maxStackBodyDirectory = 4096
)

// WarnDraftForeignAuthor marks a preview that reads folders of the acting
// admin for a draft another admin saved (EF-7a).
const WarnDraftForeignAuthor = "draft_foreign_author"

// reStackEnvName is the variable name pattern of the stack parser.
var reStackEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)

// ParseRawEnv adds the variables of a raw format env file to values: one
// NAME=value per line, taken literally, blank lines and "#" comments skipped.
// It returns a finding code or "".
func ParseRawEnv(raw string, values map[string]string) string {
	if !utf8.ValidString(raw) {
		return CodeInvalidValue
	}
	raw = strings.TrimPrefix(raw, "\ufeff")
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		line = strings.TrimLeftFunc(line, unicode.IsSpace)
		if line == "" || line[0] == '#' {
			continue
		}
		key, value, hasValue := strings.Cut(line, "=")
		if !reStackEnvName.MatchString(key) {
			return CodeInvalidValue
		}
		if !hasValue {
			return "env_passthrough_unsupported"
		}
		values[key] = value
		if len(values) > maxStackEnvEntries {
			return CodeTooMany
		}
	}
	return ""
}

// ValidProjectDirectory reports whether dir has the form of a project
// directory: absolute, clean, bounded and without control characters,
// backslash or colon. Where it may point is decided by the service.
func ValidProjectDirectory(dir string) bool {
	return len(dir) <= maxProjectDirectory && dir != "/" && path.IsAbs(dir) && path.Clean(dir) == dir &&
		plainPath(dir) && !strings.ContainsAny(dir, "\\:")
}

// projectDirectoryAllowed applies EF-9: below /home/<user>/ without dot
// segments, or below a trusted bind root, and never a denied path. The
// directory is never opened; it only serves to compute paths.
func (s *Service) projectDirectoryAllowed(dir string) bool {
	if !ValidProjectDirectory(dir) || StackBindDenied(dir) {
		return false
	}
	if underPath(dir, "/home") {
		parts := strings.Split(dir, "/")[2:] // user, first segment, ...
		return len(parts) >= 2 && reHomeName.MatchString(parts[0]) &&
			!slices.ContainsFunc(parts, func(p string) bool { return strings.HasPrefix(p, ".") })
	}
	return slices.ContainsFunc(s.Roots, func(r string) bool { return underPath(dir, r) })
}

func projectDirectoryFinding() StackFinding {
	return StackFinding{Code: CodeInvalidValue, Path: "projectDirectory"}
}

// StackPreviewEnvFile is one env file a plan read for a service. Path is the
// absolute path, Source is [StackEnvUI] or [StackEnvPolicy].
type StackPreviewEnvFile struct {
	Service string `json:"service"`
	Image   string `json:"image"`
	Path    string `json:"path"`
	Source  string `json:"source"`
}

// StackPreviewBind is a relative bind source resolved at the project
// directory.
type StackPreviewBind struct {
	Service string `json:"service"`
	Target  string `json:"target"`
	Path    string `json:"path"`
}

// stackResolution is a structural definition completed with env values and
// absolute paths. def is only usable without findings.
type stackResolution struct {
	def      *StackDefinition
	dir      string // project directory used
	findings []StackFinding
	envFiles []StackPreviewEnvFile
	binds    []StackPreviewBind
	// actorBound reports that a file was read which only the actor may read.
	actorBound bool
}

func (r *stackResolution) addTo(result *StackPreviewResult) {
	result.EnvFiles, result.RelativeBinds, result.ProjectDirectory = r.envFiles, r.binds, r.dir
}

// foreignAuthor reports whether the preview needs draft_foreign_author.
func (r *stackResolution) foreignAuthor(actor string, meta *stackMetadata) bool {
	return meta.DraftSavedBy != actor && r.actorBound
}

type stackEnvRead struct {
	values       map[string]string
	code, source string
	missing      bool
	actorBound   bool
}

// stackResolver holds the state of one resolution.
type stackResolver struct {
	s     *Service
	actor string
	dir   string
	log   hostEnvAudit
	files map[string]stackEnvRead // by absolute path
	bytes int
}

// resolveStack reads the env files of def for actor and joins relative bind
// sources to dir (EF-6 to EF-9). def is not changed. The values exist only in
// the returned definition. It must not run under the stack mutex or a parse
// slot. ev (may be nil) receives the counts of the reads, never names or
// contents. A busy reader or an exhausted budget is rate_limited.
func (s *Service) resolveStack(ctx context.Context, actor, dir string, def *StackDefinition, ev *AuditEvent) (*stackResolution, error) {
	res := &stackResolution{dir: dir}
	if dir != "" && !s.projectDirectoryAllowed(dir) {
		res.findings = []StackFinding{projectDirectoryFinding()}
		return res, nil
	}
	if !def.Unresolved {
		res.def = def
		return res, nil
	}
	budget, cancel := context.WithTimeout(ctx, stackEnvBudget)
	defer cancel()
	r := &stackResolver{s: s, actor: actor, dir: dir, files: map[string]stackEnvRead{}}
	defer func() { r.log.editorAudit(ev) }()

	out := *def
	out.Services = maps.Clone(def.Services)
	for _, name := range def.Order {
		svc := def.Services[name]
		svc.Spec.Mounts = slices.Clone(svc.Spec.Mounts)
		found := len(res.findings)
		r.binds(name, &svc, res)
		if len(svc.EnvFiles) != 0 {
			if err := r.env(budget, name, &svc, res); err != nil {
				return nil, err
			}
		}
		// The shape check of the parser saw neither the merged values nor the
		// joined paths.
		if len(res.findings) == found {
			res.findings = append(res.findings, serviceFindings(name, &svc.Spec, ValidateStackShape(&svc.Spec))...)
		}
		out.Services[name] = svc
	}
	if len(res.findings) == 0 {
		out.Unresolved = false
		res.def = &out
	}
	return res, nil
}

func (r *stackResolver) binds(service string, svc *StackService, res *stackResolution) {
	for _, b := range svc.RelativeBinds {
		if r.dir == "" {
			res.findings = append(res.findings, StackFinding{Code: "bind_relative", Path: b.Path, Line: b.Line, Column: b.Column, Service: service})
			continue
		}
		for i := range svc.Spec.Mounts {
			m := &svc.Spec.Mounts[i]
			if m.Type == "bind" && m.Target == b.Target && !path.IsAbs(m.Source) {
				m.Source = path.Join(r.dir, m.Source)
				res.binds = append(res.binds, StackPreviewBind{Service: service, Target: b.Target, Path: m.Source})
			}
		}
	}
}

// env merges the env files of svc below its environment entries.
func (r *stackResolver) env(ctx context.Context, service string, svc *StackService, res *stackResolution) error {
	values := map[string]string{}
	listed := map[string]bool{}
	for _, ref := range svc.EnvFiles {
		fail := func(code string) {
			res.findings = append(res.findings, StackFinding{Code: code, Path: ref.Path, Line: ref.Line, Column: ref.Column, Service: service})
		}
		target := ref.File
		switch {
		case path.IsAbs(target):
			// Taken only as written (SF-20).
			if path.Clean(target) != target {
				fail(CodeInvalidValue)
				return nil
			}
		case r.dir == "":
			fail("required_missing")
			return nil
		default:
			target = path.Join(r.dir, target)
		}
		file, done := r.files[target]
		if !done {
			if len(r.files) >= maxStackEnvFileCount {
				fail(CodeTooMany)
				return nil
			}
			var err error
			if file, err = r.read(ctx, target); err != nil {
				return err
			}
			r.files[target] = file
		}
		switch {
		case file.missing:
			if ref.Required {
				fail("required_missing")
				return nil
			}
			continue
		case file.code != "":
			fail(file.code)
			return nil
		}
		maps.Copy(values, file.values)
		res.actorBound = res.actorBound || file.actorBound
		if !listed[target] {
			listed[target] = true
			res.envFiles = append(res.envFiles, StackPreviewEnvFile{Service: service, Image: svc.Spec.Image, Path: target, Source: file.source})
		}
	}
	// environment overrides env_file.
	for _, e := range svc.Spec.Env {
		values[e.Name] = e.Value
	}
	if len(values) > maxStackEnvEntries {
		ref := svc.EnvFiles[0]
		res.findings = append(res.findings, StackFinding{Code: CodeTooMany, Path: ref.Path, Line: ref.Line, Column: ref.Column, Service: service})
		return nil
	}
	env := make([]EnvVar, 0, len(values))
	for _, k := range slices.Sorted(maps.Keys(values)) {
		env = append(env, EnvVar{Name: k, Value: values[k]})
	}
	svc.Spec.Env = env
	return nil
}

// read reads and parses one file. Only errors that end the whole operation
// are returned; reader errors can carry paths and never leave here.
func (r *stackResolver) read(ctx context.Context, target string) (stackEnvRead, error) {
	out := stackEnvRead{values: map[string]string{}}
	if ctx.Err() != nil {
		return out, editErr(ErrCodeRateLimited, ctx.Err())
	}
	if r.s.StackReadSecretEnv == nil {
		out.code = "env_file_outside_project"
		return out, nil
	}
	file, err := r.s.StackReadSecretEnv(ctx, r.actor, target)
	r.log.record(ctx, file, err)
	switch {
	case errors.Is(err, ErrHostEnvBusy):
		return out, editErr(ErrCodeRateLimited, err)
	case err != nil && ctx.Err() != nil:
		return out, editErr(ErrCodeRateLimited, ctx.Err())
	case errors.Is(err, ErrHostEnvMissing):
		out.missing = true
	// An inactive release is no release, not a missing file.
	case errors.Is(err, ErrHostEnvOutside) || err != nil && file.Inactive != nil:
		out.code = "env_file_outside_project"
	case err != nil:
		out.code = CodeInvalidValue
	case len(file.Contents) > maxStackEnvBytes-r.bytes:
		out.code = "yaml_too_large"
	default:
		r.bytes += len(file.Contents)
		out.code = ParseRawEnv(file.Contents, out.values)
		out.source, out.actorBound = StackEnvPolicy, file.ActorBound
		if file.FolderID != "" {
			out.source = StackEnvUI
		}
	}
	return out, nil
}

// editorAudit copies the counts of an editor check to ev. File names are
// left out: the editor paths audit counts and folder IDs only.
func (log *hostEnvAudit) editorAudit(ev *AuditEvent) {
	if ev == nil {
		return
	}
	ev.EnvFilesRejected, ev.EnvFilesSecret = log.rejected, log.secret
	ev.EnvFilesUI, ev.EnvFolderIDs, ev.ReleasesInactive = log.ui, log.folderIDs, log.inactive
}

// hiddenEnv names the services whose env values a preview must not show
// (EF-6a, A-1); all hides them for every service.
type hiddenEnv struct {
	services map[string]bool
	all      bool
}

// stackHiddenEnv collects the services with env_file in def or in other,
// the definition that is not being planned (deployed for a preview, draft for
// an update). An unparsable other hides everything.
func (s *Service) stackHiddenEnv(ctx context.Context, name string, def *StackDefinition, other []byte) (hiddenEnv, error) {
	h := hiddenEnv{services: map[string]bool{}}
	add := func(d *StackDefinition) {
		for service, svc := range d.Services {
			if len(svc.EnvFiles) != 0 {
				h.services[service] = true
			}
		}
	}
	add(def)
	if other != nil {
		parsed, _, err := s.parseStackDraft(ctx, other, name)
		if err != nil {
			return h, err
		}
		if parsed == nil {
			h.all = true
		} else {
			add(parsed)
		}
	}
	return h, nil
}

// envChangePath reports whether a change or adjustment path carries an env
// value.
func envChangePath(p string) bool {
	return p == "env" || strings.HasPrefix(p, "env.") || strings.HasPrefix(p, "env[")
}

// redact empties old and new of every env change and adjustment of the hidden
// services. The plan digest keeps the real values.
func (h hiddenEnv) redact(result *StackPreviewResult) {
	for i := range result.Services {
		sv := &result.Services[i]
		if !h.all && !h.services[sv.Service] {
			continue
		}
		sv.Changes = slices.Clone(sv.Changes)
		for j := range sv.Changes {
			c := &sv.Changes[j]
			if !envChangePath(c.Path) {
				continue
			}
			kind := c.kind
			if kind == "" {
				kind = ChangeChanged
			}
			*c = Change{Path: c.Path, Sensitive: c.Sensitive, Kind: kind, kind: kind}
		}
		sv.Adjustments = slices.Clone(sv.Adjustments)
		for j := range sv.Adjustments {
			if a := &sv.Adjustments[j]; envChangePath(a.Path) {
				a.Old, a.New = "", ""
			}
		}
	}
}
