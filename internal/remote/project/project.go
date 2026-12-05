// Package project moves a remote's document into the namespace its record
// gives it. It is pure: the caller reads and decodes the content, and decides
// the prefix from the record.
package project

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/model"
)

// InNamespace reports whether target resolves inside the namespace a remote
// document defines: a bare name one of its own profiles defines, or a name
// whose first /-separated segment names a record in its own remotes section.
// Everything else — a user profile, another record's projection, the record's
// own pulled name — is outside. The pull gate refuses such a target and the
// projection errors on it, so both enforce this one rule.
func InNamespace[K ~string, R any](target string, defined map[string]bool, children map[K]R) bool {
	name, _, hasSlash := strings.Cut(target, "/")
	if !hasSlash {
		return defined[target]
	}
	_, ok := children[K(name)]
	return ok
}

// Document rewrites a remote's document into the namespace prefix names: every
// profile lands under prefix+"/", and every extends target inside the
// document's own namespace moves with it. An empty prefix is a no-prefix
// record: names stay bare and in-namespace targets pass through. A target
// outside the namespace is an error — a remote resolves only what it declares,
// never whatever the pulling user happens to have.
//
// The sections a remote author must not own are dropped: default, because the
// default is the user's choice, and remotes, because a remote can never
// register a fetch (the caller composes declared children from the input).
// Control characters are stripped from everything the content supplies, since
// it reaches terminals, error messages and completion; values, comments and
// descriptions keep their newlines, which are structure, while names lose them.
// Secret marks ride through: a patch over a marked remote value must stay
// masked. The input is not modified.
func Document(doc model.Document, prefix string) (model.Document, error) {
	if prefix != "" {
		prefix += "/"
	}
	defined := make(map[string]bool, len(doc.Profiles))
	for name := range doc.Profiles {
		defined[StripControls(string(name))] = true
	}
	out := model.Document{}
	// Sorted so two upstream names that strip to one projected name resolve
	// deterministically, the later spelling winning.
	for _, name := range slices.Sorted(maps.Keys(doc.Profiles)) {
		p := doc.Profiles[name]
		projected := model.ProfileName(prefix + StripControls(string(name)))
		var extends []model.ProfileName
		for _, target := range p.Extends {
			t := StripControls(string(target))
			if !InNamespace(t, defined, doc.Remotes) {
				return model.Document{}, fmt.Errorf("profile %s: extends %q, which is outside this file: a remote file resolves only its own profiles and the records in its own remotes: section", projected, t)
			}
			extends = append(extends, model.ProfileName(prefix+t))
		}
		if out.Profiles == nil {
			out.Profiles = make(map[model.ProfileName]model.Profile, len(doc.Profiles))
		}
		out.Profiles[projected] = model.Profile{
			Extends:     extends,
			Unset:       stripAll(p.Unset),
			Env:         projectEnv(&p.Env),
			Description: StripControlsKeepLines(p.Description),
			Requires:    projectRequires(p.Requires),
		}
	}
	return out, nil
}

func stripAll(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = StripControls(s)
	}
	return out
}

func projectEnv(env *envmap.Map[model.EnvEntry]) envmap.Map[model.EnvEntry] {
	var out envmap.Map[model.EnvEntry]
	for k, e := range env.All() {
		out.Set(StripControls(k), model.EnvEntry{
			Value:   StripControlsKeepLines(e.Value),
			Marked:  e.Marked,
			Comment: StripControlsKeepLines(e.Comment),
		})
	}
	return out
}

func projectRequires(list []model.Requirement) []model.Requirement {
	if len(list) == 0 {
		return nil
	}
	out := make([]model.Requirement, len(list))
	for i, r := range list {
		out[i] = model.Requirement{Name: StripControls(r.Name), Secret: r.Secret}
	}
	return out
}

// StripControls removes every control character from s, newlines included. A
// remote is an untrusted author, and its names reach terminals, error messages
// and completion candidates, where an escape sequence or a line break can
// rewrite what the user reads.
func StripControls(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// StripControlsKeepLines is StripControls for text that is data rather than a
// name: newlines survive, because multi-line values and comments are
// structure the config and dotenv formats support.
func StripControlsKeepLines(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
