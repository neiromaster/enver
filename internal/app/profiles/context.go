package profiles

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/resolve"
)

// editContext is what the rules need to know about the stack the profile
// sits in: what it inherits, under the fences of the working copy, and
// whether the chain its extends would walk comes back to the profile. Next
// to that it carries the one question only this package asks: whether the
// chain can be walked at all.
//
// Everything comes from a probe: the working copy stands in for the target
// layer's copy, the layers above it are left out, and the ones below stay.
type editContext struct {
	change.Context

	// unwalked reports why the chain of a working copy cannot be walked, or
	// nil when it can.
	unwalked func(d *change.Draft) error
}

// contextOf builds the context of a profile from the view of the stack.
//
// For the rules, only a loop is an error. A parent the stack does not hold
// fails the resolution just as a loop does, but choosing one is not the
// edit's to refuse: the parent may live in a layer this directory cannot
// see, or come back later, and the validation of the file is what reports
// it. So for the rules such a chain has nothing inherited, and the profile
// stays editable. What the rules then cannot know about a new key is what
// newKeys refuses to guess at.
func contextOf(view config.StackView, target resolve.LayerKind, name string) *editContext {
	// The working copy stands in for the target layer's copy with no env of
	// its own, so the probe resolves what the copies below hand the profile,
	// under the working copy's parents and fences.
	probe := func(d *change.Draft) config.StackView {
		return view.Probe(target, name, config.Profile{Extends: extendsOf(d.Extends), Unset: d.Unset})
	}
	// walk resolves the chain of a working copy whole: any failure, a missing
	// parent as much as a loop, comes back as the resolution's own error.
	walk := func(d *change.Draft) error {
		_, err := probe(d).Resolve([]string{name})
		return err
	}
	return &editContext{
		Context: change.Context{
			Inherited: func(d *change.Draft) (*change.Inherited, error) {
				r, err := probe(d).Resolve([]string{name})
				if err != nil {
					return nil, nil
				}
				in := &change.Inherited{}
				for key, value := range r.Env {
					in.Vars.Set(key, change.Var{
						Restriction: r.Sources[key].Restriction,
						Value:       value,
						Marked:      r.Marked[key],
						Comment:     r.Comments[key],
						Sealed:      crypto.IsEncrypted(value),
					})
				}
				return in, nil
			},
			Parents: func(d *change.Draft) ([]model.ProfileName, error) {
				if err := walk(d); errors.Is(err, config.ErrExtendsCycle) {
					return nil, err
				}
				var parents []model.ProfileName
				for _, p := range probe(d).Parents(name) {
					parents = append(parents, model.ProfileName(p))
				}
				return parents, nil
			},
		},
		unwalked: walk,
	}
}

// newKeys refuses a working copy that gained a key while its chain cannot
// be walked. It is asked of the copy as the changes left it.
//
// Whether a key comes from a parent is what the walk would have said, and on
// such a chain it says nothing. A parent that is there may store the key
// sealed; taken for the plain new key the rules see, its value would reach
// the file in plaintext. Nothing can tell a key of the profile's own from
// one of those, so both are refused. The first line names every key at once
// and why nothing can be known about them — the resolution's own error, which
// names the parent that is not there, or the loop — and the repair of the
// chain is the refusal's next step. That step is the refusal's own: the
// walk's failure would suggest what to do about the missing profile (a
// guess, or the record to pull), and that is not what repairs the chain of
// this edit. A key the file already held is not among them: its own entry
// says what it is, and setting the parents is not a key — which is how the
// chain gets fixed.
func newKeys(ctx *editContext, d *change.Draft, before config.Profile) error {
	var keys []string
	for key := range d.Env.All() {
		if !envname.Has(before.Env, key) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	err := ctx.unwalked(d)
	if err == nil {
		return nil
	}
	slices.Sort(keys)
	// The step is a sentence, not a command: the parent may be a name to
	// correct, a record to pull, or one to drop from extends, and nothing
	// here can say which.
	return apperr.New(apperr.Config, fmt.Sprintf("cannot set %s in %s: its extends chain cannot be walked (%s)",
		strings.Join(keys, ", "), d.Name, err)).
		WithCause(err).
		WithHint(apperr.Hint{Text: "fix the extends chain of the profile, then set the key"})
}

func extendsOf(parents []model.ProfileName) config.Extends {
	out := make(config.Extends, len(parents))
	for i, p := range parents {
		out[i] = string(p)
	}
	return out
}
