package stackspec

import "go.yaml.in/yaml/v3"

func extensionKey(key string) bool {
	return len(key) > 2 && key[:2] == "x-"
}

func isMergeKey(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Value == "<<" && n.Tag == "!!merge" && n.Style&yaml.TaggedStyle == 0
}

// fragmentExpansion tracks all visits, including mappings subsequently dropped
// by merge precedence. Counting before copying bounds both memory and work.
type fragmentExpansion struct {
	parser *parser
	active map[*yaml.Node]bool
	nodes  int
	bytes  int
}

// expandFragments creates an independent tree so normalizing one use of a
// fragment cannot change other uses or accidentally unescape it twice.
func (p *parser) expandFragments(root *yaml.Node) *yaml.Node {
	e := fragmentExpansion{parser: p, active: make(map[*yaml.Node]bool)}
	return e.copy(root, 1)
}

func (e *fragmentExpansion) copy(n *yaml.Node, depth int) *yaml.Node {
	e.nodes++
	e.bytes += len(n.Value)
	at := location{Node: n}
	switch {
	case depth > maxDepth:
		e.parser.add("yaml_too_deep", at)
	case e.nodes > maxNodes:
		e.parser.add("yaml_too_many_nodes", at)
	case e.bytes > MaxBytes:
		e.parser.add("yaml_too_large", at)
	case e.active[n]:
		e.parser.add("yaml_alias", at)
	}
	if e.parser.failed {
		return nil
	}

	e.active[n] = true
	defer delete(e.active, n)

	switch n.Kind {
	case yaml.AliasNode:
		if n.Alias == nil || e.active[n.Alias] {
			e.parser.add("yaml_alias", at)
			return nil
		}
		return e.copy(n.Alias, depth+1)
	case yaml.MappingNode:
		return e.mapping(n, depth)
	default:
		out := copyFragmentNode(n)
		for _, child := range n.Content {
			value := e.copy(child, depth+1)
			if value == nil {
				return nil
			}
			out.Content = append(out.Content, value)
		}
		return out
	}
}

func copyFragmentNode(n *yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: n.Kind, Style: n.Style, Tag: n.Tag, Value: n.Value, Line: n.Line, Column: n.Column}
}

func (e *fragmentExpansion) mapping(n *yaml.Node, depth int) *yaml.Node {
	out := copyFragmentNode(n)
	seen := make(map[string]bool, len(n.Content)/2)
	var merge *yaml.Node
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		key := e.copy(k, depth+1)
		if key == nil {
			return nil
		}
		if isMergeKey(key) {
			merge = v
			continue
		}
		value := e.copy(v, depth+1)
		if value == nil {
			return nil
		}
		canonical, _ := interpolation(key.Value)
		seen[canonical] = true
		out.Content = append(out.Content, key, value)
	}
	if merge == nil {
		return out
	}

	value := e.copy(merge, depth+1)
	if value == nil {
		return nil
	}
	maps := []*yaml.Node{value}
	if value.Kind == yaml.SequenceNode {
		maps = value.Content
	}
	for _, source := range maps {
		if source.Kind != yaml.MappingNode {
			e.parser.add("yaml_merge_key", location{Node: merge})
			return nil
		}
		for i := 0; i < len(source.Content); i += 2 {
			k, v := source.Content[i], source.Content[i+1]
			canonical, _ := interpolation(k.Value)
			if !seen[canonical] {
				seen[canonical] = true
				out.Content = append(out.Content, k, v)
			}
		}
	}
	return out
}
