// Package remotes applies a pull plan to disk: the one place where fetched
// content, its provenance sidecars, the config record and the removal of
// orphaned entries are written.
package remotes

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
)

// Options are the store an apply writes to and the registration it adds to a
// config layer.
type Options struct {
	// Store is the remote store: the directory holding each record's content
	// and state sidecar.
	Store       store.Remotes
	ConfigPaths []string
	// Registration is the record a pull adds or updates in a config layer;
	// nil when the plan only refreshes content.
	Registration *Registration
}

// Registration is one record a pull registers in a config layer. The record
// is written only when the layer does not already declare the same one.
type Registration struct {
	// Path is the config file whose remotes: section holds the record.
	Path          string
	TargetVersion config.Version
	// Name is the record's name, its key in the remotes: section.
	Name string
	// Record is the declaration to store.
	Record config.RemoteRecord
}

func (opts Options) checkConfigs(p plan.Plan) error {
	paths := opts.ConfigPaths
	if reg := opts.Registration; reg != nil && !slices.Contains(paths, reg.Path) {
		paths = append(slices.Clone(paths), reg.Path)
	}
	guard, err := config.ProtectConfigs(paths...)
	if err != nil {
		return err
	}
	for _, step := range p.Steps {
		if step.Kind == plan.Fetch || step.Kind == plan.Sweep || opts.Registration != nil {
			if err := guard.Check(opts.Store, step.Path, step.Kind == plan.Sweep); err != nil {
				return err
			}
		}
		if step.RenamedFrom != "" {
			if err := guard.Check(opts.Store, step.RenamedFrom, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// Apply writes the plan: every fetched record's content first, then every
// fetched record's sidecar, then the removal of every swept record, then the
// registration. Kept steps are left alone, and a file that already holds what
// the step would write is not touched, so applying the same plan twice
// changes no file. A failure part way leaves the earlier files written and
// the later ones untouched; the content already written stands, and applying
// the plan again completes the remaining work.
func Apply(p plan.Plan, opts Options) error {
	if err := opts.checkConfigs(p); err != nil {
		return err
	}
	if reg := opts.Registration; reg != nil {
		if _, _, err := reg.pending(); err != nil {
			return err
		}
	}
	var fetched []plan.Step
	sweep := false
	for _, step := range p.Steps {
		switch step.Kind {
		case plan.Fetch:
			fetched = append(fetched, step)
		case plan.Sweep:
			sweep = true
		}
	}
	if len(fetched) > 0 || sweep {
		if err := opts.Store.WithLock(len(fetched) > 0, func() error { return publish(opts.Store, fetched, p) }); err != nil {
			return err
		}
	}
	if opts.Registration != nil {
		return register(opts.Registration)
	}
	return nil
}

func StoredState(st config.RemoteMetadata) plan.State {
	return plan.State{RenameDigest: st.RenameDigest, SourceForm: st.SourceForm, TagSelections: st.TagSelections, RefKind: st.RefKind, SHA256: st.SHA256, URL: st.URL, Ref: st.Ref, Commit: st.Commit}
}

// ReadRootMetadata follows only the spelling captured by the plan. On a
// folding volume the two paths can refer to the same sidecar.
func ReadRootMetadata(rs store.Remotes, name, old string) (config.RemoteMetadata, error) {
	if old == "" {
		meta, err := config.ReadRemoteMetadata(rs, name)
		if _, unreadable := errors.AsType[*os.PathError](err); unreadable {
			return meta, err
		}
		return meta, nil
	}
	if !config.ValidRecordName(old) || !config.ValidRecordName(name) {
		return config.RemoteMetadata{}, fmt.Errorf("invalid remote rename")
	}
	previous, err := os.Lstat(rs.StatePath(old))
	if os.IsNotExist(err) {
		return config.ReadRemoteMetadata(rs, name)
	}
	if err != nil {
		return config.RemoteMetadata{}, err
	}
	current, err := os.Lstat(rs.StatePath(name))
	if err != nil && !os.IsNotExist(err) {
		return config.RemoteMetadata{}, err
	}
	if err == nil {
		// Atomic replacement splits hard links, but not case-folding aliases.
		entries, err := os.ReadDir(rs.Root())
		if err != nil {
			return config.RemoteMetadata{}, err
		}
		has := func(base string) bool {
			return slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == base+".meta" })
		}
		if !os.SameFile(previous, current) || old != name && has(old) && has(name) {
			return config.RemoteMetadata{}, fmt.Errorf("remote %q has conflicting metadata under %q", name, old)
		}
	}
	return config.ReadRemoteMetadata(rs, old)
}

func publish(rs store.Remotes, fetched []plan.Step, p plan.Plan) error {
	if p.RootState != nil {
		meta, err := ReadRootMetadata(rs, p.Root, p.Steps[0].RenamedFrom)
		if err != nil {
			return err
		}
		current := StoredState(meta)
		if current != *p.RootState {
			// A retry may find the root published before a child failed.
			expected, err := publication(p.Steps[0], p.RootState)
			step := p.Steps[0]
			digest := renameDigest(p.RootState, step, expected)
			renaming := step.RenamedFrom != "" && current == StoredState(renameMetadata(p.RootState, step, digest)) && config.RemoteRenamePending(rs, p.Root, digest)
			if err != nil || current != expected && !renaming {
				return fmt.Errorf("remote %q changed during download; retry the update", p.Root)
			}
		}
	}
	for _, step := range fetched {
		if err := writeContent(rs, step, p.RootState); err != nil {
			return err
		}
	}
	for _, step := range fetched {
		if err := writeState(rs, step, p.RootState); err != nil {
			return err
		}
	}
	for _, step := range p.Steps {
		if step.Kind != plan.Sweep {
			continue
		}
		if err := config.RemoveRemoteContent(rs, step.Path); err != nil {
			return err
		}
		if err := config.RemoveRemoteState(rs, step.Path); err != nil {
			return err
		}
	}
	return nil
}

// A retry on a case-insensitive volume must not remove the new spelling
// through the old name. Only directory entries preserve that distinction.
func oldSpellingExists(rs store.Remotes, name string) (bool, error) {
	dir := rs.Root()
	for {
		base, rest, nested := strings.Cut(name, "/")
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !nested {
			return slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
				switch entry.Name() {
				case base, base + ".yaml", base + ".meta", base + ".meta.pending":
					return true
				}
				return false
			}), nil
		}
		if !slices.ContainsFunc(entries, func(entry os.DirEntry) bool { return entry.Name() == base && entry.IsDir() }) {
			return false, nil
		}
		dir = filepath.Join(dir, base)
		name = rest
	}
}

// Include the declaration as well as the resolved publication: two source
// forms can resolve to the same URL but verify revisions differently.
func renameDigest(snapshot *plan.State, step plan.Step, next plan.State) string {
	identity := fmt.Sprintf("%q %q %q %q %q %q", snapshot, step.RenamedFrom, step.Path, step.Record.URL, step.Record.Ref, next)
	return config.RemoteChecksum([]byte(identity))
}

// writeContent stores one fetched record's content, clearing the previous
// spelling of a renamed record first. Content that is already on disk is not
// written again, so a repeat apply leaves the file and its time alone.
func writeContent(rs store.Remotes, step plan.Step, snapshot *plan.State) error {
	renamePending := false
	if step.RenamedFrom != "" {
		exists, err := oldSpellingExists(rs, step.RenamedFrom)
		if err != nil {
			return err
		}
		next, err := publication(step, snapshot)
		if err != nil {
			return err
		}
		digest := renameDigest(snapshot, step, next)
		if exists {
			if err := config.RemoveRemoteContent(rs, step.RenamedFrom); err != nil {
				return err
			}
			if err := config.BeginRemoteRename(rs, step.RenamedFrom, step.Path, digest, renameMetadata(snapshot, step, digest)); err != nil {
				return err
			}
		}
		renamePending = exists || config.RemoteRenamePending(rs, step.Path, digest)
	}
	if current, err := os.ReadFile(rs.ContentPath(step.Path)); err == nil && bytes.Equal(current, step.Content) {
		if st, ok := config.ReadRemoteState(rs, step.Path); renamePending || ok && st.SHA256 != "" {
			return nil
		}
		return config.BeginRemoteWrite(rs, step.Path)
	}
	if !renamePending {
		if err := config.BeginRemoteWrite(rs, step.Path); err != nil {
			return err
		}
	}
	return config.WriteRemoteContent(rs, step.Path, step.Content)
}

func retainedTags(snapshot *plan.State, step plan.Step) source.TagSelections {
	if snapshot == nil || strings.Contains(step.Path, "/") {
		return source.TagSelections{}
	}
	return snapshot.RetainPublishedTag(snapshot.SourceForm, snapshot.RefKind, snapshot.URL, snapshot.Ref)
}

func renameMetadata(snapshot *plan.State, step plan.Step, digest string) config.RemoteMetadata {
	tags := retainedTags(snapshot, step)
	if tags.TagURL == "" {
		return config.RemoteMetadata{}
	}
	return config.RemoteMetadata{RenameDigest: digest, TagSelections: tags}
}

func publication(step plan.Step, snapshot *plan.State) (plan.State, error) {
	url, ref, err := source.ResolveRecord(step.Record.URL, step.Record.Ref)
	if err != nil {
		return plan.State{}, err
	}
	next := plan.State{SourceForm: source.Form(step.Record.URL), URL: url, Ref: ref, Commit: step.Commit, RefKind: step.RefKind, SHA256: config.RemoteChecksum(step.Content)}
	next.TagSelections = retainedTags(snapshot, step)
	if source.IsGitHub(step.Record.URL) && next.RefKind == source.RefTag {
		next.TagSelections = next.WithoutTag(url, ref)
	}
	return next, nil
}

// writeState records one fetched record's provenance, naming the source the
// record's declaration resolves to and the commit it resolved. A sidecar that
// already records the same source, commit and checksum is not rewritten, so the
// pulled-at time of a repeat apply stays as it was.
func writeState(rs store.Remotes, step plan.Step, snapshot *plan.State) error {
	next, err := publication(step, snapshot)
	if err != nil {
		return err
	}
	if st, err := config.ReadRemoteMetadata(rs, step.Path); err == nil && StoredState(st) == next {
		if config.RemotePending(rs, step.Path) {
			return config.FinishRemoteWrite(rs, step.Path)
		}
		return nil
	}
	st := config.RemoteState{
		SourceForm: next.SourceForm, SHA256: next.SHA256, URL: next.URL, Ref: next.Ref, Commit: next.Commit, RefKind: next.RefKind,

		RevisionVerified: source.IsGitHub(step.Record.URL) && source.IsCommit(next.Commit),
		PulledAt:         time.Now().UTC(),
	}
	if err := config.WriteRemoteMetadata(rs, step.Path, config.RemoteMetadata{RemoteState: st, TagSelections: next.TagSelections}); err != nil {
		return err
	}
	return config.FinishRemoteWrite(rs, step.Path)
}

// A retry may already have registered exactly this declaration.
func (reg *Registration) pending() (map[string]config.RemoteRecord, config.Version, error) {
	current, version, err := config.ReadTargetAt(reg.Path, false, config.Version{})
	if err != nil {
		return nil, version, err
	}
	if existing, ok := current.Remotes[reg.Name]; ok && existing.Equal(reg.Record) {
		return nil, version, nil
	}
	if err := reg.TargetVersion.Check(reg.Path, version); err != nil {
		return nil, version, err
	}
	next := current.Remotes
	if next == nil {
		next = make(map[string]config.RemoteRecord)
	}
	next[reg.Name] = reg.Record
	return next, version, nil
}

func register(reg *Registration) error {
	next, version, err := reg.pending()
	if err != nil || next == nil {
		return err
	}
	return config.WriteRemotesAt(reg.Path, next, version)
}
