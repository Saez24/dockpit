// Package composescan is the config worker of the Compose stacks: it runs
// docker-compose config as the admin and lists the files Compose reads for it
// (docs/specs/stack-compose.md §5.2, SC-22). It runs in the worker process of
// the helper only; dockpitd must not import it, as it parses YAML.
package composescan

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Bounds of one parsed file.
const (
	maxYAMLNodes = 100_000
	maxYAMLDepth = 64
	maxDocuments = 16
)

const (
	tagReset    = "!reset"
	tagOverride = "!override"
	tagNull     = "!!null"
	tagString   = "!!str"
	tagBool     = "!!bool"
	mergeKey    = "<<"
)

var errYAML = errors.New("yaml form not supported")

type kind int

const (
	scalar kind = iota
	mapping
	sequence
)

// node is a YAML value with anchors, merge keys, !reset and !override applied.
type node struct {
	kind kind
	line int
	// text and tag describe a scalar.
	text, tag string
	keys      []string
	fields    map[string]*node
	lines     map[string]int // of the keys
	items     []*node
}

// null reports a missing or empty value.
func (n *node) null() bool { return n == nil || n.kind == scalar && n.tag == tagNull }

// str returns the text of a string scalar.
func (n *node) str() (string, bool) {
	if n == nil || n.kind != scalar || n.tag != tagString {
		return "", false
	}
	return n.text, true
}

type converter struct {
	nodes int
	open  map[*yaml.Node]bool
}

// parse returns the documents of data as mappings; empty documents are left
// out.
func parse(data []byte) ([]*node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	c := &converter{open: map[*yaml.Node]bool{}}
	var docs []*node
	for range maxDocuments + 1 {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return docs, nil
			}
			return nil, errYAML
		}
		if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
			return nil, errYAML
		}
		n, err := c.convert(doc.Content[0], 0)
		if err != nil {
			return nil, err
		}
		if n.null() {
			continue
		}
		if n.kind != mapping {
			return nil, errYAML
		}
		docs = append(docs, n)
	}
	return nil, errYAML // too many documents
}

// convert returns nil for a node removed by !reset.
func (c *converter) convert(y *yaml.Node, depth int) (*node, error) {
	if c.nodes++; c.nodes > maxYAMLNodes || depth > maxYAMLDepth {
		return nil, errYAML
	}
	if y.Tag == tagReset {
		return nil, nil
	}
	switch y.Kind {
	case yaml.AliasNode:
		if y.Alias == nil || c.open[y.Alias] {
			return nil, errYAML
		}
		return c.convert(y.Alias, depth+1)
	case yaml.ScalarNode:
		tag := y.ShortTag()
		if y.Tag == tagOverride {
			// The custom tag hides the type the plain scalar would have.
			switch tag = tagString; y.Value {
			case "", "~", "null", "Null", "NULL":
				if y.Style == 0 {
					tag = tagNull
				}
			}
		}
		return &node{kind: scalar, line: y.Line, text: y.Value, tag: tag}, nil
	}
	c.open[y] = true
	defer delete(c.open, y)
	switch y.Kind {
	case yaml.SequenceNode:
		out := &node{kind: sequence, line: y.Line}
		for _, child := range y.Content {
			v, err := c.convert(child, depth+1)
			if err != nil {
				return nil, err
			}
			if v != nil {
				out.items = append(out.items, v)
			}
		}
		return out, nil
	case yaml.MappingNode:
		return c.mapping(y, depth)
	}
	return nil, errYAML
}

func (c *converter) mapping(y *yaml.Node, depth int) (*node, error) {
	out := &node{kind: mapping, line: y.Line, fields: map[string]*node{}, lines: map[string]int{}}
	if len(y.Content)%2 != 0 {
		return nil, errYAML
	}
	var merged []*node
	seen := map[string]bool{}
	for i := 0; i < len(y.Content); i += 2 {
		k, v := y.Content[i], y.Content[i+1]
		if k.Kind == yaml.AliasNode && k.Alias != nil {
			k = k.Alias
		}
		if k.Kind != yaml.ScalarNode || seen[k.Value] {
			return nil, errYAML
		}
		seen[k.Value] = true
		value, err := c.convert(v, depth+1)
		if err != nil {
			return nil, err
		}
		if k.Value == mergeKey && (k.Tag == "" || k.ShortTag() == "!!merge") {
			switch {
			case value == nil:
			case value.kind == mapping:
				merged = append(merged, value)
			case value.kind == sequence && !slices.ContainsFunc(value.items, func(n *node) bool { return n.kind != mapping }):
				merged = append(merged, value.items...)
			default:
				return nil, errYAML
			}
			continue
		}
		if value != nil {
			out.add(k.Value, value, k.Line)
		}
	}
	// Explicit keys win, then the earlier merged mapping.
	for _, m := range merged {
		for _, k := range m.keys {
			if !seen[k] {
				seen[k] = true
				out.add(k, m.fields[k], m.lines[k])
			}
		}
	}
	return out, nil
}

func (n *node) add(key string, value *node, line int) {
	n.keys = append(n.keys, key)
	n.fields[key], n.lines[key] = value, line
}

// field returns the value of a mapping, nil if n is none or has no such key.
func (n *node) field(key string) *node {
	if n == nil || n.kind != mapping {
		return nil
	}
	return n.fields[key]
}

// keyList returns the keys of a mapping.
func (n *node) keyList() []string {
	if n == nil || n.kind != mapping {
		return nil
	}
	return n.keys
}

func isCustom(key string) bool { return strings.HasPrefix(key, "x-") }
