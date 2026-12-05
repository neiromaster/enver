package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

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
