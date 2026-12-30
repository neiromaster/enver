package config

import (
	"errors"
	"slices"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// markResolver answers the secret-mark question for one writer call, so the
// in-file chain is resolved at most twice no matter how many keys are written.
type markResolver struct {
	// known is the caller's authoritative answer, nil when it has none.
	known map[string]bool
	name  string
	root  *yaml.Node
	// before is the chain as it stood before the writer rewrote extends: the
	// mark it holds belongs to the profile even when the ancestor that supplied
	// it is about to be removed.
	before map[string]bool
	// after is the chain as it stands now, decoded on first use: an ancestor
	// this write declares is the only place a new key's mark can come from.
	after         map[string]bool
	afterResolved bool
}

// newMarkResolver snapshots the chain before the caller mutates the profile,
// unless the caller already knows every mark.
func newMarkResolver(root *yaml.Node, name string, known map[string]bool) *markResolver {
	m := &markResolver{known: known, name: name, root: root}
	if known == nil {
		m.before = chainMarks(root, name)
	}
	return m
}

// writeMark reports whether env key k must be written with the secret mark. An
// authoritative map answers directly. Given no mark information, the file being
// rewritten decides: the profile's own entry first, then an ancestor inside this
// same file, as the chain stood before the write and then as it stands after. A
// cross-layer ancestor is invisible here, which is why callers holding the
// merged config pass their marks. Every map is read by envname.Get, so a mark
// written for a case variant still reaches the key it belongs to on Windows.
func (m *markResolver) writeMark(k string, env *yaml.Node) bool {
	if m.known != nil {
		marked, _ := envname.Get(m.known, k)
		return marked
	}
	if idx := yamldoc.FindEnvIndex(env, k); idx >= 0 {
		_, marked := envname.SplitMarked(env.Content[idx-1].Value)
		return marked
	}
	if marked, ok := envname.Get(m.before, k); ok && marked {
		return true
	}
	marked, _ := envname.Get(m.afterMarks(), k)
	return marked
}

func (m *markResolver) afterMarks() map[string]bool {
	if !m.afterResolved {
		m.after = chainMarks(m.root, m.name)
		m.afterResolved = true
	}
	return m.after
}

// chainMarks resolves a profile's in-file extends chain to the marks it folds
// in. Best effort: an unreadable document, a dangling extends, or a cycle is no
// mark, never a write failure.
func chainMarks(root *yaml.Node, name string) map[string]bool {
	var c Config
	if err := root.Decode(&c); err != nil {
		return nil
	}
	view := StackView{Stack: resolve.Stack{{Kind: resolve.Global, Doc: c.Model()}}}
	resolved, err := view.Resolve([]string{name})
	if err != nil {
		return nil
	}
	return resolved.Marked
}

// UpsertProfile merges profile `name` into the config file at path, preserving
// existing structure and comments via the YAML node tree. Creates the file (and
// parent dirs) if absent.
//
// Env keys merge additively (new values override existing same keys, matched by
// the name the secret mark is stripped from). A key's mark is rewritten from
// p.Marked when that map is non-nil, and otherwise carried over from the file
// (see writeMark). setDefault updates the top-level `default` key. p.Comments[k]
// (non-empty) sets/overrides the comment above that env entry; empty/missing
// leaves any existing comment untouched.
//
// forceExtends governs how extends is written. When false, extends is set only
// when p.Extends is non-empty, so an existing extends is never cleared (import
// preserve contract). When true, extends is set to exactly p.Extends: empty
// removes the key, clearing it (mirrors WriteProfile), so callers like add and
// duplicate honor an explicit (none) choice.
//
// A key p sets leaves the profile's own unset list: one copy may not both set
// and unset a key, so the value written now outranks the unset it replaces.
func UpsertProfile(path, name string, p Profile, setDefault, forceExtends bool) error {
	if err := checkProfileEnvNames(name, p); err != nil {
		return err
	}
	root, err := loadOrInitRoot(path)
	if err != nil {
		return err
	}
	body := root.Content[0]

	prof := yamldoc.EnsureMapping(yamldoc.EnsureMapping(body, "profiles"), name)
	marks := newMarkResolver(root, name, p.Marked)

	// forceExtends writes extends even when empty: the explicit (none) choice.
	// Without it, an empty p.Extends preserves the existing extends (import
	// contract).
	if forceExtends || len(p.Extends) > 0 {
		writeExtendsNode(prof, p.Extends)
	}
	// unset is additive like extends: written when non-empty, never cleared by
	// an upsert, so duplicate keeps a hand-authored unset list.
	if len(p.Unset) > 0 {
		writeUnsetNode(prof, p.Unset)
	}
	if err := liftUnsets(root, prof, p.Env); err != nil {
		return err
	}
	if len(p.Env) > 0 {
		env := yamldoc.EnsureMapping(prof, "env")
		keys := make([]string, 0, len(p.Env))
		for k := range p.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			yamldoc.SetEnvScalar(env, k, marks.writeMark(k, env), p.Env[k])
			if c := p.Comments[k]; c != "" {
				// idx is the value node's position; idx-1 is the key node.
				// Attaching HeadComment to the key node renders the comment on
				// the line above the KEY: entry.
				if idx := yamldoc.FindEnvIndex(env, k); idx >= 0 {
					env.Content[idx-1].HeadComment = c
				}
			}
		}
	}

	if setDefault {
		yamldoc.SetScalar(body, "default", name)
	}

	return saveProfileRoot(path, root)
}

// liftUnsets drops the profile's own unset entries for the keys env sets,
// removing the list when nothing is left. Matching follows envname.Equal, as
// resolution does.
func liftUnsets(root, prof *yaml.Node, env map[string]string) error {
	i := yamldoc.FindIndex(prof, "unset")
	if i < 0 || len(env) == 0 {
		return nil
	}
	sets := func(raw string) bool {
		name, _ := envname.SplitMarked(raw)
		return envname.Has(env, name)
	}
	field := prof.Content[i]
	list := yamldoc.Deref(field)
	changed := make(map[*yaml.Node]bool)
	if prof.Anchor != "" {
		changed[prof] = true
	}
	if field.Anchor != "" {
		changed[field] = true
	}
	var keep []*yaml.Node
	switch list.Kind {
	case yaml.ScalarNode:
		if !sets(list.Value) {
			return nil
		}
	case yaml.SequenceNode:
		for _, item := range list.Content {
			var raw string
			if err := item.Decode(&raw); err != nil {
				return err
			}
			if !sets(raw) {
				keep = append(keep, item)
			} else if list == field && item.Anchor != "" {
				changed[item] = true
			}
		}
		if len(keep) == len(list.Content) {
			return nil
		}
	default:
		return nil
	}
	if len(changed) != 0 && aliasesUnset(root, changed) {
		return errors.New("cannot change shared unset; separate the YAML aliases first")
	}
	if len(keep) == 0 {
		yamldoc.RemoveKey(prof, "unset")
		return nil
	}
	if list != field {
		list = withoutAnchor(list)
		prof.Content[i] = list
		for j, item := range keep {
			if item.Kind == yaml.AliasNode {
				// The same anchor name may point elsewhere at the new location.
				scalar := withoutAnchor(item.Alias)
				scalar.HeadComment = item.HeadComment
				scalar.LineComment = item.LineComment
				scalar.FootComment = item.FootComment
				keep[j] = scalar
			} else if item.Anchor != "" {
				keep[j] = withoutAnchor(item)
			}
		}
	}
	list.Content = keep
	return nil
}

func aliasesUnset(node *yaml.Node, changed map[*yaml.Node]bool) bool {
	if changed[node.Alias] {
		return true
	}
	for _, child := range node.Content {
		if aliasesUnset(child, changed) {
			return true
		}
	}
	return false
}

func withoutAnchor(node *yaml.Node) *yaml.Node {
	detached := *node
	detached.Anchor = ""
	return &detached
}
