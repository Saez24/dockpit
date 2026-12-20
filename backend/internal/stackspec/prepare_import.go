package stackspec

import (
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

func liveBindSource(in *dockeredit.Inspect, target string, readOnly bool) string {
	if in == nil || !path.IsAbs(target) {
		return ""
	}
	var source string
	for _, mount := range in.Mounts {
		if mount.Destination != target {
			continue
		}
		if source != "" || mount.Type != "bind" || !path.IsAbs(mount.Source) ||
			!validContextPath(mount.Source) || mount.RW == readOnly {
			return ""
		}
		source = mount.Source
	}
	return source
}

func (p *preparation) envFileEntries(n location) []location {
	if p.live != nil && n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str" {
		return []location{n}
	}
	return p.sequence(n)
}

// readLiveEnv uses Docker's effective environment. Docker inspect does not
// expose which env file supplied each value.
func (p *preparation) readLiveEnv(items []location, values map[string]string) {
	in := p.live[items[0].service]
	for _, item := range items {
		if !p.validLiveEnvReference(item) {
			p.add("invalid_value", item)
		} else if in == nil {
			p.add("required_missing", item)
		}
	}
	if p.failed {
		return
	}
	for _, entry := range in.Config.Env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !envPattern.MatchString(name) {
			p.add("invalid_value", items[0])
			return
		}
		if _, duplicate := values[name]; duplicate {
			p.add("env_duplicate", items[0])
			return
		}
		values[name] = value
		if len(values) > maxPreparedEnvEntries {
			p.add("too_many", items[0])
			return
		}
	}
}

func (p *preparation) validLiveEnvReference(n location) bool {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str" {
		return validContextPath(n.Value)
	}
	var file, format string
	p.object(n, func(key string, at location) bool {
		switch key {
		case "path":
			file = p.text(at)
		case "format":
			format = p.text(at)
		case "required":
			p.bool(at)
		default:
			return false
		}
		return true
	})
	return validContextPath(file) && (format == "" || format == "raw")
}

const composeWorkingDirLabel = "com.docker.compose.project.working_dir"

// importProjectDirectory returns the Compose project directory all snapshots
// agree on, or "" when the label is missing, differs, or is not a clean
// absolute path. It never guesses.
func importProjectDirectory(live map[string]*dockeredit.Inspect) string {
	dir := ""
	for _, in := range live {
		if in == nil {
			return ""
		}
		v, ok := in.Config.Labels[composeWorkingDirLabel]
		if !ok || (dir != "" && v != dir) {
			return ""
		}
		dir = v
	}
	if dir == "/" || !path.IsAbs(dir) || path.Clean(dir) != dir || !validContextPath(dir) {
		return ""
	}
	return dir
}

// envFileReference decodes one env_file entry: the string form or the long
// form with path, format and required.
func (p *parser) envFileReference(n location) (file, format string, required bool) {
	required = true
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str" {
		return n.Value, "", true
	}
	p.object(n, func(key string, at location) bool {
		switch key {
		case "path":
			file = p.text(at)
		case "format":
			format = p.text(at)
		case "required":
			required = p.bool(at)
		default:
			return false
		}
		return true
	})
	return file, format, required
}

// readHostEnvFiles resolves env files of a service without a live container
// against the project directory. Only the explicit raw format is accepted: the
// default Compose dotenv syntax (quotes, interpolation) is not reproduced.
func (p *preparation) readHostEnvFiles(items []location, values map[string]string) {
	for _, item := range items {
		file, format, required := p.envFileReference(item)
		if p.failed {
			return
		}
		if !validContextPath(file) {
			p.add("invalid_value", item)
			return
		}
		// An absolute path is taken only as written: cleaning it would read
		// another name than the one in the file (SF-20).
		if path.IsAbs(file) && path.Clean(file) != file {
			p.add("invalid_value", item)
			return
		}
		if p.directory == "" {
			p.add("required_missing", item)
			return
		}
		if format != "raw" {
			p.add("invalid_value", item)
			return
		}
		rel, err := projectRelative(p.directory, file)
		if err != nil {
			p.add("invalid_value", item)
			return
		}
		result, ok := p.hostEnvFile(rel, item)
		if !ok {
			return
		}
		if result.missing {
			if required {
				p.add("required_missing", item)
				return
			}
			continue
		}
		if result.code != "" {
			p.add(result.code, item)
			return
		}
		for key, value := range result.values {
			values[key] = value
		}
		p.addEnvRead(item.service, result)
	}
}

// projectRelative returns the clean path of file relative to dir, the only
// form the reader takes. For a clean absolute file, joining dir and the result
// gives file again, so absolute and relative references pass the very same
// checks of the reader (inside dir or an approved root, deny list, descriptor).
func projectRelative(dir, file string) (string, error) {
	if !path.IsAbs(file) {
		return path.Clean(file), nil
	}
	return filepath.Rel(dir, file)
}

// addEnvRead lists a file read for service once.
func (p *preparation) addEnvRead(service string, result rawEnvResult) {
	entry := dockeredit.StackEnvFile{Service: service, Name: result.name, Source: result.source}
	if !slices.Contains(p.envRead, entry) {
		p.envRead = append(p.envRead, entry)
	}
}

// hostEnvFile reads and parses a project-relative file once per import within the file and
// byte budgets. ok is false when a finding was recorded.
func (p *preparation) hostEnvFile(file string, at location) (rawEnvResult, bool) {
	if result, done := p.parsedFiles[file]; done {
		return result, true
	}
	if p.readEnv == nil {
		p.add("required_missing", at)
		return rawEnvResult{}, false
	}
	if p.hostFiles >= maxEnvFiles {
		p.add("too_many", at)
		return rawEnvResult{}, false
	}
	if p.hostCtx.Err() != nil {
		p.add("rate_limited", at)
		return rawEnvResult{}, false
	}
	p.hostFiles++
	envFile, err := p.readEnv(p.hostCtx, p.directory, file)
	contents := envFile.Contents
	result := rawEnvResult{values: make(map[string]string)}
	switch {
	case errors.Is(err, dockeredit.ErrHostEnvBusy):
		p.add("rate_limited", at)
		return rawEnvResult{}, false
	case errors.Is(err, dockeredit.ErrHostEnvMissing):
		result.missing = true
	case errors.Is(err, dockeredit.ErrHostEnvOutside):
		p.add("env_file_outside_project", at)
		return rawEnvResult{}, false
	case err != nil:
		// Reader errors can carry paths; only the generic code leaves here.
		p.add("invalid_value", at)
		return rawEnvResult{}, false
	case len(contents) > MaxBytes-p.hostBytes:
		p.add("yaml_too_large", at)
		return rawEnvResult{}, false
	default:
		p.hostBytes += len(contents)
		result.name, result.source = envFile.Name, envSource(envFile)
		result.code = dockeredit.ParseRawEnv(contents, result.values)
	}
	p.parsedFiles[file] = result
	return result, true
}

func envSource(f dockeredit.HostEnvFile) string {
	switch {
	case f.FolderID != "":
		return dockeredit.StackEnvUI
	case f.Secret:
		return dockeredit.StackEnvPolicy
	}
	return dockeredit.StackEnvProject
}
