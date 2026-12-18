package stackspec

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

// Prepare resolves a Compose draft using a server project directory and
// caller-supplied raw env file contents indexed by the exact Compose path.
// It touches neither the host filesystem nor any process environment.
func Prepare(raw []byte, name, projectDirectory string, envFiles map[string]string) (out []byte, findings []Finding) {

	if projectDirectory != "" && (!path.IsAbs(projectDirectory) || !validContextPath(projectDirectory)) {
		return nil, []Finding{{Code: "invalid_value", Path: "projectDirectory"}}
	}
	if len(envFiles) > maxEnvFiles {
		return nil, []Finding{{Code: "too_many", Path: "envFiles"}}
	}
	var contextBytes int
	for file, contents := range envFiles {
		if !validContextPath(file) {
			return nil, []Finding{{Code: "invalid_value", Path: "envFiles"}}
		}
		if len(contents) > MaxBytes-contextBytes {
			return nil, []Finding{{Code: "yaml_too_large", Path: "envFiles"}}
		}
		contextBytes += len(contents)
	}

	out, _, findings = prepare(context.Background(), raw, name, projectDirectory, envFiles, nil, nil)
	return out, findings
}

// PrepareImported resolves Compose references from verified Docker snapshots.
// Services without a snapshot are resolved against the project directory the
// snapshots agree on (Compose label working_dir; never client input): relative
// bind sources are joined to it and env files are read through readEnv, which
// decides which targets are acceptable (others are env_file_outside_project).
// An env_file path is relative to that directory or absolute and clean. The
// files read are returned per service, only together with a result. A missing,
// relative or inconsistent label (or a nil readEnv for env files) leaves such
// services unresolved.
// This package never touches the file system itself; readEnv is the only
// access, and neither its paths nor its contents appear in findings.
func PrepareImported(ctx context.Context, raw []byte, name string, live map[string]*dockeredit.Inspect, readEnv dockeredit.ProjectEnvReader) ([]byte, []dockeredit.StackEnvFile, []Finding) {
	return prepare(ctx, raw, name, importProjectDirectory(live), nil, live, readEnv)
}

func prepare(ctx context.Context, raw []byte, name, projectDirectory string, envFiles map[string]string, live map[string]*dockeredit.Inspect, readEnv dockeredit.ProjectEnvReader) (out []byte, read []dockeredit.StackEnvFile, findings []Finding) {
	_, release, ok := (Gate{}).Acquire(ctx)
	if !ok {
		return nil, nil, []Finding{{Code: "rate_limited"}}
	}
	defer release()
	defer func() {
		if recover() != nil {
			out, read, findings = nil, nil, []Finding{{Code: "yaml_syntax", Structural: true}}
		}
	}()

	// All host reads of one import share a hard budget (E2).
	hostCtx, cancel := context.WithTimeout(ctx, hostEnvImportBudget)
	defer cancel()

	p, root := readTree(raw, decodeDocument)
	if p.failed {
		return nil, nil, p.findings
	}
	services := findEntry(root, "services")
	prep := preparation{
		parser: p, directory: projectDirectory, files: envFiles, live: live, hostCtx: hostCtx, readEnv: readEnv,
		parsedFiles: make(map[string]rawEnvResult),
	}
	if services != nil && services.Kind == yaml.MappingNode && len(services.Content)/2 <= maxServices {
		p.mapping(location{Node: services, path: "services"}, func(k, v location, _ int) {
			if serviceName.MatchString(k.Value) {
				v.service = k.Value
				prep.service(v)
			}
		})
	}
	if !p.failed {
		p.stack(location{Node: root}, name)
	}
	if ctx.Err() != nil {
		return nil, nil, []Finding{{Code: "rate_limited"}}
	}
	if p.failed {
		return nil, nil, p.findings
	}
	if !prep.changed {
		return raw, prep.envRead, nil
	}

	// Escape normalized values for their next trip through the parser.
	escapeDocument(root)
	out, err := yaml.Marshal(root)
	if err != nil {
		return nil, nil, []Finding{{Code: "yaml_syntax", Structural: true}}
	}
	if f := inputFinding(out); f.Code != "" {
		f.Structural = true
		return nil, nil, []Finding{f}
	}
	return out, prep.envRead, nil
}

const (
	// hostEnvImportBudget bounds all env file reads of one import.
	hostEnvImportBudget   = 5 * time.Second
	maxEnvFiles           = 32
	maxPreparedEnvEntries = 256
)

type rawEnvResult struct {
	values  map[string]string
	code    string
	missing bool
	// name and source describe the file for the import preview.
	name, source string
}

type preparation struct {
	*parser
	directory   string
	files       map[string]string
	live        map[string]*dockeredit.Inspect
	parsedFiles map[string]rawEnvResult
	addedBytes  int
	changed     bool

	// Host env files of services without a live container (import only).
	hostCtx   context.Context
	readEnv   dockeredit.ProjectEnvReader
	hostFiles int
	hostBytes int
	envRead   []dockeredit.StackEnvFile
}

func (p *preparation) service(n location) {
	if n.Kind != yaml.MappingNode {
		return
	}
	// Collect the fields first so declaration order cannot change precedence.
	volumes := findEntry(n.Node, "volumes")
	if volumes != nil && volumes.Kind == yaml.SequenceNode {
		for _, at := range p.sequence(location{volumes, n.path + ".volumes", n.service}) {
			p.bind(at)
		}
	}
	envFile := findEntry(n.Node, "env_file")
	if envFile == nil {
		return
	}
	p.environment(n, location{envFile, n.path + ".env_file", n.service})
}

func (p *preparation) bind(n location) {
	var source *yaml.Node
	if n.Kind == yaml.MappingNode {
		mountType := findEntry(n.Node, "type")
		if mountType == nil || mountType.Value != "bind" {
			return
		}
		source = findEntry(n.Node, "source")
	} else if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str" {
		src, rest, ok := strings.Cut(n.Value, ":")
		if ok {
			switch {
			case src == "." || src == ".." || strings.HasPrefix(src, "./") || strings.HasPrefix(src, "../"):
				target, mode, _ := strings.Cut(rest, ":")
				if fixed, ok := p.bindSource(src, target, mode == "ro", n); ok {
					n.Value = fixed + ":" + rest
				}
			}
		}
		return
	}
	if source != nil && source.Kind == yaml.ScalarNode && source.ShortTag() == "!!str" && !path.IsAbs(source.Value) {
		target := findEntry(n.Node, "target")
		readOnly := findEntry(n.Node, "read_only")
		if target != nil {
			if fixed, ok := p.bindSource(source.Value, target.Value, readOnly != nil && readOnly.Value == "true", location{source, n.path + ".source", n.service}); ok {
				source.Value = fixed
			}
		}
	}
}

func (p *preparation) bindSource(source, target string, readOnly bool, n location) (string, bool) {
	var resolved string
	if validContextPath(source) && !strings.HasPrefix(source, "~") {
		if in := p.live[n.service]; in != nil {
			resolved = liveBindSource(in, target, readOnly)
		} else if p.directory != "" {
			resolved = path.Join(p.directory, source)
		}
	}
	if resolved == "" {
		p.add("bind_relative", n)
		return "", false
	}
	if !p.addBytes(len(resolved), n) {
		return "", false
	}
	p.changed = true
	return resolved, true
}

func (p *preparation) environment(service, n location) {
	items := p.envFileEntries(n)
	if len(items) > maxEnvFiles {
		p.add("too_many", n)
		return
	}
	values := make(map[string]string)
	if p.live == nil {
		for _, item := range items {
			p.readEnvFile(item, values)
		}
	} else if len(items) != 0 {
		if p.live[service.service] != nil {
			p.readLiveEnv(items, values)
		} else {
			p.readHostEnvFiles(items, values)
		}
	}
	if explicit := findEntry(service.Node, "environment"); explicit != nil {
		for _, item := range p.pairs(location{explicit, service.path + ".environment", service.service}, "env") {
			values[item.key] = item.value
		}
	}
	if p.failed {
		return
	}
	if len(values) > maxPreparedEnvEntries {
		p.add("too_many", n)
		return
	}
	keys := make([]string, 0, len(values))
	for k, v := range values {
		if !p.addBytes(len(k)+len(v), n) {
			return
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	merged := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: n.Line, Column: n.Column}
	for _, k := range keys {
		merged.Content = append(merged.Content, preparedString(k, n), preparedString(values[k], n))
	}
	content := service.Content[:0]
	for i := 0; i < len(service.Content); i += 2 {
		key := service.Content[i]
		switch key.Value {
		case "env_file":
			content = append(content, preparedString("environment", n), merged)
		case "environment":
		default:
			content = append(content, key, service.Content[i+1])
		}
	}
	service.Content = content
	p.changed = true
}

func (p *preparation) readEnvFile(n location, values map[string]string) {
	var file, format string
	required := true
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
	if !validContextPath(file) || format != "raw" {
		p.add("invalid_value", n)
		return
	}
	contents, exists := p.files[file]
	if !exists {
		if required {
			p.add("required_missing", n)
		}
		return
	}
	result, parsed := p.parsedFiles[file]
	if !parsed {
		result.values = make(map[string]string)
		result.code = parseRawEnv(contents, result.values)
		p.parsedFiles[file] = result
	}
	if result.code != "" {
		p.add(result.code, n)
		return
	}
	for key, value := range result.values {
		values[key] = value
	}
}

func (p *preparation) addBytes(count int, at location) bool {
	p.addedBytes += count
	if p.addedBytes > MaxBytes {
		p.add("yaml_too_large", at)
		return false
	}
	return true
}

func parseRawEnv(raw string, values map[string]string) string {
	if !utf8.ValidString(raw) {
		return "invalid_value"
	}
	raw = strings.TrimPrefix(raw, "\ufeff")
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		line = strings.TrimLeftFunc(line, unicode.IsSpace)
		if line == "" || line[0] == '#' {
			continue
		}
		key, value, hasValue := strings.Cut(line, "=")
		if !envPattern.MatchString(key) {
			return "invalid_value"
		}
		if !hasValue {
			return "env_passthrough_unsupported"
		}
		values[key] = value
		if len(values) > maxPreparedEnvEntries {
			return "too_many"
		}
	}
	return ""
}

func validContextPath(value string) bool {
	return value != "" && len(value) <= 4096 && utf8.ValidString(value) &&
		!strings.ContainsAny(value, "\\:") &&
		!strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func findEntry(n *yaml.Node, key string) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func preparedString(value string, at location) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle, Line: at.Line, Column: at.Column}
}

func escapeDocument(n *yaml.Node) {
	switch n.Kind {
	case yaml.ScalarNode:
		n.Value = strings.ReplaceAll(n.Value, "$", "$$")
	case yaml.MappingNode, yaml.SequenceNode:
		n.Style &^= yaml.FlowStyle
		for _, child := range n.Content {
			escapeDocument(child)
		}
	}
}
