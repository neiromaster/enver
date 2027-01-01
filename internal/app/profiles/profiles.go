// Package profiles applies changes to a profile and writes the result. It is
// the one place a profile is written from a working copy: the rules come from
// the core, the file from the config writer, and between them sit the
// decisions that need both — where a write goes, whether anything changed,
// and what must be sealed before anything reaches the disk.
package profiles

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
)

// Sealer seals a value under the name of its key.
type Sealer interface {
	Seal(name, plain string) (string, error)
}

type DefaultChange uint8

const (
	KeepDefault DefaultChange = iota
	SetDefault
	ClearDefault
)

// Options are the caller's decisions about a write.
type Options struct {
	Version config.Version
	Default DefaultChange
	Replace config.Replace
	// Seal seals the marked values that are plaintext before they are
	// written.
	Seal bool
	// RequireSeal is Seal for a caller that must not write a secret in
	// plaintext: without a key able to seal, the write is refused.
	RequireSeal bool
	// Sealer is the key, its salt and its era; nil means there is no key.
	Sealer Sealer
	// Choose answers which of the files holding a profile a write goes to.
	// nil means there is no one to ask, and a profile both user layers hold
	// is refused.
	Choose workspace.Chooser
}

// Result is what a plan, or a write, found.
type Result struct {
	// Path is the file of the write; Layer is "global", "local" or "file".
	Path    string
	Layer   string
	Created bool
	// Changed reports a difference from the file. A plan that changes nothing
	// leaves the file alone when it is applied.
	Changed  bool
	Set      []string
	Removed  []string
	Unset    []string
	Unfenced []string
	Sealed   []string
	Notes    []change.Note
}

// Plan builds the working copy of profile name, applies the changes and
// counts the differences from the file. It writes nothing.
func Plan(ws *workspace.Workspace, name string, opts Options, changes ...change.Change) (Result, error) {
	p, err := plan(ws, name, opts, changes)
	if err != nil {
		return Result{}, err
	}
	return p.result, nil
}

// Apply does what Plan does and writes the result. A result that changes
// nothing leaves the file alone, its bytes and its modification time. A plan
// that fails writes nothing.
func Apply(ws *workspace.Workspace, name string, opts Options, changes ...change.Change) (Result, error) {
	p, err := plan(ws, name, opts, changes)
	if err != nil {
		return Result{}, err
	}
	return p.write(name)
}

// Save writes a working copy the caller changed itself, and does with it
// what Apply does: the checks a copy from outside has to pass, the count of
// what differs from the file, and the write — which a copy that changes
// nothing does not reach.
func Save(ws *workspace.Workspace, name string, opts Options, d change.Draft) (Result, error) {
	if d.Name != model.ProfileName(name) {
		return Result{}, fmt.Errorf("the working copy is of %q, not of %q", d.Name, name)
	}
	if err := d.Validate(nil); err != nil {
		return Result{}, err
	}
	l, err := locate(ws, name, opts)
	if err != nil {
		return Result{}, err
	}
	if err := newKeys(l.ctx, &d, l.before); err != nil {
		return Result{}, err
	}
	p, err := finish(d, l, nil, opts)
	if err != nil {
		return Result{}, err
	}
	return p.write(name)
}

// prepared is a plan with what the write needs: the profile as it will be
// written.
type prepared struct {
	version config.Version
	result  Result
	update  config.ProfileUpdate
}

func (p *prepared) write(name string) (Result, error) {
	if p.result.Changed {
		if err := p.update.WriteAt(p.result.Path, name, p.version); err != nil {
			return Result{}, err
		}
	}
	return p.result, nil
}

func plan(ws *workspace.Workspace, name string, opts Options, changes []change.Change) (*prepared, error) {
	l, err := locate(ws, name, opts)
	if err != nil {
		return nil, err
	}
	d := draftOf(name, l.before)
	notes, err := d.Apply(&l.ctx.Context, changes...)
	if err != nil {
		return nil, err
	}
	if err := newKeys(l.ctx, &d, l.before); err != nil {
		return nil, err
	}
	return finish(d, l, notes, opts)
}

// placed is a profile placed for a plan or a save: the file it goes to, what
// the file holds of it now, and the rule the plan and the save judge by.
type placed struct {
	version   config.Version
	path      string
	layer     string
	before    config.Profile
	existed   bool
	isDefault bool
	ctx       *editContext
}

// locate answers where a profile is written and what the file holds of it.
func locate(ws *workspace.Workspace, name string, opts Options) (*placed, error) {
	target, err := ws.TargetFor(name, opts.Choose)
	if err != nil {
		return nil, err
	}
	path := target.WriteTarget()
	cfg, version, err := config.ReadTargetAt(path, target.File != "", opts.Version)
	if err != nil {
		return nil, err
	}
	view, err := viewOf(ws)
	if err != nil {
		return nil, err
	}
	before, existed := cfg.Profiles[name]
	return &placed{
		version:   version,
		path:      path,
		layer:     target.TargetLayer(),
		before:    before,
		existed:   existed,
		isDefault: cfg.Default == name,
		ctx:       contextOf(view, config.KindOf(target.TargetLayer()), name),
	}, nil
}

// finish counts what the working copy says that the file does not, and builds
// the profile as the write will lay it out.
//
// A value sealed on the way is a change of the file as much as another value
// is: the file holds it in plaintext, and would go on holding it so if the
// count looked at the copy alone.
func finish(d change.Draft, l *placed, notes []change.Note, opts Options) (*prepared, error) {
	before, existed := l.before, l.existed
	sealed, profile, err := written(d, opts)
	if err != nil {
		return nil, err
	}
	update := config.ProfileUpdate{
		SetDefault:   opts.Default == SetDefault && !l.isDefault,
		ClearDefault: opts.Default == ClearDefault && l.isDefault,
		Replace:      opts.Replace,
	}
	if !existed || len(sealed) > 0 || !sameProfile(d, before) {
		update.Profile = &profile
	}
	return &prepared{
		version: l.version,
		result: Result{
			Path:     l.path,
			Layer:    l.layer,
			Created:  !existed,
			Changed:  update.Profile != nil || update.SetDefault || update.ClearDefault,
			Set:      setKeys(d, before),
			Removed:  removedKeys(d, before),
			Unset:    addedNames(d.Unset, before.Unset),
			Unfenced: addedNames(before.Unset, d.Unset),
			Sealed:   sealed,
			Notes:    notes,
		},
		update: update,
	}, nil
}

// setKeys lists, sorted, the keys the working copy added or gave another
// value. A key repeated as the file holds it is not among them.
func setKeys(d change.Draft, before config.Profile) []string {
	var out []string
	for key, v := range d.Env.All() {
		if old, had := envname.Get(before.Env, key); !had || old != v.Value {
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out
}

// removedKeys lists, sorted, the keys the file held and the working copy no
// longer does.
func removedKeys(d change.Draft, before config.Profile) []string {
	var out []string
	for key := range before.Env {
		if !d.Env.Has(key) {
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out
}

// addedNames lists the names of a that b does not hold, in the order of a.
func addedNames(a, b []string) []string {
	var out []string
	for _, n := range a {
		if !envname.MatchesAny(b, n) {
			out = append(out, n)
		}
	}
	return out
}

// viewOf loads the view the plan is built against, without repeating the
// advisories: the command that called has reported them already, and a plan
// may be built many times for one screen.
//
// A layer the load skipped as untrusted makes the plan impossible. The view
// would then not show what a profile inherits, and a value taken over from a
// parent in that layer would lose the fact that it is sealed at rest — and
// be written in plaintext without anyone knowing. The refusal is the one the
// write to that file gives, so there is one thing to do about it.
func viewOf(ws *workspace.Workspace) (config.StackView, error) {
	silent := ws.Opts
	silent.Warn = nil
	view, err := app.LoadStack(silent)
	if err != nil {
		return config.StackView{}, err
	}
	if view.TrustNotice != "" {
		return config.StackView{}, &config.UntrustedError{Path: store.LocalPath()}
	}
	return view, nil
}

// written is the profile as the file will hold it, and the keys that were
// sealed on the way.
//
// Two things ask for a value to be sealed, and only the first is not up to
// the caller. A value the file stores encrypted is never written in
// plaintext: it is sealed when a key can seal, and without one the write is
// refused before anything is touched. A marked value in plaintext is sealed
// because the caller asked (Seal, or RequireSeal, which asks and refuses at
// once); without a key, Seal leaves it as it stands and RequireSeal refuses.
func written(d change.Draft, opts Options) ([]string, config.Profile, error) {
	seal := opts.Seal || opts.RequireSeal
	var mustSeal []string
	var mustRefuse bool
	values := map[string]string{}
	for key, v := range d.Env.All() {
		values[key] = v.Value
		if crypto.IsEncrypted(v.Value) {
			continue
		}
		switch {
		case v.Sealed:
			mustSeal = append(mustSeal, key)
			mustRefuse = true
		case seal && v.Marked:
			mustSeal = append(mustSeal, key)
			mustRefuse = mustRefuse || opts.RequireSeal
		}
	}
	// Every key that would be left unsealed is named, so the refusal says
	// all of them at once and the caller does not meet them one by one.
	if opts.Sealer == nil {
		if mustRefuse {
			return nil, config.Profile{}, errNoKey(mustSeal...)
		}
		mustSeal = nil
	}
	var sealed []string
	for _, key := range mustSeal {
		sealedValue, err := opts.Sealer.Seal(key, values[key])
		if err != nil {
			// The sealer knows why its key cannot seal, and its words are the
			// ones the shell has always printed.
			return nil, config.Profile{}, err
		}
		values[key] = sealedValue
		sealed = append(sealed, key)
	}
	p := config.Profile{
		Extends:  extendsOf(d.Extends),
		Unset:    slices.Clone(d.Unset),
		Env:      values,
		Marked:   map[string]bool{},
		Comments: map[string]string{},
	}
	for key, v := range d.Env.All() {
		if r := v.Restriction; r.Source != "" {
			if config.DangerousKey(key) && (r.ApprovedKey != key || r.ApprovedSource != r.Source) {
				return nil, config.Profile{}, fmt.Errorf("restricted key %s lacks approval", key)
			}
			if p.Restrictions == nil {
				p.Restrictions = map[string]model.Restriction{}
			}
			p.Restrictions[key] = r
		}
		if v.Marked {
			envname.Set(p.Marked, key, true)
		}
		if v.Comment != "" {
			envname.Set(p.Comments, key, v.Comment)
		}
	}
	return sealed, p, nil
}

// errNoKey refuses to write keys in plaintext, and carries the next step of
// a missing key: the ways to bring one are the same to read and to seal.
func errNoKey(keys ...string) error {
	return apperr.New(apperr.Key, fmt.Sprintf("refusing to write %s in plaintext: no key is available", strings.Join(keys, ", "))).WithHint(apperr.Hint{Text: app.NoKeyHint})
}
