package profiles

import (
	"maps"
	"slices"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
)

// draftOf is the working copy of a profile as the file holds it. The keys go
// in by name: the reader hands them back in a map, whose order changes from
// one run to the next, and a working copy has to list them the same way every
// time. A value the file stores encrypted stays ciphertext, as the reader
// hands it back, and Sealed remembers that it has to be sealed again on save.
func draftOf(name string, p config.Profile) change.Draft {
	d := change.Draft{Name: model.ProfileName(name), Unset: slices.Clone(p.Unset)}
	for _, parent := range p.Extends {
		d.Extends = append(d.Extends, model.ProfileName(parent))
	}
	for _, key := range slices.Sorted(maps.Keys(p.Env)) {
		value := p.Env[key]
		marked, _ := envname.Get(p.Marked, key)
		comment, _ := envname.Get(p.Comments, key)
		r, _ := envname.Get(p.Restrictions, key)
		d.Env.Set(key, change.Var{
			Restriction: r,
			Value:       value,
			Marked:      marked,
			Comment:     comment,
			Sealed:      crypto.IsEncrypted(value),
		})
	}
	return d
}

// sameProfile reports whether the working copy says what the file already
// says. The comparison is over the data and not over the bytes: every write
// lays the file out in the writer's way, so bytes would call an untouched
// file changed whenever it was laid out by hand. Both sides are taken in the
// reader's shape, which is what a later read would answer.
//
// Values, marks and comments are compared per key. Fences are compared as a
// set: their order in the list means nothing to resolution. The parents keep
// their order, since a later parent beats an earlier one.
func sameProfile(d change.Draft, before config.Profile) bool {
	if !slices.Equal(extendsOf(d.Extends), before.Extends) || !sameNames(d.Unset, before.Unset) {
		return false
	}
	if d.Env.Len() != len(before.Env) {
		return false
	}
	for key, v := range d.Env.All() {
		old, ok := envname.Get(before.Env, key)
		if !ok || old != v.Value {
			return false
		}
		marked, _ := envname.Get(before.Marked, key)
		r, _ := envname.Get(before.Restrictions, key)
		_, exact := before.Env[key]
		if v.Marked != marked || v.Restriction != r || v.Restriction.Source != "" && !exact {
			return false
		}
		comment, _ := envname.Get(before.Comments, key)
		if v.Comment != comment {
			return false
		}
	}
	return true
}

// sameNames reports whether two name lists hold the same names, in any
// order, each name compared the way the platform compares it.
func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make([]bool, len(b))
	for _, x := range a {
		found := false
		for i, y := range b {
			if !seen[i] && envname.Equal(x, y) {
				seen[i], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
