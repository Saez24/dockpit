package stackspec

import (
	"context"
	"log/slog"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

var (
	serviceName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,27}$`)
)

// Stack is the project configuration without engine state or system labels.
// It is the planner's input type, see [dockeredit.StackDefinition].
type Stack = dockeredit.StackDefinition

// Service is the translated container configuration and its dependency rules.
// The generated service alias is added by the planner only for
// project-owned networks. Explicit aliases are already in Spec.
type Service = dockeredit.StackService

// ValidName reports whether a project name can be used for a Dockpit stack.
func ValidName(name string) bool {
	return dockeredit.ValidStackName(name)
}

// Parse translates one stack file in the context of its requested name.
// A nil stack indicates at least one blocking finding.
func Parse(raw []byte, name string) (*Stack, []Finding) {
	parseStack, release, ok := (Gate{}).Acquire(context.Background())
	if !ok {
		return nil, []Finding{{Code: "rate_limited"}}
	}
	defer release()
	return parseStack(raw, name)
}

// parseSlots is process-wide so standalone Parse and all helper operations
// share the same two-slot limit.
var parseSlots = make(chan struct{}, 2)

// Gate provides access to the process-wide parse slots and an optional logger.
// Its zero value is ready to use and permits concurrent calls to Acquire.
type Gate struct {
	log *slog.Logger
}

// NewGate creates the helper-wide parse gate.
func NewGate(log *slog.Logger) *Gate {
	return &Gate{log: log}
}

// Acquire waits up to two seconds for a slot and returns a parser tied to it.
// Call release once after using the parser and completing the guarded work.
// A caller that cannot acquire a slot must leave confirmation nonces intact.
func (g Gate) Acquire(ctx context.Context) (parseStack func([]byte, string) (*Stack, []Finding), release func(), ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return nil, nil, false
	}
	select {
	case <-ctx.Done():
		return nil, nil, false
	case parseSlots <- struct{}{}:
		return func(raw []byte, name string) (*Stack, []Finding) {
			return parse(raw, name, g.log, decodeDocument)
		}, func() { <-parseSlots }, true
	}
}

// Definition parses a draft for validate and preview under a parse slot.
// It satisfies [dockeredit.StackParser].
func (g Gate) Definition(ctx context.Context, raw []byte, name string) (*Stack, []Finding, bool) {
	parse, release, ok := g.Acquire(ctx)
	if !ok {
		return nil, nil, false
	}
	defer release()
	stack, findings := parse(raw, name)
	return stack, findings, true
}

// Findings returns only the bounded diagnostics for the draft save path.
func (g Gate) Findings(ctx context.Context, raw []byte, name string) ([]Finding, bool) {
	parse, release, ok := g.Acquire(ctx)
	if !ok {
		return nil, false
	}
	defer release()
	_, findings := parse(raw, name)
	return findings, true
}

// parse guards the isolated decoder, including any unexpected library panic.
func parse(raw []byte, name string, log *slog.Logger, decode func([]byte) (*yaml.Node, Finding)) (stack *Stack, findings []Finding) {
	defer func() {
		if recover() != nil {
			if log != nil {
				log.Error("stack parser panic", "stacktrace", string(debug.Stack()))
			}
			stack, findings = nil, []Finding{{Code: "yaml_syntax", Structural: true}}
		}
	}()
	p, root := readTree(raw, decode)
	if p.failed {
		return nil, p.findings
	}
	stack = p.stack(location{Node: root}, name)
	if p.failed {
		stack = nil
	}
	return stack, p.findings
}

// readTree applies the structural checks and resolves YAML fragments before
// either the normal parser or the import preparation interprets the schema.
func readTree(raw []byte, decode func([]byte) (*yaml.Node, Finding)) (*parser, *yaml.Node) {
	p := &parser{}
	for _, check := range []func([]byte) Finding{inputFinding, flowFinding} {
		if f := check(raw); f.Code != "" {
			f.Structural = true
			p.findings, p.failed = []Finding{f}, true
			return p, nil
		}
	}
	root, f := decode(raw)
	if f.Code != "" {
		f.Structural = true
		p.findings, p.failed = []Finding{f}, true
		return p, nil
	}
	p.walk(root, tagStarts(raw), true)
	if p.failed {
		return p, nil
	}
	root = p.expandFragments(root)
	if !p.failed {
		p.walk(root, nil, false)
	}
	return p, root
}

func (p *parser) stack(root location, name string) *Stack {
	s := &Stack{
		Name: name, Services: map[string]Service{},
		Networks: map[string]Network{}, Volumes: map[string]Volume{},
	}
	if !ValidName(name) {
		p.add("invalid_value", root)
		return nil
	}
	var services location
	p.object(root, func(key string, n location) bool {
		switch key {
		case "name":
			if name != p.text(n) {
				p.add("project_name_mismatch", n)
			}
		case "version":
			p.text(n)
			p.add("version_obsolete", n)
		case "networks":
			p.networks(n, s)
		case "volumes":
			p.volumes(n, s)
		case "services":
			services = n
		default:
			return extensionKey(key)
		}
		return true
	})
	if services.Node == nil {
		p.add("required_missing", location{root.Node, "services", ""})
		return nil
	}
	p.services(services, s)
	for _, service := range s.Services {
		s.Unresolved = s.Unresolved || len(service.EnvFiles) != 0 || len(service.RelativeBinds) != 0
	}
	return s
}

// Each fixed-schema object supplies an allowlist. Only known unsupported
// Compose keywords are disclosed on the negative path.
var unsupportedKeys = strings.Fields(`include secrets configs models build extends links
	external_links volumes_from pid ipc uts userns_mode cgroup cgroup_parent sysctls runtime isolation
	oom_kill_disable oom_score_adj device_cgroup_rules gpus storage_opt annotations platform scale expose
	domainname mac_address blkio_config mem_swappiness label_file attach develop provider use_api_socket
	post_start pre_stop pre_start credential_spec driver_opts attachable aux_addresses options mode
	name app_protocol devices placement nocopy subpath volume`)

func (p *parser) object(n location, field func(string, location) bool) {
	p.mapping(n, func(k, v location, i int) {
		if field(k.Value, v) {
			return
		}
		if !containsUnsupportedKey(k.Value) {
			k.path = appendSegment(n.path, "[#"+strconv.Itoa(i)+"]")
		}
		p.add("key_unsupported", k)
	})
}

func containsUnsupportedKey(key string) bool {
	for _, unsupported := range unsupportedKeys {
		if key == unsupported {
			return true
		}
	}
	return false
}

func (p *parser) mapping(n location, entry func(k, v location, i int)) {
	if n.Kind != yaml.MappingNode {
		p.add("type_invalid", n)
		return
	}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		path := mapPath(n.path, k.Value, i/2)
		entry(location{k, path, n.service}, location{v, path, n.service}, i/2)
	}
}

func (p *parser) sequence(n location) []location {
	if n.Kind != yaml.SequenceNode {
		p.add("type_invalid", n)
		return nil
	}
	result := make([]location, len(n.Content))
	for i, item := range n.Content {
		result[i] = location{item, listPath(n.path, i), n.service}
	}
	return result
}

func (p *parser) text(n location) string {
	if n.Kind == yaml.ScalarNode {
		switch n.ShortTag() {
		case "!!str", "!!int", "!!float", "!!bool":
			return n.Value
		}
	}
	p.add("type_invalid", n)
	return ""
}

func (p *parser) bool(n location) bool {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!bool" {
		switch n.Value {
		case "true":
			return true
		case "false":
			return false
		}
	}
	p.add("type_invalid", n)
	return false
}

func (p *parser) strings(n location) []string {
	items := p.sequence(n)
	values := make([]string, len(items))
	for i, it := range items {
		values[i] = p.text(it)
	}
	return values
}

func (p *parser) stringOrList(n location) []string {
	if n.Kind == yaml.SequenceNode {
		return p.strings(n)
	}
	return []string{p.text(n)}
}
