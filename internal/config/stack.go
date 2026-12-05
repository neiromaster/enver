package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/project"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

// StackView is the stack of documents one invocation reads, with the remote
// store the remote layers came from and the load-time advisories.
type StackView struct {
	Stack    resolve.Stack
	Store    store.Remotes
	Warnings []string
}

// LoadStack reads the documents of the view: the global config and the local
// .enver.yaml (unless useLocal is false), or the one file under --file when
// filePath is set, over the stored content of every record those files
// declare. Each remote record contributes its content and, recursively, the
// children that content declares, parent first and siblings in sorted order,
// each projected into its namespace. The advisories are the merged load's.
func LoadStack(globalOverride string, useLocal bool, filePath string) (StackView, error) {
	var user []resolve.Layer
	var rs store.Remotes
	if filePath != "" {
		l, err := readLayer(resolve.File, filePath)
		if err != nil {
			return StackView{}, err
		}
		user = []resolve.Layer{l}
		rs = store.FileRemotes(filePath)
	} else {
		l, err := readLayer(resolve.Global, store.GlobalPath(globalOverride))
		if err != nil {
			return StackView{}, err
		}
		user = []resolve.Layer{l}
		if useLocal {
			for _, p := range findLocal() {
				l, err := readLayer(resolve.Local, p)
				if err != nil {
					return StackView{}, err
				}
				user = append(user, l)
			}
		}
		rs = store.DefaultRemotes()
	}
	records := map[string]RemoteRecord{}
	for _, l := range user {
		for name, r := range l.Doc.Remotes {
			records[string(name)] = RemoteRecord{URL: r.URL, Ref: r.Ref, NoPrefix: r.NoPrefix}
		}
	}
	// The current composition supplies the advisories and refuses content it
	// cannot use, so both views report a remote store alike.
	_, skipped, err := RemoteLayers(rs, records)
	if err != nil {
		return StackView{}, err
	}
	var stack resolve.Stack
	for _, name := range slices.Sorted(maps.Keys(records)) {
		prefix := name
		if records[name].NoPrefix {
			prefix = ""
		}
		layers, err := composeStack(rs, name, prefix, 1)
		if err != nil {
			return StackView{}, err
		}
		stack = append(stack, layers...)
	}
	stack = append(stack, user...)
	warnings := slices.Concat(skipped, orphanWarnings(rs, records), remoteWarnings(rs, records))
	return StackView{Stack: stack, Store: rs, Warnings: warnings}, nil
}

func readLayer(kind resolve.LayerKind, path string) (resolve.Layer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return resolve.Layer{Kind: kind, Path: path}, nil
		}
		return resolve.Layer{}, fmt.Errorf("read %s: %w", path, err)
	}
	doc, err := model.Decode(data, path)
	if err != nil {
		return resolve.Layer{}, err
	}
	return resolve.Layer{Kind: kind, Doc: doc, Path: path}, nil
}

// composeStack loads one record's stored content and the subtree its remotes
// section declares. Content that is missing or unreadable contributes nothing;
// RemoteLayers has already reported it.
func composeStack(rs store.Remotes, path, prefix string, depth int) ([]resolve.Layer, error) {
	if depth > MaxRemoteDepth {
		return nil, nil
	}
	data, err := os.ReadFile(rs.ContentPath(path))
	if err != nil {
		return nil, nil
	}
	doc, err := model.DecodeRemote(data, "stored content")
	if err != nil {
		return nil, fmt.Errorf("remote %q: %w", path, err)
	}
	projected, err := project.Document(doc, prefix)
	if err != nil {
		return nil, fmt.Errorf("remote %q: %w", path, err)
	}
	layers := []resolve.Layer{{Kind: resolve.Remote, Record: path, Doc: projected, Path: rs.ContentPath(path)}}
	for _, child := range slices.Sorted(maps.Keys(doc.Remotes)) {
		childPrefix := prefix
		if !doc.Remotes[child].NoPrefix {
			childPrefix = string(child)
			if prefix != "" {
				childPrefix = prefix + "/" + string(child)
			}
		}
		sub, err := composeStack(rs, path+"/"+string(child), childPrefix, depth+1)
		if err != nil {
			return nil, err
		}
		layers = append(layers, sub...)
	}
	return layers, nil
}

// Default is the default profile the view names: the topmost user file that
// sets one. Remote content never sets the default.
func (v StackView) Default() string {
	for i := len(v.Stack) - 1; i >= 0; i-- {
		if l := v.Stack[i]; l.Kind != resolve.Remote && l.Doc.Default != "" {
			return string(l.Doc.Default)
		}
	}
	return ""
}

// Records returns the remote records the user files declare, a higher file
// replacing a lower one's record of the same name.
func (v StackView) Records() map[string]RemoteRecord {
	out := map[string]RemoteRecord{}
	for _, l := range v.Stack {
		if l.Kind == resolve.Remote {
			continue
		}
		for name, r := range l.Doc.Remotes {
			out[string(name)] = RemoteRecord{URL: r.URL, Ref: r.Ref, NoPrefix: r.NoPrefix}
		}
	}
	return out
}

// ProfileNames returns every profile name the view defines, sorted.
func (v StackView) ProfileNames() []string {
	set := map[string]bool{}
	for _, l := range v.Stack {
		for n := range l.Doc.Profiles {
			set[string(n)] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// Has reports whether any layer of the view defines name.
func (v StackView) Has(name string) bool {
	return v.Stack.Has(model.ProfileName(name))
}

// Resolve resolves a profile or a composition and converts the outcome to the
// shape the read commands render. A missing profile is reported with the
// current suggestions and pull hint; a cycle keeps ErrExtendsCycle as its
// cause.
func (v StackView) Resolve(names []string) (Resolved, error) {
	call := make([]model.ProfileName, len(names))
	for i, n := range names {
		call[i] = model.ProfileName(n)
	}
	r, err := v.Stack.Resolve(call...)
	if err != nil {
		var nf *resolve.NotFoundError
		switch {
		case errors.As(err, &nf):
			return Resolved{}, v.notFound(string(nf.Name))
		case errors.Is(err, resolve.ErrCycle):
			return Resolved{}, fmt.Errorf("%w%s", ErrExtendsCycle, err.Error()[len(resolve.ErrCycle.Error()):])
		}
		return Resolved{}, err
	}
	out := Resolved{
		Env:      make(map[string]string, r.Env.Len()),
		Comments: map[string]string{},
		Sources:  make(map[string]Source, r.Sources.Len()),
		Unsets:   make(map[string]Source, r.Unsets.Len()),
	}
	for k, e := range r.Env.All() {
		out.Env[k] = e.Value
		if e.Comment != "" {
			out.Comments[k] = e.Comment
		}
		if e.Marked {
			if out.Marked == nil {
				out.Marked = map[string]bool{}
			}
			out.Marked[k] = true
		}
	}
	for k, src := range r.Sources.All() {
		out.Sources[k] = Source{Profile: string(src.Profile), Layer: layerLabel(src)}
	}
	for k, src := range r.Unsets.All() {
		out.Unsets[k] = Source{Profile: string(src.Profile), Layer: layerLabel(src)}
	}
	for _, n := range r.Chain {
		out.Chain = append(out.Chain, string(n))
	}
	return out, nil
}

func (v StackView) notFound(name string) error {
	view := Config{Profiles: map[string]Profile{}, Remotes: v.Records(), Store: v.Store}
	for _, n := range v.ProfileNames() {
		view.Profiles[n] = Profile{}
	}
	return view.profileNotFound(name)
}

// layerLabel names a source's layer the way provenance has always read.
func layerLabel(src resolve.Source) string {
	switch src.Layer {
	case resolve.Remote:
		return RemoteLayer(src.Record)
	case resolve.Local:
		return LayerLocal
	case resolve.File:
		return LayerFile
	}
	return LayerGlobal
}

// Layer is the provenance label of name's topmost copy — the layer a reader
// sees the profile come from — or "" when no layer defines it.
func (v StackView) Layer(name string) string {
	copies := v.Stack.Copies(model.ProfileName(name))
	if len(copies) == 0 {
		return ""
	}
	return layerLabel(resolve.Source{Layer: copies[0].Kind, Record: copies[0].Record})
}

// RecordVisible reports whether target declares the record a remote-projected
// name resolves through, exactly as the view does; see RemoteRecordVisible.
func (v StackView) RecordVisible(target Config, name string) bool {
	record, ok := RemoteName(v.Layer(name))
	if !ok {
		return true
	}
	top, _, _ := strings.Cut(record, "/")
	effective, ok := v.Records()[top]
	if !ok {
		return false
	}
	declared, ok := target.Remotes[top]
	return ok && declared == effective
}

// Parents returns the parents name resolves through, as names.
func (v StackView) Parents(name string) []string {
	var out []string
	for _, p := range v.Stack.Parents(model.ProfileName(name)) {
		out = append(out, string(p))
	}
	return out
}

// OwnVars counts the variables name sets itself, after its copies' unsets.
func (v StackView) OwnVars(name string) int {
	return v.Stack.Own(model.ProfileName(name)).Len()
}

// OwnKeys returns the variables name sets itself, after its copies' unsets.
func (v StackView) OwnKeys(name string) []string {
	return v.Stack.Own(model.ProfileName(name)).Keys()
}

// KindOf maps a user layer's label — LayerGlobal, LayerLocal or LayerFile — to
// the kind of its layer in the stack. Any other label is the global kind.
func KindOf(label string) resolve.LayerKind {
	switch label {
	case LayerLocal:
		return resolve.Local
	case LayerFile:
		return resolve.File
	}
	return resolve.Global
}

// Under returns the view with name's copy in the target layer, and every copy
// above it, left out: what an edit of that copy overrides.
func (v StackView) Under(target resolve.LayerKind, name string) StackView {
	v.Stack = v.Stack.Under(target, model.ProfileName(name))
	return v
}

// Probe returns the view an uncommitted working copy of name would resolve
// in: p stands in for the target layer's copy, and the copies above it, which
// would only hide the edit, are left out. The copies below stay, so a profile
// still resolves over what it overrides — except, for a global copy, a remote
// copy whose record the global file does not declare: outside this directory
// the global copy overrides nothing there, so it must not preview as if it did.
func (v StackView) Probe(target resolve.LayerKind, name string, p Profile) StackView {
	pn := model.ProfileName(name)
	stack := v.Stack.Under(target, pn)
	if target == resolve.Global {
		stack = slices.Clone(stack)
		var global model.Document
		for _, l := range stack {
			if l.Kind == resolve.Global {
				global = l.Doc
			}
		}
		records := v.Records()
		for i, l := range stack {
			if l.Kind != resolve.Remote {
				continue
			}
			top, _, _ := strings.Cut(l.Record, "/")
			declared, ok := global.Remotes[model.RecordName(top)]
			if !ok || records[top] != (RemoteRecord{URL: declared.URL, Ref: declared.Ref, NoPrefix: declared.NoPrefix}) {
				stack[i].Doc.Profiles = withoutProfile(l.Doc.Profiles, pn)
			}
		}
	}
	v.Stack = stack.WithCopy(target, pn, p.Model())
	return v
}

// withoutProfile returns profiles without name, copying only when it must.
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

// ExtendedBy returns the profiles that name a parent in any of their copies,
// sorted.
func (v StackView) ExtendedBy(name string) []string {
	var out []string
	for _, n := range v.ProfileNames() {
		if slices.Contains(v.Parents(n), name) {
			out = append(out, n)
		}
	}
	return out
}

// Model converts a profile to the document model: the env in sorted key order
// with each key's mark and comment, the parents and unsets as written.
func (p Profile) Model() model.Profile {
	out := model.Profile{Unset: slices.Clone(p.Unset)}
	for _, n := range p.Extends {
		out.Extends = append(out.Extends, model.ProfileName(n))
	}
	for _, k := range slices.Sorted(maps.Keys(p.Env)) {
		marked, _ := envname.Get(p.Marked, k)
		comment, _ := envname.Get(p.Comments, k)
		out.Env.Set(k, model.EnvEntry{Value: p.Env[k], Marked: marked, Comment: comment})
	}
	return out
}

// Model converts a decoded file to the document model, so a file a write has
// in hand can stand as a layer of a stack.
func (c Config) Model() model.Document {
	doc := model.Document{Default: model.ProfileName(c.Default)}
	for n, p := range c.Profiles {
		if doc.Profiles == nil {
			doc.Profiles = map[model.ProfileName]model.Profile{}
		}
		doc.Profiles[model.ProfileName(n)] = p.Model()
	}
	for n, r := range c.Remotes {
		if doc.Remotes == nil {
			doc.Remotes = map[model.RecordName]model.Record{}
		}
		doc.Remotes[model.RecordName(n)] = model.Record{URL: r.URL, Ref: r.Ref, NoPrefix: r.NoPrefix}
	}
	return doc
}

// MarksForWrite answers the secret-mark question for a caller writing keys into
// profile, where the writers cannot see the ancestry themselves: the
// profile's topmost copy decides first — an unmarked own entry outranks an
// inherited mark, exactly as resolution folds it — the resolution supplies the
// keys that copy does not define, and a key marked nowhere is false. The result
// is non-nil and covers every requested key, so a writer takes it as
// authoritative, which is why a profile the view cannot resolve (cycle,
// dangling parent, unknown name) is no mark rather than an error.
func (v StackView) MarksForWrite(profile string, keys []string) map[string]bool {
	var own model.Profile
	if copies := v.Stack.Copies(model.ProfileName(profile)); len(copies) > 0 {
		own = copies[0].Doc.Profiles[model.ProfileName(profile)]
	}
	var chain map[string]bool
	if slices.ContainsFunc(keys, func(k string) bool { return !own.Env.Has(k) }) {
		if r, err := v.Resolve([]string{profile}); err == nil {
			chain = r.Marked
		}
	}
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		if e, ok := own.Env.Get(k); ok {
			out[k] = e.Marked
			continue
		}
		out[k], _ = envname.Get(chain, k)
	}
	return out
}

// profileFromModel converts a document-model profile back to the shape the
// writers take.
func profileFromModel(p model.Profile) Profile {
	out := Profile{Unset: slices.Clone(p.Unset)}
	for _, n := range p.Extends {
		out.Extends = append(out.Extends, string(n))
	}
	for k, e := range p.Env.All() {
		if out.Env == nil {
			out.Env = map[string]string{}
		}
		out.Env[k] = e.Value
		if e.Comment != "" {
			if out.Comments == nil {
				out.Comments = map[string]string{}
			}
			out.Comments[k] = e.Comment
		}
		if e.Marked {
			if out.Marked == nil {
				out.Marked = map[string]bool{}
			}
			out.Marked[k] = true
		}
	}
	return out
}
