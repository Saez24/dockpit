package stackspec

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

// MaxBytes bounds a stack file before YAML decoding.
const MaxBytes = 256 << 10

const (
	maxDepth    = 32
	maxNodes    = 20_000
	maxEntries  = 1024
	maxFindings = 200
)

// Finding is the shared stack diagnostic with source coordinates.
type Finding = dockeredit.StackFinding

type parser struct {
	findings []Finding
	failed   bool
}

// location describes a node without copying arbitrary user text into findings.
type location struct {
	*yaml.Node
	path    string
	service string
}

func (p *parser) add(code string, at location) {
	p.record(code, at, 0)
}

func (p *parser) record(code string, at location, relatedLine int) {
	f := Finding{Code: code, Path: at.path, Service: at.service, RelatedLine: relatedLine}
	if at.Node != nil {
		f.Line, f.Column = at.Line, at.Column
	}
	p.failed = p.failed || !f.Advisory()
	switch len(p.findings) {
	case maxFindings:
		p.findings = append(p.findings, Finding{Code: "findings_truncated"})
	default:
		if len(p.findings) < maxFindings {
			p.findings = append(p.findings, f)
		}
	}
}

// inputFinding enforces byte and character limits independently of YAML syntax.
func inputFinding(raw []byte) Finding {
	if len(raw) > MaxBytes {
		return Finding{Code: "yaml_too_large"}
	}
	line, column, width := 1, 1, 0
	for len(raw) > 0 {
		r, n := utf8.DecodeRune(raw)
		switch {
		case r == utf8.RuneError && n == 1,
			r == '\r' && (len(raw) < 2 || raw[1] != '\n'),
			r < ' ' && r != '\t' && r != '\r' && r != '\n',
			r >= 0x7f && r <= 0x9f, r == 0xfeff,
			r >= 0x200b && r <= 0x200f, r >= 0x2028 && r <= 0x202e,
			r >= 0x2060 && r <= 0x2064, r >= 0x2066 && r <= 0x2069:
			return Finding{Code: "yaml_encoding", Line: line, Column: column}
		case r == '\n':
			line, column, width = line+1, 1, 0
		case r != '\r':
			width += n
			if width > 8<<10 {
				return Finding{Code: "yaml_too_large", Line: line, Column: column}
			}
			column++
		}
		raw = raw[n:]
	}
	return Finding{}
}

// flowFinding cheaply detects obvious runs of nested flow collections. The
// decoder's own depth limit and the iterative walk cover the full grammar.
func flowFinding(raw []byte) Finding {
	line, column, depth := 1, 1, 0
	var quote rune
	var comment, escape bool
	var previous rune = '\n'
	for _, r := range string(raw) {
		switch {
		case comment:
			comment = r != '\n'
		case escape:
			escape = false
		case quote != 0:
			if r == quote {
				quote = 0
			} else if quote == '"' && r == '\\' {
				escape = true
			}
		case r == '#' && strings.ContainsRune(" \t\r\n[{,", previous):
			comment = true
		case r == '"' || r == '\'':
			quote = r
		case r == '[' || r == '{':
			depth++
			if depth > maxDepth {
				return Finding{Code: "yaml_too_deep", Line: line, Column: column}
			}
		case (r == ']' || r == '}') && depth > 0:
			depth--
		}
		if r == '\n' {
			line, column = line+1, 1
		} else {
			column++
		}
		previous = r
	}
	return Finding{}
}

var syntaxLine = regexp.MustCompile(`^yaml: line ([0-9]{1,6}):`)

// decodeDocument accepts exactly one document and exposes only a syntax
// error's numeric line, since the library error can include source text.
func decodeDocument(raw []byte) (*yaml.Node, Finding) {
	d := yaml.NewDecoder(bytes.NewReader(raw))
	var doc, trailing yaml.Node
	if err := d.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, Finding{Code: "yaml_empty"}
		}
		f := Finding{Code: "yaml_syntax"}
		if m := syntaxLine.FindStringSubmatch(err.Error()); m != nil {
			f.Line, _ = strconv.Atoi(m[1])
		}
		return nil, f
	}
	if err := d.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, Finding{Code: "yaml_multi_document", Line: trailing.Line, Column: trailing.Column}
	}
	return doc.Content[0], Finding{}
}

var (
	segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	envPattern     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	labelPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)
)

func appendSegment(parent, segment string) string {
	if len(parent)+len(segment) > 256 {
		return parent
	}
	return parent + segment
}

func mapPath(parent, key string, i int) string {
	pattern := segmentPattern
	switch {
	case strings.HasSuffix(parent, ".environment"):
		pattern = envPattern
	case strings.HasSuffix(parent, ".labels"):
		pattern = labelPattern
	}
	if !pattern.MatchString(key) {
		return appendSegment(parent, "[#"+strconv.Itoa(i)+"]")
	}
	if parent == "" {
		return key
	}
	return appendSegment(parent, "."+key)
}

func listPath(parent string, i int) string {
	return appendSegment(parent, "["+strconv.Itoa(i)+"]")
}

// interpolation returns a literal (unescaping paired dollars) or reports a
// variable expression. It never consults the environment.
func interpolation(s string) (string, bool) {
	next := strings.IndexByte(s, '$')
	if next < 0 {
		return s, false
	}
	var b strings.Builder
	for {
		b.WriteString(s[:next+1])
		s = s[next+1:]
		if len(s) > 0 {
			switch c := s[0]; {
			case c == '$':
				s = s[1:]
			case c == '{' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
				return "", true
			}
		}
		next = strings.IndexByte(s, '$')
		if next < 0 {
			b.WriteString(s)
			return b.String(), false
		}
	}
}

// walk checks the source tree before expanding fragments and normalizes the
// expanded tree before applying the Compose schema.
func (p *parser) walk(root *yaml.Node, tags []uint64, source bool) {
	type frame struct {
		location
		depth      int
		key        bool
		scalarKeys bool
		extension  bool
	}
	todo := []frame{{location: location{Node: root}, depth: 1}}
	for count := 1; len(todo) != 0; count++ {
		last := len(todo) - 1
		f := todo[last]
		todo = todo[:last]
		n := f.Node
		if count > maxNodes {
			p.add("yaml_too_many_nodes", f.location)
			return
		}
		if f.depth > maxDepth {
			p.add("yaml_too_deep", f.location)
			continue
		}
		if n.Kind == yaml.AliasNode {
			continue
		}
		if source {
			_, explicitTag := slices.BinarySearch(tags, tagPosition(n.Line, n.Column))
			if explicitTag || !(f.key && isMergeKey(n)) && !standardTag(n) {
				p.add("yaml_tag", f.location)
			}
		}
		if len(n.Value) > 32<<10 {
			p.add("yaml_too_large", f.location)
		}
		if n.Kind == yaml.ScalarNode && !f.key {
			if value, found := interpolation(n.Value); found {
				p.add("interpolation_unsupported", f.location)
			} else if !source {
				n.Value = value
			}
		}
		switch n.Kind {
		case yaml.MappingNode:
			if len(n.Content)/2 > maxEntries {
				p.add("yaml_too_many_nodes", f.location)
				continue
			}
			paths := p.checkKeys(f.location, source || f.scalarKeys || f.extension, source)
			for i := len(paths) - 1; i >= 0; i-- {
				k, v := n.Content[2*i], n.Content[2*i+1]
				todo = append(todo,
					frame{location: location{v, paths[i], ""}, depth: f.depth + 1,
						scalarKeys: k.Value == "labels" || k.Value == "environment",
						extension:  f.extension || f.depth == 1 && extensionKey(k.Value)},
					frame{location: location{k, paths[i], ""}, depth: f.depth + 1, key: true})
			}
		case yaml.SequenceNode:
			if len(n.Content) > maxEntries {
				p.add("yaml_too_many_nodes", f.location)
				continue
			}
			for i := len(n.Content) - 1; i >= 0; i-- {
				todo = append(todo, frame{location: location{n.Content[i], listPath(f.path, i), ""}, depth: f.depth + 1, extension: f.extension})
			}
		}
	}
}

// bareTagAfterAnchor matches an anchor property followed by a tag property.
var bareTagAfterAnchor = regexp.MustCompile(`&[A-Za-z0-9_-]+(?:[ \t\r\n]+|#[^\n]*\n)+!`)

// tagStarts records source positions of exclamation marks. The yaml node
// retains its property start, but yaml/v3 drops the bare non-specific tag
// from the node Style. Quoted and block scalar nodes start at their delimiter.
func tagStarts(raw []byte) []uint64 {
	if bytes.IndexByte(raw, '!') < 0 {
		return nil
	}
	anchorTags := bareTagAfterAnchor.FindAllIndex(raw, -1)
	tagIndex := 0
	var positions []uint64
	line, column := 1, 1
	for offset, r := range string(raw) {
		if tagIndex < len(anchorTags) && offset == anchorTags[tagIndex][0] {
			positions = append(positions, tagPosition(line, column))
			tagIndex++
		}
		switch r {
		case '\n':
			line, column = line+1, 1
		case '!':
			positions = append(positions, tagPosition(line, column))
			column++
		default:
			column++
		}
	}
	return positions
}

func tagPosition(line, column int) uint64 {
	return uint64(line)<<16 | uint64(column)
}

func standardTag(n *yaml.Node) bool {
	if n.Style&yaml.TaggedStyle != 0 {
		return false
	}
	switch n.ShortTag() {
	case "!!str", "!!int", "!!float", "!!bool", "!!null", "!!map", "!!seq":
		return true
	default:
		return false
	}
}

// checkKeys compares decoded keys before unescaping paired dollars and also
// rejects any collision introduced by that unescaping.
func (p *parser) checkKeys(at location, scalarKeys, source bool) []string {
	paths := make([]string, len(at.Content)/2)
	seen := make(map[string]int, len(paths))
	var mergeLine int
	for i := range paths {
		k := at.Content[2*i]
		// Structure is checked before the schema establishes field names.
		// Use positions for every key so errors cannot disclose unknown keys.
		paths[i] = appendSegment(at.path, "[#"+strconv.Itoa(i)+"]")
		loc := location{k, paths[i], at.service}
		if isMergeKey(k) {
			if mergeLine != 0 {
				p.record("yaml_duplicate_key", loc, mergeLine)
			}
			mergeLine = k.Line
			continue
		}
		tag := k.ShortTag()
		scalarKey := tag == "!!str" || scalarKeys && (tag == "!!int" || tag == "!!float")
		if k.Kind != yaml.ScalarNode || !scalarKey {
			p.add("yaml_complex_key", loc)
			continue
		}
		key, found := interpolation(k.Value)
		if found {
			p.add("interpolation_unsupported", loc)
			continue
		}
		if first, duplicate := seen[key]; duplicate {
			p.record("yaml_duplicate_key", loc, first)
		} else {
			seen[key] = k.Line
		}
		if !source {
			k.Value = key
		}
	}
	return paths
}
