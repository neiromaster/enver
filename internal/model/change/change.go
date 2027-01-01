// Package change holds the rules of editing one profile: a working copy of the
// profile and the operations that change it. It knows nothing about files,
// layers or keys. A caller hands it what the profile inherits and what its
// extends chain would be, and gets the result back as a value.
package change

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
)

// Var is one variable of a working copy. Value is plaintext when a key could
// open it and the ciphertext as the file holds it otherwise; Sealed remembers
// that the file stores the value encrypted, so it is sealed again on save.
type Var struct {
	Restriction model.Restriction
	Value       string
	Marked      bool
	Comment     string
	Sealed      bool
}

// Draft is a profile as the file will hold it after the save. Env keeps the
// file's order; a new key goes to the end.
type Draft struct {
	Name        model.ProfileName
	Description string
	Extends     []model.ProfileName
	Unset       []string
	Env         envmap.Map[Var]
}

// Context is what the rules need to know about the stack a profile sits in.
// Both fields may be nil: the profile then has nothing to inherit and no
// extends chain to loop.
type Context struct {
	// Inherited lists the keys the profile gets from the copies below it,
	// under the fences of the draft.
	Inherited func(d *Draft) (*Inherited, error)
	// Parents walks the extends chain of the draft and fails when it loops
	// back to the profile.
	Parents func(d *Draft) ([]model.ProfileName, error)
}

// Inherited is what the copies below a profile hand it.
type Inherited struct {
	Vars envmap.Map[Var]
}

// NoteKind names what an operation did beyond what was asked of it.
type NoteKind uint8

// FenceLifted: defining a key took away the profile's unset of that key.
const FenceLifted NoteKind = 1

// Note reports one thing an operation did beyond what was asked of it.
type Note struct {
	Kind NoteKind
	Key  string
}

// Conflict reports a fence of a key the profile defines. One profile cannot
// both set and unset a key, and the draft is left as it was: the caller
// decides whether to delete the variable first or to drop the fence.
type Conflict struct {
	Key string
}

func (c *Conflict) Error() string {
	return fmt.Sprintf("cannot unset %s: the profile defines it", c.Key)
}

// Change is one operation on a working copy. The operations are values; the
// package keeps the interface closed so every one of them follows the same
// rule: an error leaves the draft unchanged.
type Change interface {
	apply(d *Draft, ctx *Context) ([]Note, error)
}

// SetVar adds a variable or replaces the profile's own entry for the key. A
// nil Marked keeps the mark already in effect for the key; an empty Comment
// keeps the comment already in effect; a nil Sealed keeps the state already in
// effect, which an explicit value overrides (a screen that renames an
// encrypted variable hands back plaintext under the new name and asks for it
// to be sealed again).
type SetVar struct {
	Restriction model.Restriction
	Key         string
	Value       string
	Comment     string
	Marked      *bool
	Sealed      *bool
}

// DeleteVar removes the profile's own entry for the key. A fence of the key
// stays: a variable and its unset are removed separately.
type DeleteVar struct {
	Key string
}

// Fence hides a key the profile inherits. Fencing a key the profile defines
// is a Conflict.
type Fence struct {
	Key string
}

// Unfence removes the profile's unset of a key.
type Unfence struct {
	Key string
}

// Mark sets or clears the secret mark of a key. Marking an inherited key
// gives the profile an entry of its own, with the value and the comment it
// inherits.
type Mark struct {
	Key    string
	Marked bool
}

// ClearComment takes away the comment of a key the profile defines, and
// leaves the rest of its entry as it is. An empty Comment on SetVar means
// that the comment stays, so this is the one way to remove one. A key the
// profile does not define has no comment of its own to take.
type ClearComment struct {
	Key string
}

// SetExtends replaces the profile's parents; an empty list clears them. A
// chain that loops back to the profile is refused.
type SetExtends struct {
	Parents []model.ProfileName
}

// SetDescription replaces the profile's description.
type SetDescription struct {
	Text string
}

// Apply runs the changes in order and collects their notes. When a change
// fails, the draft is as it was before the call.
func (d *Draft) Apply(ctx *Context, changes ...Change) ([]Note, error) {
	work := d.clone()
	var notes []Note
	for _, c := range changes {
		added, err := c.apply(&work, ctx)
		if err != nil {
			return nil, err
		}
		notes = append(notes, added...)
	}
	*d = work
	return notes, nil
}

// Validate reports whether the profile can be saved as it stands: it holds
// something, and no key is both set and unset.
func (d *Draft) Validate(_ *Context) error {
	if d.Env.Len() == 0 && len(d.Extends) == 0 && len(d.Unset) == 0 {
		return fmt.Errorf("a profile needs at least one env var, an extends, or an unset")
	}
	for key := range d.Env.All() {
		if unsetHas(d.Unset, key) {
			return fmt.Errorf("profile %q both sets and unsets %q; keep one", d.Name, key)
		}
	}
	return nil
}

func (d *Draft) clone() Draft {
	return Draft{
		Name:        d.Name,
		Description: d.Description,
		Extends:     slices.Clone(d.Extends),
		Unset:       slices.Clone(d.Unset),
		Env:         d.Env.Clone(),
	}
}

// liftFence removes the unset of key, which a profile cannot keep next to its
// definition of the key.
func (d *Draft) liftFence(key string) []Note {
	if !unsetHas(d.Unset, key) {
		return nil
	}
	d.Unset = slices.DeleteFunc(d.Unset, func(u string) bool { return envname.Equal(u, key) })
	return []Note{{Kind: FenceLifted, Key: key}}
}

func unsetHas(unset []string, key string) bool {
	return envname.MatchesAny(unset, key)
}

// inherit looks the key up in what the copies below the profile hand it.
func (ctx *Context) inherit(d *Draft, key string) (Var, bool, error) {
	if ctx == nil || ctx.Inherited == nil {
		return Var{}, false, nil
	}
	in, err := ctx.Inherited(d)
	if err != nil || in == nil {
		return Var{}, false, err
	}
	v, ok := in.Vars.Get(key)
	return v, ok, nil
}

func (c SetVar) apply(d *Draft, ctx *Context) ([]Note, error) {
	key := strings.TrimSpace(c.Key)
	if !envname.Valid(key) {
		return nil, fmt.Errorf("invalid env key name %q", c.Key)
	}
	inherited, _, err := ctx.inherit(d, key)
	if err != nil {
		return nil, err
	}
	// The entry keeps what the profile already holds for the key and takes
	// the rest from the copy below: the profile's own choice is never replaced
	// by an inherited one, and an inherited secret is never opened by adding it.
	v, own := d.Env.Get(key)
	if !own {
		v = inherited
		v.Restriction = model.Restriction{}
	}
	if c.Restriction.Source != "" {
		v.Restriction = c.Restriction
	}
	v.Value = c.Value
	if c.Marked != nil {
		v.Marked = *c.Marked
	}
	if c.Sealed != nil {
		v.Sealed = *c.Sealed
	}
	if c.Comment != "" {
		v.Comment = c.Comment
	}
	d.Env.Set(key, v)
	return d.liftFence(key), nil
}

func (c DeleteVar) apply(d *Draft, _ *Context) ([]Note, error) {
	key := strings.TrimSpace(c.Key)
	if !d.Env.Has(key) {
		return nil, fmt.Errorf("%s does not define %s", d.Name, key)
	}
	d.Env.Delete(key)
	return nil, nil
}

func (c Fence) apply(d *Draft, _ *Context) ([]Note, error) {
	key := strings.TrimSpace(c.Key)
	if !envname.Valid(key) {
		return nil, fmt.Errorf("invalid env key name %q", c.Key)
	}
	if d.Env.Has(key) {
		return nil, &Conflict{Key: key}
	}
	if !unsetHas(d.Unset, key) {
		d.Unset = append(d.Unset, key)
	}
	return nil, nil
}

func (c Unfence) apply(d *Draft, _ *Context) ([]Note, error) {
	key := strings.TrimSpace(c.Key)
	if !envname.Valid(key) {
		return nil, fmt.Errorf("invalid env key name %q", c.Key)
	}
	if !unsetHas(d.Unset, key) {
		return nil, fmt.Errorf("%s does not unset %s", d.Name, key)
	}
	d.Unset = slices.DeleteFunc(d.Unset, func(u string) bool { return envname.Equal(u, key) })
	return nil, nil
}

func (c Mark) apply(d *Draft, ctx *Context) ([]Note, error) {
	key := strings.TrimSpace(c.Key)
	if !envname.Valid(key) {
		return nil, fmt.Errorf("invalid env key name %q", c.Key)
	}
	v, own := d.Env.Get(key)
	if !c.Marked {
		if !own {
			return nil, fmt.Errorf("%s does not define %s", d.Name, key)
		}
		v.Marked = false
		d.Env.Set(key, v)
		return nil, nil
	}
	if !own {
		inherited, inherits, err := ctx.inherit(d, key)
		if err != nil {
			return nil, err
		}
		if !inherits {
			return nil, fmt.Errorf("%s does not define %s", d.Name, key)
		}
		v = inherited
	}
	v.Marked = true
	d.Env.Set(key, v)
	return d.liftFence(key), nil
}

func (c ClearComment) apply(d *Draft, _ *Context) ([]Note, error) {
	key := strings.TrimSpace(c.Key)
	if !envname.Valid(key) {
		return nil, fmt.Errorf("invalid env key name %q", c.Key)
	}
	v, own := d.Env.Get(key)
	if !own {
		return nil, fmt.Errorf("%s does not define %s", d.Name, key)
	}
	if v.Comment == "" {
		return nil, nil
	}
	v.Comment = ""
	d.Env.Set(key, v)
	return nil, nil
}

func (c SetExtends) apply(d *Draft, ctx *Context) ([]Note, error) {
	parents := make([]model.ProfileName, 0, len(c.Parents))
	for _, p := range c.Parents {
		p = model.ProfileName(strings.TrimSpace(string(p)))
		if !model.ValidProfileName(string(p)) {
			return nil, fmt.Errorf("invalid profile name %q", p)
		}
		parents = append(parents, p)
	}
	if len(parents) > 0 && ctx != nil && ctx.Parents != nil {
		probe := *d
		probe.Extends = parents
		if _, err := ctx.Parents(&probe); err != nil {
			return nil, err
		}
	}
	d.Extends = parents
	return nil, nil
}

func (c SetDescription) apply(d *Draft, _ *Context) ([]Note, error) {
	d.Description = c.Text
	return nil, nil
}
