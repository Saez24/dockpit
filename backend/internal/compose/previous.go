package compose

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The source "deployed" of a check (spec §8): the model, the values and the
// image IDs of the last successful deployment, never the files of the folder.
// With the pull policy "missing" it brings that state back (E-6), with
// "always" it updates the images (F-5).

// previousState is the stored state of a project.
type previousState struct {
	record *deployed
	model  []byte
	env    map[string]string
}

// previous reads the deployed state the project file names.
func (s *Service) previous(p *project) (*previousState, error) {
	d := p.Deployed
	if d == nil || d.State == "" {
		return nil, fail(CodePreviousUnavailable, "", nil)
	}
	broken := func(err error) (*previousState, error) {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fail(CodePreviousUnavailable, "", err)
		}
		return nil, fail(CodeStorage, "", err)
	}
	modelFile, envFile := deployedFiles(d.State)
	model, err := s.store.bytes(p.Name, modelFile, MaxModel)
	if err != nil {
		return broken(err)
	}
	if hashHex(model) != d.ModelHash {
		return broken(errors.New("deployed model does not match its record"))
	}
	raw, err := s.store.bytes(p.Name, envFile, maxVarsFile)
	if err != nil {
		return broken(err)
	}
	env, err := decodeEnv(raw)
	if err != nil {
		return broken(err)
	}
	return &previousState{record: d, model: model, env: env}, nil
}

// variables are the stored values as the check works with them.
func (p *previousState) variables() *variables {
	v := &variables{VarsRevision: p.record.VarsRevision, Vars: []variable{}}
	for _, k := range slices.Sorted(maps.Keys(p.env)) {
		v.Vars = append(v.Vars, variable{K: k, V: p.env[k]})
	}
	return v
}

// accessPaths are the files and bind sources a model hands to containers, what
// the worker checks as the admin.
func accessPaths(m *model) *AccessPlan {
	var files, binds []string
	for _, entries := range []map[string]object{m.secrets, m.confs} {
		for _, e := range entries {
			if f := unescape(text(e["file"])); path.IsAbs(f) {
				files = append(files, f)
			}
		}
	}
	for _, s := range m.services {
		for _, v := range list(s["volumes"]) {
			if mount := obj(v); text(mount["type"]) == "bind" {
				if f := unescape(text(mount["source"])); path.IsAbs(f) {
					binds = append(binds, f)
				}
			}
		}
	}
	for _, v := range m.volumes {
		if device := modelOptions(v)["device"]; path.IsAbs(device) {
			binds = append(binds, device)
		}
	}
	slices.Sort(files)
	slices.Sort(binds)
	return &AccessPlan{Files: slices.Compact(files), Binds: slices.Compact(binds)}
}

// mayUseState refuses an admin who may not run what was deployed: they must
// still be able to read the file (§3.3); if it is gone or unusable, only the
// owner acts.
func (s *Service) mayUseState(ctx context.Context, a account, p *project) error {
	plan := filePlan{Op: opRead, Dir: p.Dir, File: p.File}
	got, err := s.run(ctx, a, plan)
	if err != nil {
		return err
	}
	switch {
	case got.Code == answerOK:
	case isOwner(a, p) && (got.Code == answerMissing || got.Code == answerInvalid):
	case got.Code == answerMissing:
		return fail(CodeFileUnreadable, "", nil)
	default:
		return answerError(plan, got.Code)
	}
	return nil
}

// assessDeployed judges the deployed state like a model of the folder, without
// reading a file into it and without Compose.
func (s *Service) assessDeployed(ctx context.Context, a account, name string, p *project, current *variables,
	in CheckRequest, ev *AuditEvent) (*assessment, error) {
	var none *assessment
	prev, err := s.previous(p)
	if err != nil {
		return none, err
	}
	meta, err := s.metadata(p.Dir, p.File)
	if err != nil {
		return none, err
	}
	if err := s.mayUseState(ctx, a, p); err != nil {
		return none, err
	}

	in.Revision, in.Profiles = prev.record.Revision, append([]string{}, prev.record.Profiles...)
	ev.Revision, ev.Profiles = in.Revision, in.Profiles
	m, err := decodeModel(prev.model)
	if err != nil {
		return none, fail(CodeStorage, "", err)
	}
	access := accessPaths(m)
	if len(access.Files) > MaxAccessFiles || len(access.Binds) > MaxBinds {
		return none, &Error{Code: CodeInvalid, Findings: []Finding{{Code: FindModelLimit}}}
	}
	version := s.Availability(ctx).Version
	configPlan := ConfigPlan{UID: a.uid, Home: a.home, Dir: p.Dir, File: p.File, Name: name, Version: version,
		Profiles: in.Profiles, Access: access}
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
	if err := configError(answer, prev.env); err != nil {
		return none, err
	}
	// The model is the helper's own; of the worker only what it saw of the
	// files counts.
	seen := ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(prev.model), Profiles: in.Profiles,
		Files: answer.Files, Unreadable: answer.Unreadable}
	as, err := s.evaluate(ctx, evaluation{
		actor: a, name: name, project: p, vars: prev.variables(), in: in, previous: prev,
		ownerChanged: !meta.ownedBy(p.OwnerUID), version: version, answer: seen,
	}, ev)
	if err != nil {
		return none, err
	}
	// Output of the job also hides what is stored by now.
	for _, v := range current.Vars {
		as.mask["current "+v.K] = v.V
	}
	return as, nil
}

// fileWarnings are the warnings only reading the files can find. Deploying the
// stored model keeps them as confirmed.
var fileWarnings = set(WarnNameIgnored, WarnDotenvDiffers, WarnDotenvIncluded)

// pin keeps the images of the deployed state: where the reference of a service
// means another image by now, the model gets the stored ID (§8). It returns
// the pinned ID per service.
func (s *Service) pin(ctx context.Context, m *model, last *deployed) (map[string]string, error) {
	gone := func(service string) error {
		return fail(CodePreviousUnavailable, "", errors.New("no image for service "+clipText(service)))
	}
	pins := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		service := m.services[name]
		if replicas(service) == 0 {
			continue
		}
		ref := unescape(text(service["image"]))
		i := slices.IndexFunc(last.Services, func(d deployedService) bool { return d.Name == name })
		if i < 0 {
			return nil, gone(name)
		}
		record := last.Services[i]
		if record.Ref != hashHex([]byte(ref)) {
			return nil, fail(CodeStorage, "", errors.New("deployed record does not match its model"))
		}
		now, err := s.imageID(ctx, ref)
		if err != nil {
			return nil, err
		}
		switch {
		case now != "" && now == record.ImageID:
			continue
		case !isImageID(record.ImageID):
			return nil, gone(name)
		}
		kept, err := s.imageID(ctx, record.ImageID)
		if err != nil {
			return nil, err
		}
		if kept != record.ImageID {
			return nil, gone(name)
		}
		service["image"], pins[name] = record.ImageID, record.ImageID
	}
	return pins, nil
}

func isImageID(s string) bool { return strings.HasPrefix(s, "sha256:") && dockeredit.ValidImageRef(s) }

// imageID returns the ID ref means now, "" if there is no such image.
func (s *Service) imageID(ctx context.Context, ref string) (string, error) {
	if !dockeredit.ValidImageRef(ref) {
		return "", nil
	}
	raw, err := s.engine.ImageInspect(ctx, ref)
	if errors.Is(err, dockeredit.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", dockerError(err)
	}
	var v struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(raw, &v) != nil || !isImageID(v.ID) {
		return "", dockerError(errors.New("image inspect not readable"))
	}
	return v.ID, nil
}
