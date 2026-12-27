package config

import (
	"fmt"
	"slices"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// Extends is the ordered list of profiles a profile inherits from. YAML accepts
// either a scalar (extends: anth) or a sequence (extends: [a, b]); both
// normalize to a slice. Order is significant: a later entry overrides an
// earlier one on a shared env key, and the profile's own env overrides parents.
type Extends []string

// Has reports whether name is among the parents.
func (e Extends) Has(name string) bool {
	return slices.Contains(e, name)
}

// UnmarshalYAML accepts extends as a scalar or a sequence, normalizing both to
// a slice. A null or empty scalar yields nil (no parents).
func (e *Extends) UnmarshalYAML(value *yaml.Node) error {
	names, err := decodeNameList(value, "extends")
	if err != nil {
		return err
	}
	*e = Extends(names)
	return nil
}

// Unsets is the list of env keys a profile tells enver not to set in the
// resolved environment. YAML accepts either a scalar (unset: API_KEY) or a
// sequence (unset: [A, B]); both normalize to a slice, mirroring extends.
type Unsets []string

// UnmarshalYAML accepts unset as a scalar or a sequence, normalizing both to a
// slice with duplicates collapsed at first occurrence (case-variants too on
// Windows), so hand-authored repeats cannot survive into the edit UI or the
// rewritten file. A null or empty scalar yields nil (no unsets).
func (u *Unsets) UnmarshalYAML(value *yaml.Node) error {
	names, err := decodeNameList(value, "unset")
	if err != nil {
		return err
	}
	*u = Unsets(appendUniq(nil, names...))
	return nil
}

// Requirements is a profile's requires: list — the variables the profile
// expects its consumer to supply. YAML accepts either a scalar or a sequence;
// each name keeps its secret mark in the requirement.
type Requirements []model.Requirement

// UnmarshalYAML accepts requires as a scalar or a sequence and records the
// secret mark of each name.
func (q *Requirements) UnmarshalYAML(value *yaml.Node) error {
	names, err := decodeNameList(value, "requires")
	if err != nil {
		return err
	}
	var out Requirements
	for _, n := range names {
		name, secret := envname.SplitMarked(n)
		out = append(out, model.Requirement{Name: name, Secret: secret})
	}
	*q = out
	return nil
}

// decodeNameList normalizes a YAML scalar or sequence into a name slice; any
// other node shape is an error naming the field. A mapping (unset: {FOO:
// reason}) must not silently disable the field it was meant to configure.
func decodeNameList(value *yaml.Node, field string) ([]string, error) {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag == "!!null" || value.Value == "" {
			return nil, nil
		}
		return []string{value.Value}, nil
	case yaml.SequenceNode:
		var names []string
		if err := value.Decode(&names); err != nil {
			return nil, err
		}
		return names, nil
	case yaml.AliasNode:
		return decodeNameList(value.Alias, field)
	default:
		return nil, fmt.Errorf("line %d: %s must be a single name or a list of names", value.Line, field)
	}
}

// writeExtendsNode writes extends into prof: omitted when empty, a scalar when
// single, a sequence when multiple. Mirrors the accepted read forms.
func writeExtendsNode(prof *yaml.Node, extends Extends) {
	yamldoc.SetNameList(prof, "extends", extends)
}

// writeUnsetNode writes unset into prof with the same shape rules as extends.
func writeUnsetNode(prof *yaml.Node, unset Unsets) {
	yamldoc.SetNameList(prof, "unset", unset)
}
