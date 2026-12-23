package compose

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
	"github.com/Saez24/dockpit/internal/unitrun"
)

// kindCheck marks the nonces of a stack check.
const kindCheck = "compose_deploy"

const (
	dotEnvFile      = ".env"
	maskedValue     = "•••"
	minMaskedLength = 6
	maxMountinfo    = 4 << 20
)

var overrideNames = []string{"compose.override.yaml", "compose.override.yml",
	"docker-compose.override.yaml", "docker-compose.override.yml"}

var reRemoteError = regexp.MustCompile(`(?i)remote resource|git remote|oci remote|remote (git|oci)`)

// checked is what a nonce binds (spec §6). Deploying repeats the check and
// compares.
type checked struct {
	Name, Source, Revision, VarsRevision, Pull string
	Profiles                                   []string
	WaitSeconds                                int
	ModelHash, WarningsHash, InputsHash        string
	StateDigest                                string
	NeedsAck                                   []string
	// MissingNetworks and MissingVolumes may be created with this nonce.
	MissingNetworks, MissingVolumes []string
	TakeoverIDs                     []string
	// State is the deployed state the check worked from, Pins the image IDs
	// it keeps.
	State string
	Pins  map[string]string
	// Registries are those whose stored login the run gets; the set is
	// confirmed with the rest (UR-8).
	Registries []string
	// The services of a service update, see [Selection].
	Selected, Added, Stopped []string
}

// readMounts returns the mounts of the helper; an error refuses the check.
func readMounts() ([]dockeredit.MountEntry, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close() // read-only
	return dockeredit.ParseMountinfo(io.LimitReader(f, maxMountinfo))
}

// DropGrant invalidates the confirmations of an elevation grant.
func (s *Service) DropGrant(grantHash [sha256.Size]byte) { s.nonces.DropGrant(grantHash) }

// Check builds and judges the model of a stack and issues the confirmation a
// deployment needs (spec §6). actor is the elevated admin, grantHash the hash
// of the elevation token.
func (s *Service) Check(ctx context.Context, actor string, grantHash [sha256.Size]byte, name string,
	in CheckRequest, ev *AuditEvent) (CheckResult, error) {
	var none CheckResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	if err := in.normalize(); err != nil {
		return none, err
	}
	ev.Source, ev.Pull, ev.Profiles, ev.Services = in.Source, in.Pull, in.Profiles, in.Services
	a, err := s.account(actor, CodeFileUnreadable)
	if err != nil {
		return none, err
	}
	start := s.now()
	defer func() { ev.DurationMS = s.now().Sub(start).Milliseconds() }()
	release, err := s.gate.Acquire(actor, start)
	if err != nil {
		return none, &Error{Code: CodeRateLimited, RetryAfter: 2}
	}
	defer release()
	as, err := s.assess(ctx, a, name, in, ev)
	if err != nil {
		return none, err
	}
	result := as.result

	// A newer check of the same stack replaces the older confirmation.
	s.nonces.Drop(func(n *dockeredit.Plan) bool { return n.User == a.name && n.Name == name })
	nonce, expires, err := s.nonces.Issue(&dockeredit.Plan{Kind: kindCheck, User: a.name, GrantHash: grantHash,
		ContainerID: name, Name: name, Compose: as.bound}, s.now())
	if err != nil {
		return none, fail(CodeTooManyConfirmations, "", err)
	}
	result.ConfirmNonce, result.ExpiresAt = nonce, expires.UTC()
	return result, nil
}

// assess reads the file, lets Compose build the model and judges it, the part
// check and deploy share. in is normalised.
func (s *Service) assess(ctx context.Context, a account, name string, in CheckRequest,
	ev *AuditEvent) (*assessment, error) {
	var none *assessment
	p, v, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	if in.Source == SourceDeployed {
		return s.assessDeployed(ctx, a, name, p, v, in, ev)
	}
	meta, err := s.metadata(p.Dir, p.File)
	if err != nil {
		return none, err
	}
	ownerChanged := !meta.ownedBy(p.OwnerUID)

	plan := filePlan{Op: opRead, Dir: p.Dir, File: p.File}
	got, err := s.run(ctx, a, plan)
	if err != nil {
		return none, err
	}
	if got.Code == answerMissing && !isOwner(a, p) {
		return none, fail(CodeFileUnreadable, "", nil)
	}
	if err := answerError(plan, got.Code); err != nil {
		return none, err
	}
	ev.Revision = got.Revision
	if got.Revision != in.Revision {
		return none, fail(CodeRevision, "", nil)
	}

	// Compose gets the home of the owner, so that ~ means what it means on
	// their console (§5.2).
	uid, home, err := s.lookup(p.OwnerName)
	if err != nil || uid != p.OwnerUID || !validHome(home) {
		return none, fail(CodeOwnerChanged, "", errors.New("owner account not usable"))
	}
	version := s.Availability(ctx).Version
	vars := v.asMap()
	configPlan := ConfigPlan{UID: a.uid, Home: home, Dir: p.Dir, File: p.File, Name: name, Version: version,
		YAML: got.Content, Vars: vars, Profiles: in.Profiles}
	if err := configPlan.Validate(); err != nil {
		return none, fail(CodeInternal, "", err)
	}
	answer, err := s.config.Run(ctx, a.name, configPlan)
	if err != nil {
		return none, err
	}
	if err := answer.check(); err != nil {
		return none, fail(CodeInternal, "", err)
	}
	if err := configError(answer, vars); err != nil {
		return none, err
	}
	return s.evaluate(ctx, evaluation{
		actor: a, name: name, project: p, vars: v, in: in, content: got.Content,
		ownerChanged: ownerChanged, version: version, answer: answer,
	}, ev)
}

// maskValues removes stored values from output of Compose; an aid, no
// guarantee (§8).
func maskValues(out []byte, vars map[string]string) string {
	s := maskAll(strings.ToValidUTF8(string(out), ""), vars)
	// A full capture may end inside a value, which then was not found.
	if len(out) >= MaxRawOutput {
		s = strings.ToValidUTF8(s[:max(0, len(s)-maxValue)], "")
	}
	return cleanOutput(s)
}

var reANSI = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// maskAll replaces every stored value of at least [minMaskedLength] bytes.
func maskAll(s string, vars map[string]string) string {
	values := slices.Collect(maps.Values(vars))
	// The longest first, so a value inside another does not split it.
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, v := range values {
		if len(v) >= minMaskedLength {
			s = strings.ReplaceAll(s, v, maskedValue)
		}
	}
	return s
}

// cleanOutput removes escape sequences and control characters.
func cleanOutput(s string) string {
	s = reANSI.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (r < 0x20 || r >= 0x7f && r <= 0x9f || r >= 0x202a && r <= 0x202e ||
			r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, s)
	if len(s) > MaxComposeOutput {
		s = strings.ToValidUTF8(s[:MaxComposeOutput], "")
	}
	return s
}

// configError maps a refusing answer of the config worker.
func configError(a ConfigAnswer, vars map[string]string) error {
	switch a.Code {
	case ConfigOK:
		return nil
	case ConfigConflict:
		return fail(CodeConflict, "", errors.New("input files changed during the check"))
	case ConfigRejected:
		return &Error{Code: CodeInvalid, Findings: a.Findings, Output: maskValues(a.Output, vars)}
	case ConfigFailed:
		var f findings
		code := FindConfigFailed
		if reRemoteError.Match(a.Output) {
			code = FindRemoteSource
		}
		f.add(Finding{Code: code})
		for _, v := range a.Variables {
			if _, set := vars[v.Name]; v.Required && !set {
				f.add(Finding{Code: FindVariableMissing, Name: v.Name})
			}
		}
		return &Error{Code: CodeInvalid, Findings: f.list, Output: maskValues(a.Output, vars)}
	}
	return fail(CodeInternal, "", errors.New("config worker: "+a.Code))
}

// assessment is a judged model and what deploying it needs.
type assessment struct {
	result  CheckResult
	bound   *checked
	project *project
	vars    *variables
	// model is what up gets on stdin, stored what is kept if it succeeds: the
	// same model with the image references instead of pinned IDs.
	model, stored []byte
	// mask are the values hidden in the output of the job.
	mask map[string]string
	// auth are the registry logins of the run, taken once with the check.
	auth registryauth.ComposeAuth
	// envNames are the variables of secrets and configs with environment:.
	envNames []string
	// folders are the missing bind folders, parents first.
	folders  []dockeredit.StackFolderEntry
	record   deployed
	services []expectedService
	// draftAuthor is set if a foreign draft has to be acknowledged.
	draftAuthor string
	// running counts the running containers of the project by service, before
	// are its containers; both only for a service update.
	running map[string]int
	before  map[string]bool
}

// evaluation is the input of the judgement of a model.
type evaluation struct {
	actor        account
	name         string
	project      *project
	vars         *variables
	in           CheckRequest
	content      []byte
	ownerChanged bool
	version      string
	answer       ConfigAnswer
	// previous is set for the source "deployed".
	previous *previousState
}

func (s *Service) resolver(actor uint32) (*resolver, error) {
	mounts, err := s.mounts()
	if err != nil {
		return nil, fail(CodeInternal, "", err)
	}
	protected := slices.Clone(protectedRoots)
	for _, p := range []string{s.stateDir, path.Dir(s.helperSocket)} {
		if path.IsAbs(p) && p != "/" && p != "/run" && !slices.Contains(protected, p) {
			protected = append(protected, path.Clean(p))
		}
	}
	return &resolver{fs: s.fs, actor: actor, protected: protected, proc: mounts}, nil
}

// inputState is one input file as root sees it.
type inputState struct {
	InputFile
	info resolved
}

// inputs resolves every file of the model and applies the deny rules to it.
func (s *Service) inputs(r *resolver, e evaluation, f *findings) []inputState {
	files := append([]InputFile{{Path: path.Join(e.project.Dir, e.project.File), SHA256: hashHex(e.content)}},
		e.answer.Inputs...)
	var out []inputState
	seen := map[string]bool{}
	for _, file := range files {
		if seen[file.Path] {
			continue
		}
		seen[file.Path] = true
		info, code := r.resolve(file.Path)
		if code != "" {
			f.add(Finding{Code: code, Key: "inputs", Path: file.Path})
			continue
		}
		out = append(out, inputState{InputFile: file, info: info})
	}
	slices.SortFunc(out, func(a, b inputState) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func (in inputState) record() deployedInput {
	return deployedInput{Path: hashHex([]byte(in.Path)), Resolved: hashHex([]byte(in.info.path)), Content: in.SHA256}
}

// inputsHash binds the set, the resolved paths and the contents.
func inputsHash(inputs []inputState) string {
	records := make([]deployedInput, 0, len(inputs))
	for _, in := range inputs {
		records = append(records, in.record())
	}
	return hashHex([]byte(canonical(records)))
}

// places are the paths whose change changes what is read: the resolved one and
// every link on the way to it.
func (p resolved) places() []string {
	out := []string{p.path}
	for _, s := range p.chain {
		if s.isLink() {
			out = append(out, s.path)
		}
	}
	return out
}

// writers returns the containers that can write to p or a folder above it;
// strict leaves p itself out. Sources are compared as given and resolved.
func writers(r *resolver, mounts []writeMount, p string, strict bool) []string {
	var out []string
	for _, m := range mounts {
		if !path.IsAbs(m.source) {
			continue
		}
		sources := []string{path.Clean(m.source)}
		if info, code := r.resolve(m.source); code == "" {
			sources = append(sources, info.path)
		}
		if slices.ContainsFunc(sources, func(s string) bool { return within(p, s) && (!strict || p != s) }) {
			out = append(out, m.container)
		}
	}
	return out
}

func (s *Service) evaluate(ctx context.Context, e evaluation, ev *AuditEvent) (*assessment, error) {
	var none *assessment
	a, p := e.actor, e.project
	m, err := decodeModel(e.answer.Model)
	if err != nil {
		return none, fail(CodeInternal, "", err)
	}
	var f, blocking findings
	w := &warningList{}

	// Refusals of the model and of the keys in the files (K-4, K-5).
	m.rejections(&f, e.version)
	for _, k := range e.answer.Keys {
		checkKeys(&f, k.Service, k.Key)
	}
	m.strip(e.name)

	docker, err := s.readDocker(ctx, e.name, m, &f)
	if err != nil {
		return none, err
	}
	r, err := s.resolver(a.uid)
	if err != nil {
		return none, err
	}
	sockets := []string{unitrun.DefaultDockerSocket}
	if info, code := r.resolve(s.dockerSocket); code == "" {
		sockets = append(sockets, info.path, s.dockerSocket)
	}
	paths := &pathCheck{m: m, r: r, f: &f, w: w, actor: a, policy: s.policy, folders: s.folders, sockets: sockets,
		existing: docker.volumes, unreadable: map[string]bool{}, files: map[string]ModelFile{},
		secretFiles: map[string]string{}}
	for _, u := range e.answer.Unreadable {
		paths.unreadable[u] = true
	}
	for _, file := range e.answer.Files {
		paths.files[file.Path] = file
	}
	paths.secretsFiles()
	paths.services()
	for _, key := range slices.Sorted(maps.Keys(m.volumes)) {
		paths.volume(key, m.volumes[key])
	}
	paths.recheck()
	var inputs []inputState
	if e.previous == nil {
		inputs = s.inputs(r, e, &f)
	} else {
		// Of the deployed state only the secrets and configs files are read.
		inputs = paths.secretInputs()
	}
	docker.containerNames(e.name, m, &f)
	// A service update concerns part of the model only: what is pulled,
	// replaced and lost goes by it.
	part, selection := m, (*Selection)(nil)
	if e.in.Services != nil && len(f.list) == 0 {
		if selection = docker.selection(e.name, m, e.in.Services, &f); selection != nil {
			part = m.restrict(selection.all())
			ev.Services = selection.all()
		}
	}
	folders, ok := plannedFolders(a, paths)
	if !ok {
		f.add(Finding{Code: FindModelLimit, Key: "volumes"})
	}

	for i, finding := range f.list {
		if finding.Service != "" && finding.Line == 0 {
			key := finding.Key
			f.list[i].Line = e.answer.Lines["services/"+finding.Service+"/"+key]
		}
	}
	// Without a service up would fail with "no service selected". Other
	// findings come first: they can be the reason.
	if len(f.list) == 0 && len(m.services) == 0 {
		// Of the deployed state the answer names only the selected profiles.
		var available []string
		if e.previous == nil {
			available = e.answer.Profiles
		}
		noService(&f, available)
	}
	if len(f.list) > 0 {
		return none, &Error{Code: CodeInvalid, Findings: f.list}
	}
	if key := m.forbidden(); key != "" {
		return none, fail(CodeInternal, "", errors.New("model still has "+key))
	}
	encoded, err := m.encode()
	if err != nil {
		return none, fail(CodeInternal, "", err)
	}
	modelHash := hashHex(encoded)
	ev.ModelHash = modelHash

	// The logins of this run, before images are pinned. Bringing the deployed
	// state back pulls nothing (--pull never) and gets none.
	var auth registryauth.ComposeAuth
	if e.previous == nil || e.in.Pull != PullMissing {
		auth = s.composeAuth(ctx, part)
	}
	ev.Registries = auth.Registries
	if !auth.IsZero() && usesAPISocket(m, e.answer.Keys) {
		return none, fail(CodeAPISocketCredentials, "", nil)
	}

	// Warnings of the model, of Docker and of the folder.
	m.serviceWarnings(w, s.policy, s.reserved)
	own, foreign := docker.split(p.Dir, p.takeoverIDs())
	docker.resourceWarnings(e.name, m, w, own)
	gone := orphans(m, own)
	if len(gone) > 0 {
		w.add(WarnOrphaned, LevelNormal, "", "", gone, nil)
	}
	if n := e.answer.DeclaredName; n != "" && n != e.name {
		w.add(WarnNameIgnored, LevelNormal, "", "name", clipText(n), nil)
	}
	var overrides []string
	for _, n := range overrideNames {
		if _, err := os.Lstat(r.real(path.Join(p.Dir, n))); err == nil {
			overrides = append(overrides, n)
		}
	}
	if len(overrides) > 0 {
		w.add(WarnOverrideIgnored, LevelNormal, "", "", overrides, nil)
	}
	if len(e.answer.DotenvDiff) > 0 {
		w.add(WarnDotenvDiffers, LevelNormal, "", dotEnvFile, e.answer.DotenvDiff, nil)
	}
	for _, in := range inputs {
		if in.Dotenv && !in.Missing {
			w.add(WarnDotenvIncluded, LevelNormal, "", "include",
				object{"path": hashHex([]byte(in.Path)), "content": in.SHA256}, object{"path": in.info.path})
		}
	}

	// What the run may replace and lose: before the first successful deployment
	// every container (N-13), later those made in another folder (N-11), also
	// ones a takeover confirmed already: a run that failed may have left them.
	// A run with pull "always" may replace any.
	replaced := docker.project
	if e.in.Pull == PullAlways {
		if err := s.originWarnings(ctx, part, docker, w); err != nil {
			return none, err
		}
	} else if p.Deployed != nil {
		_, replaced = docker.split(p.Dir, nil)
	}
	ev.ChangedFiles = s.layerWarnings(ctx, part, replaced, w)
	// A service update keeps the stored hashes, so it asks every time.
	var secretsChanged map[string][]string
	if selection != nil {
		secretsChanged = changedSecrets(part, selection.all(), p.Deployed.Secrets,
			secretHashes(m, paths.secretFiles, e.vars.asMap()))
		for _, service := range slices.Sorted(maps.Keys(secretsChanged)) {
			w.add(WarnInputsChanged, LevelNormal, service, "", object{"names": secretsChanged[service]}, nil)
		}
	}

	// Whoever uses a replaced container by container: loses it (N-15). The run
	// recreates every service if a secret or config changed.
	recreated := selection != nil && len(secretsChanged) > 0 ||
		selection == nil && p.Deployed != nil &&
			!containsAll(p.Deployed.Secrets, secretHashes(m, paths.secretFiles, e.vars.asMap()))
	targets, err := s.replacedContainers(ctx, m, part, docker, e, p, modelHash, recreated)
	if err != nil {
		return none, err
	}
	s.referenceWarnings(ctx, part, docker, targets, w)

	// Who else can change what is deployed (N-1).
	mounts, err := s.writeMounts(ctx, docker)
	if err != nil {
		return none, err
	}
	reasons, writerNames := map[string]bool{}, []string{}
	for _, in := range inputs {
		others := in.info.others
		if in.Missing {
			others = in.info.parentOthers
		}
		if others {
			reasons[DraftOthersWritable] = true
		}
		for _, place := range in.info.places() {
			if names := writers(r, mounts, place, false); len(names) > 0 {
				reasons[DraftContainerWrites] = true
				writerNames = append(writerNames, names...)
			}
		}
	}
	for _, b := range paths.binds {
		source := b.info.path
		above := func(place string) bool { return len(writers(r, mounts, place, true)) > 0 }
		if slices.ContainsFunc(b.info.places(), above) && !b.info.parentOthers {
			w.add(WarnParentWritable, LevelNormal, b.service, "volumes", object{"source": source}, nil)
		}
		if b.readOnly {
			continue
		}
		reaches := func(place string) bool { return within(place, source) }
		guarded := inputs
		if e.previous != nil {
			// The next check of the folder reads its file.
			if info, code := r.resolve(path.Join(p.Dir, p.File)); code == "" {
				guarded = append(slices.Clone(inputs), inputState{info: info})
			}
		}
		if slices.ContainsFunc(guarded, func(in inputState) bool {
			return slices.ContainsFunc(in.info.places(), reaches)
		}) {
			w.add(WarnBindProject, LevelHigh, b.service, "volumes",
				object{"source": source, "target": b.target, "mode": mode(b.readOnly)}, nil)
			reasons[DraftBindProject] = true
		}
	}
	if !isOwner(a, p) {
		reasons[DraftNotOwner] = true
	}
	if e.ownerChanged {
		reasons[DraftOwnerChanged] = true
	}

	docker.missing(m, &blocking, e.answer.Lines)

	// A warning left out could not be acknowledged: fail closed.
	if w.truncated {
		return none, &Error{Code: CodeInvalid, Findings: []Finding{{Code: FindModelLimit}}}
	}

	// What changed since the last successful deployment (F-2, N-1).
	last := p.Deployed
	known := map[deployedWarning]bool{}
	if last != nil {
		for _, kw := range last.Warnings {
			known[kw] = true
		}
	}
	w.sort()
	needsAck := []string{}
	warnings := []Warning{}
	anyNew, unverified, changedLayer, changedInputs := false, false, false, false
	referenced := false
	for _, item := range w.list {
		isNew := !known[deployedWarning{Code: item.code, Service: item.service, Value: item.valueHash()}]
		// The origin hint has its own confirmation, asked for every time. It
		// is always shown as new, never folded away with the confirmed ones.
		// So is a writable layer: it is lost on this run.
		switch item.code {
		case WarnOriginUnverified:
			isNew, unverified = true, true
		case WarnWritableLayer:
			isNew, changedLayer = true, true
		case WarnInputsChanged:
			isNew, changedInputs = true, true
		case WarnContainerReference:
			isNew, referenced = true, true
		default:
			anyNew = anyNew || isNew
		}
		line := 0
		if item.service != "" {
			key, _, _ := strings.Cut(item.key, ".")
			line = e.answer.Lines["services/"+item.service+"/"+key]
		}
		warnings = append(warnings, Warning{Code: item.code, Level: item.level, Service: item.service, Key: item.key,
			Line: line, Value: item.shown, New: isNew, Changes: item.changes})
		ev.addWarning(item.code, item.service)
	}
	if anyNew {
		needsAck = append(needsAck, AckWarnings)
	}
	if unverified {
		needsAck = append(needsAck, AckOriginUnverified)
	}
	if changedLayer {
		needsAck = append(needsAck, AckWritableLayer)
	}
	if changedInputs {
		needsAck = append(needsAck, AckInputsChanged)
	}
	if referenced {
		needsAck = append(needsAck, AckContainerReference)
	}

	var takeoverReport *Takeover
	takeoverIDs := []string{}
	if len(foreign) > 0 {
		// A service update takes over only what it replaces.
		replacing := foreign
		if selection != nil {
			replacing = slices.DeleteFunc(slices.Clone(foreign), func(c dockeredit.StackContainer) bool {
				_, ok := part.services[c.Labels[labelService]]
				return !ok
			})
		}
		if len(replacing) > 0 {
			if takeoverReport, err = s.takeover(ctx, e.name, part, docker, foreign); err != nil {
				return none, err
			}
			for _, c := range replacing {
				takeoverIDs = append(takeoverIDs, c.ID)
			}
			needsAck = append(needsAck, AckTakeover)
		}
	}

	changed := last == nil || last.ModelHash != modelHash || last.VarsRevision != e.vars.VarsRevision ||
		len(last.Inputs) != len(inputs) || slices.ContainsFunc(inputs, func(in inputState) bool {
		return !slices.Contains(last.Inputs, in.record())
	})
	set := e.vars.asMap()
	secrets := secretHashes(m, paths.secretFiles, set)
	if e.previous != nil {
		changed = last.ModelHash != modelHash || !slices.Equal(last.Secrets, secrets)
	}
	var draft *Draft
	if len(reasons) > 0 && changed || e.ownerChanged {
		slices.Sort(writerNames)
		writerNames = slices.Compact(writerNames)
		draft = &Draft{Owner: p.OwnerName, Reasons: slices.Sorted(maps.Keys(reasons)),
			Containers: writerNames[:min(len(writerNames), maxWriterNames)]}
		needsAck = append(needsAck, AckForeignDraft)
	}

	result := CheckResult{Source: e.in.Source, Revision: e.in.Revision, VarsRevision: e.vars.VarsRevision,
		ModelHash: modelHash, Profiles: e.in.Profiles, AvailableProfiles: append([]string{}, e.answer.Profiles...),
		Pull: e.in.Pull, WaitSeconds: e.in.WaitSeconds, Variables: []CheckVariable{},
		Findings: append([]Finding{}, blocking.list...), Warnings: warnings, NeedsAck: needsAck,
		Plan: checkPlan(m, docker, paths, gone, last, set), ParentInterfaces: []string{},
		Inputs: []CheckInput{}, Binds: []CheckBind{},
		Takeover: takeoverReport, Draft: draft, Selection: selection, RegistryLogins: registryLogins(auth)}
	if selection != nil {
		result.Plan.ForceRecreate = len(secretsChanged) > 0
	}
	for _, v := range e.answer.Variables {
		_, isSet := set[v.Name]
		result.Variables = append(result.Variables, CheckVariable{v.Name, v.Required, v.HasDefault, isSet})
	}
	slices.SortFunc(result.Variables, func(x, y CheckVariable) int { return strings.Compare(x.Name, y.Name) })
	for _, in := range inputs {
		others := in.info.others
		if in.Missing {
			others = in.info.parentOthers
		}
		result.Inputs = append(result.Inputs, CheckInput{Path: in.info.path, Missing: in.Missing, WritableByOthers: others})
	}
	for _, b := range paths.binds {
		if !b.volume && len(result.Binds) < MaxBinds {
			result.Binds = append(result.Binds, CheckBind{Service: b.service, Source: b.info.path, Target: b.target,
				ReadOnly: b.readOnly, Exists: b.info.exists})
		}
	}

	if slices.ContainsFunc(blocking.list, func(f Finding) bool { return f.Code == FindNetworkMissing }) {
		result.ParentInterfaces = s.parents()
	}

	// Pinning comes last: warnings, takeover and record go by the references.
	services, names := expectedServices(part), envNames(m)
	upModel, pins := encoded, map[string]string{}
	if e.previous != nil && e.in.Pull == PullMissing {
		if pins, err = s.pin(ctx, m, e.previous.record); err != nil {
			return none, err
		}
		if upModel, err = m.encode(); err != nil {
			return none, fail(CodeInternal, "", err)
		}
		for i, svc := range result.Plan.Services {
			result.Plan.Services[i].PreviousImage = pins[svc.Name]
		}
	}

	bound := &checked{Name: e.name, Source: e.in.Source, Revision: e.in.Revision, VarsRevision: e.vars.VarsRevision,
		Pull: e.in.Pull, Profiles: e.in.Profiles, WaitSeconds: e.in.WaitSeconds, ModelHash: modelHash,
		WarningsHash: w.hash(), InputsHash: inputsHash(inputs), NeedsAck: needsAck, TakeoverIDs: takeoverIDs,
		StateDigest: stateDigest(docker, paths, mounts, inputs, r), Registries: auth.Registries}
	if selection != nil {
		bound.Selected, bound.Added, bound.Stopped = selection.Selected, selection.Added, selection.Stopped
	}
	for _, finding := range blocking.list {
		if finding.Code == FindNetworkMissing {
			bound.MissingNetworks = append(bound.MissingNetworks, finding.Name)
		} else {
			bound.MissingVolumes = append(bound.MissingVolumes, finding.Name)
		}
		ev.Findings = append(ev.Findings, finding.Code)
	}
	bound.Pins = pins
	if e.previous != nil {
		bound.State = e.previous.record.State
	}
	ev.NeedsAck, ev.Containers, ev.ForceRecreate = needsAck, takeoverIDs, result.Plan.ForceRecreate
	if takeoverReport != nil {
		ev.OriginDirs = boundDirs(takeoverReport.OriginDirs)
	}

	as := &assessment{result: result, bound: bound, project: p, vars: e.vars, model: upModel, stored: encoded,
		mask: maps.Clone(set), auth: auth, envNames: names, folders: folders, services: services,
		record: deployed{Revision: e.in.Revision, VarsRevision: e.vars.VarsRevision, ModelHash: modelHash,
			Profiles: e.in.Profiles, Inputs: []deployedInput{}, Warnings: []deployedWarning{},
			Secrets: secrets, Services: []deployedService{}, Volumes: []string{}}}
	for _, in := range inputs {
		as.record.Inputs = append(as.record.Inputs, in.record())
	}
	for _, item := range w.list {
		as.record.Warnings = append(as.record.Warnings,
			deployedWarning{Code: item.code, Service: item.service, Value: item.valueHash()})
	}
	if e.previous != nil {
		as.record.Inputs = mergeInputs(last.Inputs, as.record.Inputs)
		for _, known := range last.Warnings {
			if fileWarnings[known.Code] {
				as.record.Warnings = append(as.record.Warnings, known)
			}
		}
	}
	for _, v := range result.Plan.Volumes {
		as.record.Volumes = append(as.record.Volumes, v.Name)
	}
	if draft != nil {
		as.draftAuthor = draft.Owner
	}
	if selection != nil {
		as.keepState(e.previous, docker)
	}
	return as, nil
}

// noService reports a model without a service. There is one finding per profile
// that can be selected, named after it; a refused check has no other place for
// them.
func noService(f *findings, profiles []string) {
	for _, p := range profiles {
		f.add(Finding{Code: FindNoService, Name: p})
	}
	if len(profiles) == 0 {
		f.add(Finding{Code: FindNoService})
	}
}

// mergeInputs keeps the inputs of the deployed state: a file read again
// replaces its entry, and another entry that resolves to the same file takes
// over its content. No path is added: the secrets and configs files are inputs
// of the check of the folder already.
func mergeInputs(last, read []deployedInput) []deployedInput {
	out := slices.Clone(last)
	for _, in := range read {
		for i := range out {
			if out[i].Path == in.Path {
				out[i] = in
			} else if out[i].Resolved == in.Resolved {
				out[i].Content = in.Content
			}
		}
	}
	return out
}

// secretHashes are the hashes of everything a container gets as a secret or
// config, by content.
func secretHashes(m *model, files map[string]string, vars map[string]string) []deployedSecret {
	all := maps.Clone(files)
	for _, section := range []struct {
		key     string
		entries map[string]object
	}{{"secrets", m.secrets}, {"configs", m.confs}} {
		for name, e := range section.entries {
			if v, ok := e["environment"]; ok {
				all[section.key+"/"+name] = hashHex([]byte(vars[unescape(text(v))]))
			}
			if v, ok := e["content"]; ok {
				all[section.key+"/"+name] = hashHex([]byte(text(v)))
			}
		}
	}
	out := []deployedSecret{}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		out = append(out, deployedSecret{name, all[name]})
	}
	return out
}

func checkPlan(m *model, d *dockerState, paths *pathCheck, gone []string, last *deployed, vars map[string]string) CheckPlan {
	out := CheckPlan{Services: []PlanService{}, Networks: []PlanResource{}, Volumes: []PlanResource{},
		Folders: append([]string{}, paths.newFolders...), Orphans: gone}
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		out.Services = append(out.Services, PlanService{Name: name, Image: unescape(text(m.services[name]["image"]))})
	}
	resource := func(key string, e object, exists bool) PlanResource {
		return PlanResource{Key: key, Name: unescape(text(e["name"])), External: isTrue(e["external"]), Exists: exists,
			Driver: unescape(text(e["driver"]))}
	}
	for _, key := range slices.Sorted(maps.Keys(m.networks)) {
		n, ok := d.networks[unescape(text(m.networks[key]["name"]))]
		r := resource(key, m.networks[key], ok)
		if ok {
			r.Driver = n.Driver
		}
		out.Networks = append(out.Networks, r)
	}
	for _, key := range slices.Sorted(maps.Keys(m.volumes)) {
		v, ok := d.volumes[unescape(text(m.volumes[key]["name"]))]
		r := resource(key, m.volumes[key], ok)
		if ok {
			r.Driver = v.Driver
		}
		out.Volumes = append(out.Volumes, r)
	}
	if last != nil {
		for _, s := range secretHashes(m, paths.secretFiles, vars) {
			out.ForceRecreate = out.ForceRecreate || !slices.Contains(last.Secrets, s)
		}
	}
	return out
}

// stateDigest binds what was seen of Docker and the paths.
func stateDigest(d *dockerState, paths *pathCheck, mounts []writeMount, inputs []inputState, r *resolver) string {
	var containers, state []string
	for _, c := range d.project {
		containers = append(containers, c.ID)
	}
	for name, n := range d.networks {
		state = append(state, canonical([]any{"network", name, n.ID}))
	}
	for name, v := range d.volumes {
		state = append(state, canonical([]any{"volume", name, v.Driver, v.Options, v.CreatedAt}))
	}
	for _, b := range paths.binds {
		state = append(state, canonical([]any{"path", b.written, b.info.path, b.info.exists}))
	}
	for _, in := range inputs {
		for _, place := range in.info.places() {
			for _, name := range writers(r, mounts, place, false) {
				state = append(state, canonical([]any{"writer", place, name}))
			}
		}
	}
	slices.Sort(containers)
	slices.Sort(state)
	return hashHex([]byte(canonical([]any{containers, state})))
}
