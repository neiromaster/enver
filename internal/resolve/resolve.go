// Package resolve computes a profile's environment from a stack of config
// documents, with the provenance of every value and every unset.
//
// The rule: a name stands for all of its copies across the layers. A key is
// looked up in those copies from the top layer down, and the first mention —
// a value or an unset — decides. Only when no copy mentions the key do the
// parents count: the extends lists of all copies, taken from the bottom copy
// up, with a repeated name keeping its topmost place. A later parent beats an
// earlier one, and a parent's unset hides the key only within that parent's
// own subtree, never a sibling's value. Profiles composed on the command line
// combine the same way as parents.
//
// Resolve neither decrypts nor interpolates values; the caller does.
package resolve

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/model"
)

// LayerKind says where a document sits in the stack.
type LayerKind int

const (
	// Remote is pulled content, projected into its record's namespace.
	Remote LayerKind = iota
	// Global is the user's config file.
	Global
	// Local is the project's .enver.yaml.
	Local
	// File is the single file named by --file.
	File
)

func (k LayerKind) String() string {
	switch k {
	case Remote:
		return "remote"
	case Global:
		return "global"
	case Local:
		return "local"
	case File:
		return "file"
	}
	return fmt.Sprintf("LayerKind(%d)", int(k))
}

// Layer is one document in the stack. Record names the remote record for a
// Remote layer and is empty otherwise; Path is where the document was read
// from, for messages.
type Layer struct {
	Kind   LayerKind
	Record string
	Doc    model.Document
	Path   string
}

// Stack is the documents of one view, bottom to top: remote content first,
// then global and local (or the --file document).
type Stack []Layer

// Source names the copy of a profile a value or an unset came from.
type Source struct {
	Profile model.ProfileName
	Layer   LayerKind
	Record  string
}

func (s Source) String() string {
	if s.Layer == Remote {
		return fmt.Sprintf("%s (remote:%s)", s.Profile, s.Record)
	}
	return fmt.Sprintf("%s (%s)", s.Profile, s.Layer)
}

// Requirement is one variable a composition requires through requires:, in
// the spelling the profile declared, with the profile that declared it.
type Requirement struct {
	Name    string
	Secret  bool
	Profile model.ProfileName
}

// Resolved is the outcome of a resolve. Env holds the live variables; Sources
// names, for each of them, the copy that set the winning value; Unsets names,
// for each variable deliberately absent, the copy whose unset removed it — a
// key is never in both. Chain lists the profiles taking part, each profile
// before its parents. Copies lists, for every profile in Chain, its copies from
// the top layer down. Requires lists every variable a profile in Chain requires,
// first declaration winning, each naming the profile that declared it.
type Resolved struct {
	Env      envmap.Map[model.EnvEntry]
	Sources  envmap.Map[Source]
	Unsets   envmap.Map[Source]
	Chain    []model.ProfileName
	Copies   map[model.ProfileName][]Source
	Requires []Requirement
}

// ErrCycle marks an extends chain that loops back on itself. A cycle is a
// problem in the configuration, so it carries that exit class.
var ErrCycle = apperr.New(apperr.Config, "extends cycle")

// NotFoundError reports a profile no layer defines. By names the profile whose
// extends referred to it; it is empty for a name the caller asked for.
type NotFoundError struct {
	Name model.ProfileName
	By   model.ProfileName
}

// ExitCode names the class of this refusal: a profile that is not there is a
// problem in the configuration.
func (e *NotFoundError) ExitCode() int { return int(apperr.Config) }

func (e *NotFoundError) Error() string {
	if e.By != "" {
		return fmt.Sprintf("profile %q not found (extended by %q)", e.Name, e.By)
	}
	return fmt.Sprintf("profile %q not found", e.Name)
}

// Has reports whether any layer defines name.
func (s Stack) Has(name model.ProfileName) bool {
	for _, l := range s {
		if _, ok := l.Doc.Profiles[name]; ok {
			return true
		}
	}
	return false
}

// Copies returns the layers that define name, top layer first.
func (s Stack) Copies(name model.ProfileName) []Layer {
	var out []Layer
	for i := len(s) - 1; i >= 0; i-- {
		if _, ok := s[i].Doc.Profiles[name]; ok {
			out = append(out, s[i])
		}
	}
	return out
}

// Parents returns the parents name resolves through: the extends of every
// copy from the bottom layer up, a repeated name keeping its topmost place.
func (s Stack) Parents(name model.ProfileName) []model.ProfileName {
	r := resolver{stack: s}
	return parents(r.copies(name))
}

// Requires returns the variables name's copies declare in requires:, the
// topmost copy's mention deciding a name's secret mark; a name repeated across
// copies is listed once.
func (s Stack) Requires(name model.ProfileName) []model.Requirement {
	var out []model.Requirement
	var seen envmap.Map[bool]
	for _, l := range s.Copies(name) {
		for _, req := range l.Doc.Profiles[name].Requires {
			if seen.Has(req.Name) {
				continue
			}
			seen.Set(req.Name, true)
			out = append(out, req)
		}
	}
	return out
}

// Own returns the variables name sets itself: the keys whose first mention
// among its copies, from the top layer down, is a value rather than an unset.
func (s Stack) Own(name model.ProfileName) envmap.Map[model.EnvEntry] {
	var own envmap.Map[model.EnvEntry]
	var decided envmap.Map[struct{}]
	for _, l := range s.Copies(name) {
		p := l.Doc.Profiles[name]
		for k, e := range p.Env.All() {
			if !decided.Has(k) {
				decided.Set(k, struct{}{})
				own.Set(k, e)
			}
		}
		for _, u := range p.Unset {
			decided.Set(u, struct{}{})
		}
	}
	return own
}

// Flatten returns one copy of name that, alone in a layer, resolves exactly
// as all its copies do in s: the values and unsets that are each key's first
// mention from the top layer down, and the parents in the order the copies
// give them.
func (s Stack) Flatten(name model.ProfileName) model.Profile {
	var out model.Profile
	var decided envmap.Map[string]
	for _, l := range s.Copies(name) {
		p := l.Doc.Profiles[name]
		if out.Description == "" {
			out.Description = p.Description
		}
		for k, e := range p.Env.All() {
			winner, seen := decided.Get(k)
			if !seen {
				decided.Set(k, k)
				out.Env.Set(k, e)
				continue
			}
			// A value written without a comment keeps the comment of the
			// value it replaces, as resolution folds it.
			if top, ok := out.Env.Get(k); ok && top.Comment == "" && e.Comment != "" {
				top.Comment = e.Comment
				out.Env.Set(winner, top)
			}
		}
		for _, u := range p.Unset {
			if !decided.Has(u) {
				decided.Set(u, u)
				out.Unset = append(out.Unset, u)
			}
		}
	}
	out.Extends = s.Parents(name)
	out.Requires = s.Requires(name)
	return out
}

// Without returns the stack with the copy of name in every layer of the given
// kind left out, as if those layers did not declare it — the view underneath a
// copy, for showing what an edit of that copy overrides. s is not modified.
func (s Stack) Without(kind LayerKind, name model.ProfileName) Stack {
	out := slices.Clone(s)
	for i, l := range out {
		if l.Kind == kind {
			out[i].Doc.Profiles = withoutProfile(l.Doc.Profiles, name)
		}
	}
	return out
}

// Under returns the stack with name's copies left out of the topmost layer of
// the given kind and of every layer above it — what an edit of that layer's
// copy sits on, since a copy above it would only hide the edit. A stack with
// no layer of that kind is returned whole. s is not modified.
func (s Stack) Under(kind LayerKind, name model.ProfileName) Stack {
	from := s.top(kind)
	if from < 0 {
		return slices.Clone(s)
	}
	out := slices.Clone(s)
	for i := from; i < len(out); i++ {
		out[i].Doc.Profiles = withoutProfile(out[i].Doc.Profiles, name)
	}
	return out
}

// WithCopy returns the stack with p as name's copy in the topmost layer of the
// given kind, replacing any copy that layer holds. A stack with no layer of
// that kind gains an empty one on top to hold the copy — the file a write
// would create. s is not modified.
func (s Stack) WithCopy(kind LayerKind, name model.ProfileName, p model.Profile) Stack {
	out := slices.Clone(s)
	at := out.top(kind)
	if at < 0 {
		out = append(out, Layer{Kind: kind})
		at = len(out) - 1
	}
	profiles := make(map[model.ProfileName]model.Profile, len(out[at].Doc.Profiles)+1)
	for n, q := range out[at].Doc.Profiles {
		profiles[n] = q
	}
	profiles[name] = p
	out[at].Doc.Profiles = profiles
	return out
}

// top is the index of the topmost layer of the given kind, -1 when none.
func (s Stack) top(kind LayerKind) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i].Kind == kind {
			return i
		}
	}
	return -1
}

// withoutProfile returns profiles without name, sharing nothing with the input
// when it has to drop something.
func withoutProfile(profiles map[model.ProfileName]model.Profile, name model.ProfileName) map[model.ProfileName]model.Profile {
	if _, ok := profiles[name]; !ok {
		return profiles
	}
	out := make(map[model.ProfileName]model.Profile, len(profiles)-1)
	for n, p := range profiles {
		if n != name {
			out[n] = p
		}
	}
	return out
}

// Resolve resolves one profile, or composes several: the composition behaves
// like an unnamed profile that extends the names in order.
func (s Stack) Resolve(names ...model.ProfileName) (Resolved, error) {
	if len(names) == 0 {
		return Resolved{}, errors.New("no profile to resolve")
	}
	r := resolver{stack: s, memo: map[model.ProfileName]*fold{}, onPath: map[model.ProfileName]bool{}}
	var f *fold
	var err error
	if len(names) == 1 {
		f, err = r.profile(names[0], "")
	} else {
		f, err = r.siblings(names, "")
	}
	if err != nil {
		return Resolved{}, err
	}
	out := Resolved{Env: f.env, Sources: f.sources, Unsets: f.unsets, Copies: map[model.ProfileName][]Source{}}
	seen := map[model.ProfileName]bool{}
	for _, n := range names {
		out.Chain = r.chain(n, seen, out.Chain)
	}
	for _, n := range out.Chain {
		for _, l := range s.Copies(n) {
			out.Copies[n] = append(out.Copies[n], Source{Profile: n, Layer: l.Kind, Record: l.Record})
		}
	}
	var required envmap.Map[bool]
	for _, n := range out.Chain {
		for _, req := range s.Requires(n) {
			if required.Has(req.Name) {
				continue
			}
			required.Set(req.Name, true)
			out.Requires = append(out.Requires, Requirement{Name: req.Name, Secret: req.Secret, Profile: n})
		}
	}
	return out, nil
}

type fold struct {
	env     envmap.Map[model.EnvEntry]
	sources envmap.Map[Source]
	unsets  envmap.Map[Source]
}

type resolver struct {
	stack  Stack
	memo   map[model.ProfileName]*fold
	path   []model.ProfileName
	onPath map[model.ProfileName]bool
}

type copyOf struct {
	profile model.Profile
	source  Source
}

// copies returns name's copies from the bottom layer up.
func (r *resolver) copies(name model.ProfileName) []copyOf {
	var out []copyOf
	for _, l := range r.stack {
		if p, ok := l.Doc.Profiles[name]; ok {
			out = append(out, copyOf{p, Source{Profile: name, Layer: l.Kind, Record: l.Record}})
		}
	}
	return out
}

// parents is the extends of every copy, bottom copy first, a repeated name
// keeping only its last (topmost) place.
func parents(copies []copyOf) []model.ProfileName {
	var all []model.ProfileName
	for _, c := range copies {
		all = append(all, c.profile.Extends...)
	}
	var out []model.ProfileName
	for i, n := range all {
		if !slices.Contains(all[i+1:], n) {
			out = append(out, n)
		}
	}
	return out
}

// profile resolves name. The result depends on name alone, so it is memoized
// for the profiles a diamond reaches twice; callers must not modify it.
func (r *resolver) profile(name, by model.ProfileName) (*fold, error) {
	if f, ok := r.memo[name]; ok {
		return f, nil
	}
	if r.onPath[name] {
		i := slices.Index(r.path, name)
		loop := append(slices.Clone(r.path[i:]), name)
		parts := make([]string, len(loop))
		for j, n := range loop {
			parts[j] = string(n)
		}
		return nil, fmt.Errorf("%w: %s", ErrCycle, strings.Join(parts, " -> "))
	}
	copies := r.copies(name)
	if len(copies) == 0 {
		return nil, &NotFoundError{Name: name, By: by}
	}
	r.path = append(r.path, name)
	r.onPath[name] = true
	f, err := r.siblings(parents(copies), name)
	r.path = r.path[:len(r.path)-1]
	delete(r.onPath, name)
	if err != nil {
		return nil, err
	}
	// Applying the copies bottom-up leaves each key with its topmost mention:
	// the first one a top-down search would meet.
	for _, c := range copies {
		for k, e := range c.profile.Env.All() {
			f.set(k, e, c.source)
		}
		for _, u := range c.profile.Unset {
			f.unset(u, c.source)
		}
	}
	r.memo[name] = f
	return f, nil
}

// siblings folds profiles that sit side by side — one profile's parents, or a
// composition: a later one beats an earlier one, and an unset in one never
// removes another's value. The result is a fresh fold the caller may modify.
func (r *resolver) siblings(list []model.ProfileName, by model.ProfileName) (*fold, error) {
	out := &fold{}
	for _, n := range list {
		f, err := r.profile(n, by)
		if err != nil {
			return nil, err
		}
		for k, e := range f.env.All() {
			src, _ := f.sources.Get(k)
			out.set(k, e, src)
		}
		for k, src := range f.unsets.All() {
			if !out.env.Has(k) {
				out.unsets.Set(k, src)
			}
		}
	}
	return out, nil
}

// set makes e the value of k. A value written without a comment keeps the
// comment of the value it replaces.
func (f *fold) set(k string, e model.EnvEntry, src Source) {
	if prev, ok := f.env.Get(k); ok && e.Comment == "" {
		e.Comment = prev.Comment
	}
	f.env.Set(k, e)
	f.sources.Set(k, src)
	f.unsets.Delete(k)
}

func (f *fold) unset(k string, src Source) {
	f.env.Delete(k)
	f.sources.Delete(k)
	f.unsets.Set(k, src)
}

// chain appends name and then its parents, depth first, skipping names already
// seen. It runs after a successful resolve, so every name exists and there is
// no cycle.
func (r *resolver) chain(name model.ProfileName, seen map[model.ProfileName]bool, out []model.ProfileName) []model.ProfileName {
	if seen[name] {
		return out
	}
	seen[name] = true
	out = append(out, name)
	for _, p := range parents(r.copies(name)) {
		out = r.chain(p, seen, out)
	}
	return out
}
