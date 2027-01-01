// Package remotes applies a pull plan to disk: the one place where fetched
// content, its provenance sidecars, the config record and the removal of
// orphaned entries are written.
package remotes

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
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
	Store store.Remotes
	// Registration is the record a pull adds or updates in a config layer;
	// nil when the plan only refreshes content.
	Registration *Registration
}

// Registration is one record a pull registers in a config layer. The record
// is written only when the layer does not already declare the same one.
type Registration struct {
	// Path is the config file whose remotes: section holds the record.
	Path string
	// Name is the record's name, its key in the remotes: section.
	Name string
	// Record is the declaration to store.
	Record config.RemoteRecord
}

// Apply writes the plan: every fetched record's content first, then every
// fetched record's sidecar, then the removal of every swept record, then the
// registration. Kept steps are left alone, and a file that already holds what
// the step would write is not touched, so applying the same plan twice
// changes no file. A failure part way leaves the earlier files written and
// the later ones untouched; the content already written stands, and applying
// the plan again completes the remaining work.
func Apply(p plan.Plan, opts Options) error {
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
	return plan.State{TagURL: st.TagURL, TagRef: st.TagRef, RefKind: st.RefKind, SHA256: st.SHA256, URL: st.URL, Ref: st.Ref, Commit: st.Commit}
}

func publish(rs store.Remotes, fetched []plan.Step, p plan.Plan) error {
	if p.RootState != nil {
		meta, err := config.ReadRemoteMetadata(rs, p.Root)
		if _, unreadable := errors.AsType[*os.PathError](err); unreadable {
			return err
		}
		current := StoredState(meta)
		if current != *p.RootState {
			// A retry may find the root published before a child failed.
			expected, err := publication(p.Steps[0])
			if err != nil || current != expected {
				return fmt.Errorf("remote %q changed during download; retry the update", p.Root)
			}
		}
	}
	for _, step := range fetched {
		if err := writeContent(rs, step); err != nil {
			return err
		}
	}
	for _, step := range fetched {
		if err := writeState(rs, step); err != nil {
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

// writeContent stores one fetched record's content, clearing the previous
// spelling of a renamed record first. Content that is already on disk is not
// written again, so a repeat apply leaves the file and its time alone.
func writeContent(rs store.Remotes, step plan.Step) error {
	if step.RenamedFrom != "" {
		exists, err := oldSpellingExists(rs, step.RenamedFrom)
		if err != nil {
			return err
		}
		if exists {
			if err := config.RemoveRemoteContent(rs, step.RenamedFrom); err != nil {
				return err
			}
			if err := config.RemoveRemoteState(rs, step.RenamedFrom); err != nil {
				return err
			}
		}
	}
	if current, err := os.ReadFile(rs.ContentPath(step.Path)); err == nil && bytes.Equal(current, step.Content) {
		if st, ok := config.ReadRemoteState(rs, step.Path); !ok || st.SHA256 == "" {
			return config.BeginRemoteWrite(rs, step.Path)
		}
		return nil
	}
	if err := config.BeginRemoteWrite(rs, step.Path); err != nil {
		return err
	}
	return config.WriteRemoteContent(rs, step.Path, step.Content)
}

func publication(step plan.Step) (plan.State, error) {
	url, ref, err := source.ResolveRecord(step.Record.URL, step.Record.Ref)
	if err != nil {
		return plan.State{}, err
	}
	return plan.State{URL: url, Ref: ref, Commit: step.Commit, RefKind: step.RefKind, SHA256: config.RemoteChecksum(step.Content)}, nil
}

// writeState records one fetched record's provenance, naming the source the
// record's declaration resolves to and the commit it resolved. A sidecar that
// already records the same source, commit and checksum is not rewritten, so the
// pulled-at time of a repeat apply stays as it was.
func writeState(rs store.Remotes, step plan.Step) error {
	next, err := publication(step)
	if err != nil {
		return err
	}
	if st, err := config.ReadRemoteMetadata(rs, step.Path); err == nil && StoredState(st) == next {
		if config.RemotePending(rs, step.Path) {
			return config.FinishRemoteWrite(rs, step.Path)
		}
		return nil
	}
	if err := config.WriteRemoteState(rs, step.Path, config.RemoteState{
		SHA256: next.SHA256, URL: next.URL, Ref: next.Ref, Commit: next.Commit, RefKind: next.RefKind,

		RevisionVerified: source.IsGitHub(step.Record.URL) && source.IsCommit(next.Commit),
		PulledAt:         time.Now().UTC(),
	}); err != nil {
		return err
	}
	return config.FinishRemoteWrite(rs, step.Path)
}

// register stores the record in its config layer's remotes: section, leaving
// the section's other records as they stand. A layer that already declares
// the same record is not rewritten, so a repeat apply touches no config file.
func register(reg *Registration) error {
	current, err := config.LoadFile(reg.Path)
	if err != nil {
		return err
	}
	if existing, ok := current.Remotes[reg.Name]; ok && existing.Equal(reg.Record) {
		return nil
	}
	next := maps.Clone(current.Remotes)
	if next == nil {
		next = map[string]config.RemoteRecord{}
	}
	next[reg.Name] = reg.Record
	return config.WriteRemotes(reg.Path, next)
}
