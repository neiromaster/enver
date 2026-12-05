// Package yamldoc edits enver config documents as YAML node trees, keeping
// comments, key order and anchors intact: finding keys the way the decoder
// reads them, following aliases and merge keys, and setting or removing
// scalars, sequences and env entries. It knows the shape of an enver config
// (profiles, env, secret marks) but not enver's config types.
package yamldoc

import (
	"fmt"

	"github.com/neiromaster/enver/internal/envname"
	"gopkg.in/yaml.v3"
)

// FindIndex locates key in a mapping node's content. Keys match by scalar
// value across tags: a hand-authored bool-spelled key (`TRUE:`) decodes with
// a !!bool tag but the same literal text the struct reader exposes, and the
// writer must find that entry rather than append a duplicate. Merge keys
// never match.
func FindIndex(mapping *yaml.Node, key string) int {
	return FindIndexWhere(mapping, func(literal string) bool { return literal == key })
}

// FindEnvIndex locates an env entry by the runtime name the decoder exposes,
// whatever secret mark the key was written with: a writer that appends a plain
// sibling to a marked entry would leave the file unreadable. Names match by
// envname.Equal — the decoder's own rule — because a byte-exact writer on
// Windows appends a second spelling of the variable the loader then rejects as
// a duplicate.
func FindEnvIndex(mapping *yaml.Node, name string) int {
	return FindIndexWhere(mapping, func(literal string) bool {
		existing, _ := envname.SplitMarked(literal)
		return envname.Equal(existing, name)
	})
}

// FindIndexWhere returns the value node of the first entry whose key literal
// match accepts, or -1. Merge keys are directives, never entries to match.
func FindIndexWhere(mapping *yaml.Node, match func(literal string) bool) int {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		k := mapping.Content[i]
		if k.Kind == yaml.ScalarNode && k.Tag != "!!merge" && match(k.Value) {
			return i + 1
		}
	}
	return -1
}

func EnsureMapping(mapping *yaml.Node, key string) *yaml.Node {
	if idx := FindIndex(mapping, key); idx >= 0 {
		v := mapping.Content[idx]
		if v.Kind == yaml.MappingNode {
			return v
		}
		fresh := &yaml.Node{Kind: yaml.MappingNode}
		mapping.Content[idx] = fresh
		return fresh
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key, Tag: "!!str"},
		&yaml.Node{Kind: yaml.MappingNode},
	)
	return mapping.Content[len(mapping.Content)-1]
}

func SetScalar(mapping *yaml.Node, key, val string) {
	if idx := FindIndex(mapping, key); idx >= 0 {
		mapping.Content[idx].Kind = yaml.ScalarNode
		mapping.Content[idx].Value = val
		mapping.Content[idx].Tag = "!!str"
		return
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key, Tag: "!!str"},
		&yaml.Node{Kind: yaml.ScalarNode, Value: val, Tag: "!!str"},
	)
}

// SetEnvScalar writes one env entry where it already stands, mark included, so
// an existing HeadComment stays above it; a key not yet present is appended.
func SetEnvScalar(mapping *yaml.Node, name string, marked bool, val string) {
	key := envname.JoinMarked(name, marked)
	if idx := FindEnvIndex(mapping, name); idx >= 0 {
		keyNode := mapping.Content[idx-1]
		if keyNode.Value != key {
			// A bool-spelled key keeps its tag until the mark changes the
			// literal; the mark makes it a plain string.
			keyNode.Value = key
			keyNode.Tag = "!!str"
		}
		mapping.Content[idx].Kind = yaml.ScalarNode
		mapping.Content[idx].Value = val
		mapping.Content[idx].Tag = "!!str"
		return
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key, Tag: "!!str"},
		&yaml.Node{Kind: yaml.ScalarNode, Value: val, Tag: "!!str"},
	)
}

// RemoveKey deletes the key/value pair named key from a mapping node.
func RemoveKey(mapping *yaml.Node, key string) {
	idx := FindIndex(mapping, key)
	if idx < 0 {
		return
	}
	mapping.Content = append(mapping.Content[:idx-1], mapping.Content[idx+1:]...)
}

// SetSequence sets mapping[key] to a sequence of the given string values,
// replacing any existing entry.
func SetSequence(mapping *yaml.Node, key string, vals []string) {
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, v := range vals {
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: v, Tag: "!!str"})
	}
	if idx := FindIndex(mapping, key); idx >= 0 {
		mapping.Content[idx] = seq
		return
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key, Tag: "!!str"},
		seq,
	)
}

func SetNameList(prof *yaml.Node, key string, names []string) {
	switch len(names) {
	case 0:
		RemoveKey(prof, key)
	case 1:
		SetScalar(prof, key, names[0])
	default:
		SetSequence(prof, key, names)
	}
}

func ProfilesMapping(body *yaml.Node) *yaml.Node {
	idx := FindIndex(body, "profiles")
	if idx < 0 || body.Content[idx].Kind != yaml.MappingNode {
		return nil
	}
	return body.Content[idx]
}

// HasProfile reports whether pm holds a profile named name.
func HasProfile(pm *yaml.Node, name string) bool {
	for i := 0; i+1 < len(pm.Content); i += 2 {
		if pm.Content[i].Value == name {
			return true
		}
	}
	return false
}

// EnvMapping returns a profile's env mapping, looking through aliases and
// profile-level merge keys so env supplied by an anchor is still found. A direct
// key wins over a merged one, and of several merge sources the earlier wins,
// matching the decoder's own precedence.
func EnvMapping(profileNode *yaml.Node) *yaml.Node {
	profileNode = DerefAlias(profileNode)
	if profileNode == nil || profileNode.Kind != yaml.MappingNode {
		return nil
	}
	if idx := FindIndex(profileNode, "env"); idx >= 0 {
		if env := DerefAlias(profileNode.Content[idx]); env != nil && env.Kind == yaml.MappingNode {
			return env
		}
		return nil
	}
	for _, src := range MergeSources(profileNode) {
		if env := EnvMapping(src); env != nil {
			return env
		}
	}
	return nil
}

// DerefAlias follows an alias node to the node it anchors, so callers match on
// the real kind; nil when the target is missing.
func DerefAlias(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// Deref resolves an alias node to the node it names; every other node is
// returned as itself, and so is nil.
func Deref(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode && n.Alias != nil {
		return n.Alias
	}
	return n
}

// MergeSources returns the mapping nodes a mapping pulls in through `<<` merge
// keys, in YAML precedence order: a scalar alias contributes itself, a sequence
// contributes its mappings left to right, and an earlier source wins.
func MergeSources(mapping *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Tag != "!!merge" {
			continue
		}
		out = append(out, MergeValues(DerefAlias(mapping.Content[i+1]))...)
	}
	return out
}

// MergeValues flattens one merge value to the mapping nodes it names.
func MergeValues(v *yaml.Node) []*yaml.Node {
	switch {
	case v == nil:
		return nil
	case v.Kind == yaml.MappingNode:
		return []*yaml.Node{v}
	case v.Kind == yaml.SequenceNode:
		var out []*yaml.Node
		for _, item := range v.Content {
			out = append(out, MergeValues(DerefAlias(item))...)
		}
		return out
	}
	return nil
}

// FirstRoot returns the single node a document node wraps, or nil for the zero
// node an empty or comment-only document decodes to.
func FirstRoot(doc yaml.Node) *yaml.Node {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil
	}
	return doc.Content[0]
}

// ForEachEnvNode calls fn with the key and value node of every scalar env
// value of every profile (only profile when non-empty), in file order,
// stopping at the first error. The key node holds the key as written,
// including a leading ~ secret mark; fn may rewrite the value node.
func ForEachEnvNode(pm *yaml.Node, profile string, fn func(key, val *yaml.Node) error) error {
	// A nil profiles mapping holds no values.
	if pm == nil {
		return nil
	}
	for i := 0; i+1 < len(pm.Content); i += 2 {
		if profile != "" && pm.Content[i].Value != profile {
			continue
		}
		env := EnvMapping(pm.Content[i+1])
		if env == nil {
			continue
		}
		for j := 0; j+1 < len(env.Content); j += 2 {
			if env.Content[j+1].Kind != yaml.ScalarNode {
				continue
			}
			if err := fn(env.Content[j], env.Content[j+1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// ForEachEnvValue is ForEachEnvNode reduced to the key as written and the
// value.
func ForEachEnvValue(pm *yaml.Node, profile string, fn func(key, v string) error) error {
	return ForEachEnvNode(pm, profile, func(k, v *yaml.Node) error { return fn(k.Value, v.Value) })
}

// RequireMappingRoot rejects a parsed document whose root is not a mapping,
// so every reader and writer fails identically on the same input.
func RequireMappingRoot(path string, root *yaml.Node) error {
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("config file %s is not a mapping", path)
	}
	return nil
}
