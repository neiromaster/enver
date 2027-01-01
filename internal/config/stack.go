package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/project"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

// Warning is one load-time advisory: the fact, and what to do about it when
// there is one thing to do. A re-pull is a command; a removal or a repair is a
// sentence. An advisory with no next step is a fact alone.
type Warning struct {
	LegacyCache bool
	Text        string
	Hint        apperr.Hint
}

// StackView is the stack of documents one invocation reads, with the remote
// store the remote layers came from and the load-time advisories.
type StackView struct {
	remoteStates map[string]RemoteState
	unpulled     []string
	Stack        resolve.Stack
	Store        store.Remotes
	Warnings     []Warning
	// TrustNotice is what to print when the local file was skipped as
	// untrusted without a question: the fact, and the next step. Both are
	// zero otherwise.
	TrustNotice string
	TrustHint   apperr.Hint
	// Ignored holds the local file a load skipped as untrusted, decoded, so
	// a profile only it defines can point at enver allow.
	Ignored []resolve.Layer
}

// LoadOptions selects the documents of a view; see LoadStack. Ask, when set,
// is asked about an untrusted local file instead of skipping it — only a
// terminal session that may prompt sets it.
type LoadOptions struct {
	GlobalOverride string
	UseLocal       bool
	FilePath       string
	Ask            TrustAsk
}

// LoadStack reads the documents of the view: the global config and the local
// .enver.yaml (unless useLocal is false), or the one file under --file when
// filePath is set, over the stored content of every record those files
// declare. Each remote record contributes its content and, recursively, the
// children that content declares, parent first and siblings in sorted order,
// each projected into its namespace. The advisories are the merged load's.
//
// The local file loads only while it is trusted (see TrustAsk); otherwise it
// is skipped, and TrustNotice says so.
func LoadStack(globalOverride string, useLocal bool, filePath string) (StackView, error) {
	return LoadStackWith(LoadOptions{GlobalOverride: globalOverride, UseLocal: useLocal, FilePath: filePath})
}

// LoadStackWith is LoadStack with the options in one place, and the question
// about an untrusted local file.
func LoadStackWith(o LoadOptions) (StackView, error) {
	globalOverride, useLocal, filePath := o.GlobalOverride, o.UseLocal, o.FilePath
	var user, ignored []resolve.Layer
	var notice string
	var next apperr.Hint
	var rs store.Remotes
	if filePath != "" {
		l, err := readLayer(resolve.File, filePath)
		if err != nil {
			return StackView{}, err
		}
		user = []resolve.Layer{l}
		rs = store.FileRemotes(filePath)
		if l.Doc.Sealed {
			return StackView{Stack: user, Store: rs}, nil
		}
	} else {
		l, err := readLayer(resolve.Global, store.GlobalPath(globalOverride))
		if err != nil {
			return StackView{}, err
		}
		user = []resolve.Layer{l}
		if useLocal {
			for _, p := range findLocal() {
				data, err := os.ReadFile(p)
				if err != nil {
					return StackView{}, fmt.Errorf("read %s: %w", p, err)
				}
				ok, why, step, err := trustLocal(p, data, o.Ask)
				if err != nil {
					return StackView{}, err
				}
				if !ok {
					// Skipped content is never an error: a file nobody
					// allowed must not break the command either.
					if doc, err := model.Decode(data, p); err == nil {
						ignored = append(ignored, resolve.Layer{Kind: resolve.Local, Doc: doc, Path: p})
					}
					notice, next = why, step
					continue
				}
				doc, err := model.Decode(data, p)
				if err != nil {
					return StackView{}, err
				}
				user = append(user, resolve.Layer{Kind: resolve.Local, Doc: doc, Path: p})
			}
		}
		rs = store.DefaultRemotes()
	}
	records := map[string]RemoteRecord{}
	for _, l := range user {
		for name, r := range l.Doc.Remotes {
			records[string(name)] = recordFromModel(r)
		}
	}
	view := StackView{Store: rs, TrustNotice: notice, TrustHint: next, Ignored: ignored, remoteStates: make(map[string]RemoteState, len(records))}
	stack, skipped, err := view.composeRemotes(records)
	if err != nil {
		return StackView{}, err
	}
	view.Stack = slices.Concat(stack, user)
	view.Warnings = slices.Concat(skipped, orphanWarnings(rs, records), remoteWarnings(rs, records))
	return view, nil
}

func compareRemoteRoots(a, b string) int {
	left, _, _ := strings.Cut(a, "/")
	right, _, _ := strings.Cut(b, "/")
	return strings.Compare(left, right)
}

// OrderRemoteLayers sorts remote layers in place by root, preserving each
// subtree's parent-first traversal regardless of punctuation in record names.
func OrderRemoteLayers(layers resolve.Stack) resolve.Stack {
	slices.SortStableFunc(layers, func(a, b resolve.Layer) int {
		return compareRemoteRoots(a.Record, b.Record)
	})
	return layers
}

// composeRemotes returns the stored content of every record that has some,
// composed: each top-level record contributes its whole subtree via
// ComposeTree, records in sorted order, so a later record wins a profile an
// earlier one also declares. A record with no content contributes no layer.
// The warnings cover content that is on disk but unreadable, which resolution
// had to skip, children declared but never pulled, and duplicate profile
// names, where the fold makes one record's version of a profile unreachable.
func (v *StackView) composeRemotes(records map[string]RemoteRecord) (resolve.Stack, []Warning, error) {
	rs := v.Store
	var stack resolve.Stack
	var warnings []Warning
	owner := map[string]string{}
	warned := false
	read := func(path string, rec RemoteRecord) ([]byte, error) {
		data, st, err := readRemoteCopy(rs, path, rec)
		if err != nil {
			v.unpulled = append(v.unpulled, path)
			if !os.IsNotExist(err) {
				if _, statErr := os.Stat(rs.ContentPath(path)); statErr != nil {
					return nil, errRemoteDiverged
				}
			}
			return nil, err
		}
		v.remoteStates[path] = st
		if st.SHA256 == "" && !warned {
			warned = true
			warnings = append(warnings, Warning{
				LegacyCache: true,
				Text:        "using legacy remote cache without a checksum",
				Hint:        apperr.Hint{Run: &apperr.Command{Verb: "remote update"}},
			})
		}
		return data, nil
	}
	for _, name := range slices.SortedFunc(maps.Keys(records), compareRemoteRoots) {
		sub, subWarnings, err := composeTree(name, recordPrefix(name, records[name].NoPrefix), records[name], read, owner, nil)
		if err != nil {
			return nil, nil, err
		}
		stack = append(stack, sub...)
		warnings = append(warnings, subWarnings...)
	}
	for i := range stack {
		stack[i].Path = rs.ContentPath(stack[i].Record)
	}
	return stack, warnings, nil
}

// ComposeTree loads the stored subtree of one top-level record: the record's
// own content first, then every child its content's remotes: section declares,
// each recursively, so the layers fold parent-first with siblings in sorted
// record order. contentOf supplies a record's stored bytes and reports absence,
// which keeps composition independent of where the content lives. See
// composeTree for the full composition contract.
func ComposeTree(root string, rootNoPrefix bool, contentOf func(path string) ([]byte, bool)) (resolve.Stack, []Warning, error) {
	read := func(path string, _ RemoteRecord) ([]byte, error) {
		data, ok := contentOf(path)
		if !ok {
			return nil, os.ErrNotExist
		}
		return data, nil
	}
	return composeTree(root, recordPrefix(root, rootNoPrefix), RemoteRecord{}, read, map[string]string{}, nil)
}

// composeTree is ComposeTree with the fold state threaded through the
// recursion: prefix is the namespace this record's profiles land under, owner
// maps each loaded profile name to the record that currently owns it, and chain
// is the record path from the subtree root, for the depth cap and the re-pull
// hint. A record with no content contributes nothing — silently for the root,
// whose absence the divergence check already reports, and as an advisory for a
// declared child, whose parent promised content that is not there. Content that
// is present but unparseable or invalid is an error, exactly as it would be for
// a user layer: resolving without the user's declared remote would hide the
// breakage. A duplicate profile name warns, naming the record that wins it.
func composeTree(path, prefix string, rec RemoteRecord, contentOf func(path string, rec RemoteRecord) ([]byte, error), owner map[string]string, chain []string) (resolve.Stack, []Warning, error) {
	chain = append(slices.Clone(chain), path)
	if len(chain) > MaxRemoteDepth {
		return nil, nil, fmt.Errorf("remote %q: nested remotes stack deeper than the %d record cap: %s", path, MaxRemoteDepth, strings.Join(chain, " -> "))
	}
	data, err := contentOf(path, rec)
	if errors.Is(err, errRemoteDiverged) {
		return nil, nil, nil
	}
	if err != nil {
		if !os.IsNotExist(err) {
			hint := apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{chain[0]}}}
			if os.IsPermission(err) {
				hint = apperr.Hint{Text: fmt.Sprintf("fix its permissions, or run enver pull %s to re-fetch it", chain[0])}
			}
			return nil, []Warning{{
				Text: fmt.Sprintf("remote %q: stored content cannot be read (%v), so none of its profiles are loaded", path, err),
				Hint: hint,
			}}, nil
		}
		if len(chain) == 1 {
			return nil, nil, nil
		}
		return nil, []Warning{{
			Text: fmt.Sprintf("remote %q: declared by remote %q but no stored content could be loaded, so its profiles are not loaded", path, chain[len(chain)-2]),
			Hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{chain[0]}}},
		}}, nil
	}
	// The wrap names the record, so the decode labels the content by its role
	// rather than spelling the record path a second time back-to-back.
	doc, err := model.DecodeRemote(data, "stored content")
	if err != nil {
		return nil, nil, fmt.Errorf("remote %q: %w", path, err)
	}
	projected, err := project.Document(doc, prefix)
	if err != nil {
		return nil, nil, fmt.Errorf("remote %q: %w", path, err)
	}
	warnings := duplicateNameWarnings(path, projected, owner)
	stack := resolve.Stack{{Kind: resolve.Remote, Record: path, Doc: projected}}
	for _, child := range slices.Sorted(maps.Keys(doc.Remotes)) {
		childPrefix := prefix
		if !doc.Remotes[child].NoPrefix {
			childPrefix = string(child)
			if prefix != "" {
				childPrefix = prefix + "/" + string(child)
			}
		}
		sub, subWarnings, err := composeTree(path+"/"+string(child), childPrefix, recordFromModel(doc.Remotes[child]), contentOf, owner, chain)
		if err != nil {
			return nil, nil, err
		}
		stack = append(stack, sub...)
		warnings = append(warnings, subWarnings...)
	}
	return stack, warnings, nil
}

// recordPrefix is the namespace a record's own profiles land under: its path,
// or nothing under a no-prefix record.
func recordPrefix(path string, noPrefix bool) string {
	if noPrefix {
		return ""
	}
	return path
}

// duplicateNameWarnings reports the profile names a record lands on top of in
// the fold, recording each name's owner as the fold passes. The fold runs
// parent-first then in sorted record order, so the later record wins; saying so
// is the only way a user learns that the earlier record's version of that
// profile is now unreachable.
func duplicateNameWarnings(path string, projected model.Document, owner map[string]string) []Warning {
	var out []Warning
	for _, pname := range slices.Sorted(maps.Keys(projected.Profiles)) {
		name := string(pname)
		if prev, taken := owner[name]; taken {
			out = append(out, Warning{Text: fmt.Sprintf("remote %q: its profile %q collides with the same profile name already loaded from remote %q; the fold runs parent-first then in sorted record order, so %q wins", path, name, prev, path)})
		}
		owner[name] = path
	}
	return out
}

func readLayer(kind resolve.LayerKind, path string) (resolve.Layer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return resolve.Layer{Kind: kind, Path: path}, nil
		}
		return resolve.Layer{}, fmt.Errorf("read %s: %w", path, err)
	}
	decode := model.Decode
	if kind == resolve.File {
		decode = model.DecodeFile
	}
	doc, err := decode(data, path)
	if err != nil {
		return resolve.Layer{}, err
	}
	return resolve.Layer{Kind: kind, Doc: doc, Path: path}, nil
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
			out[string(name)] = recordFromModel(r)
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
		entry, _ := r.Env.Get(k)
		out.Sources[k] = Source{Restriction: entry.Restriction, Profile: string(src.Profile), Layer: layerLabel(src)}
	}
	for k, src := range r.Unsets.All() {
		out.Unsets[k] = Source{Profile: string(src.Profile), Layer: layerLabel(src)}
	}
	for _, n := range r.Chain {
		out.Chain = append(out.Chain, string(n))
	}
	for _, req := range r.Requires {
		out.Requires = append(out.Requires, Requirement{Name: req.Name, Secret: req.Secret, Profile: string(req.Profile)})
	}
	return out, nil
}

// notFound refuses name, which no profile that loads defines. A skipped local
// file may define it: then the refusal is the fact alone with the command that
// lets the file load as its next step, since a near miss among the profiles
// that do load is not what was asked for.
func (v StackView) notFound(name string) error {
	for _, l := range v.Ignored {
		if _, ok := l.Doc.Profiles[model.ProfileName(name)]; ok {
			return apperr.New(apperr.Config, fmt.Sprintf("profile %q not found", name)).WithHint(trustHint)
		}
	}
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

// Layers returns the labels of every layer that defines name, topmost first.
func (v StackView) Layers(name string) []string {
	copies := v.Stack.Copies(model.ProfileName(name))
	out := make([]string, len(copies))
	for i, l := range copies {
		out[i] = layerLabel(resolve.Source{Layer: l.Kind, Record: l.Record})
	}
	return out
}

// Description is the description name resolves to: the topmost copy that has
// one, so a copy that only patches a profile does not erase it.
func (v StackView) Description(name string) string {
	return v.Stack.Flatten(model.ProfileName(name)).Description
}

// RecordVisible reports whether target declares the record a remote-projected
// name resolves through, exactly as the view does. The comparison is on the
// top-level segment of the record path: that segment is the declaration a user
// file carries, while a nested path names a record inside the pulled content. A
// name no remote provides raises no question here and reports true. The whole
// record is compared, so a target pointing the same name at another source or
// ref does not count as declaring it.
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
	return ok && declared.Equal(effective)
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
			if !ok || !records[top].Equal(recordFromModel(declared)) {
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
	out := model.Profile{Description: p.Description, Unset: slices.Clone(p.Unset)}
	for _, n := range p.Extends {
		out.Extends = append(out.Extends, model.ProfileName(n))
	}
	for _, k := range slices.Sorted(maps.Keys(p.Env)) {
		marked, _ := envname.Get(p.Marked, k)
		comment, _ := envname.Get(p.Comments, k)
		restriction, _ := envname.Get(p.Restrictions, k)
		out.Env.Set(k, model.EnvEntry{Restriction: restriction, Value: p.Env[k], Marked: marked, Comment: comment})
	}
	out.Requires = slices.Clone([]model.Requirement(p.Requires))
	return out
}

// Model converts a decoded file to the document model, so a file a write has
// in hand can stand as a layer of a stack.
func (c Config) Model() model.Document {
	doc := model.Document{Sealed: c.Sealed, Default: model.ProfileName(c.Default)}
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
		doc.Remotes[model.RecordName(n)] = r.toModel()
	}
	return doc
}

// FromModel converts a decoded document to the file view the config checks
// and writers take, the way Model converts the other direction.
func FromModel(doc model.Document) Config {
	cfg := Config{Sealed: doc.Sealed, Default: string(doc.Default)}
	for n, p := range doc.Profiles {
		if cfg.Profiles == nil {
			cfg.Profiles = map[string]Profile{}
		}
		cfg.Profiles[string(n)] = profileFromModel(p)
	}
	for n, r := range doc.Remotes {
		if cfg.Remotes == nil {
			cfg.Remotes = map[string]RemoteRecord{}
		}
		cfg.Remotes[string(n)] = recordFromModel(r)
	}
	return cfg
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
	out := Profile{Description: p.Description, Unset: slices.Clone(p.Unset), Requires: slices.Clone(p.Requires)}
	for _, n := range p.Extends {
		out.Extends = append(out.Extends, string(n))
	}
	for k, e := range p.Env.All() {
		if e.Restriction.Source != "" {
			if out.Restrictions == nil {
				out.Restrictions = map[string]model.Restriction{}
			}
			out.Restrictions[k] = e.Restriction
		}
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
