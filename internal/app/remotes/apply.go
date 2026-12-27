// Package remotes applies a pull plan to disk: the one place where fetched
// content, its provenance sidecars, the config record and the removal of
// orphaned entries are written.
package remotes

import (
	"bytes"
	"maps"
	"os"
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
	fetched := make([]plan.Step, 0, len(p.Steps))
	for _, step := range p.Steps {
		if step.Kind == plan.Fetch {
			fetched = append(fetched, step)
		}
	}
	for _, step := range fetched {
		if err := writeContent(opts.Store, step); err != nil {
			return err
		}
	}
	for _, step := range fetched {
		if err := writeState(opts.Store, step); err != nil {
			return err
		}
	}
	for _, step := range p.Steps {
		if step.Kind != plan.Sweep {
			continue
		}
		if err := config.RemoveRemoteContent(opts.Store, step.Path); err != nil {
			return err
		}
		if err := config.RemoveRemoteState(opts.Store, step.Path); err != nil {
			return err
		}
	}
	if opts.Registration != nil {
		return register(opts.Registration)
	}
	return nil
}

// writeContent stores one fetched record's content, clearing the previous
// spelling of a renamed record first. Content that is already on disk is not
// written again, so a repeat apply leaves the file and its time alone.
func writeContent(rs store.Remotes, step plan.Step) error {
	if step.RenamedFrom != "" {
		if err := config.RemoveRemoteContent(rs, step.RenamedFrom); err != nil {
			return err
		}
		if err := config.RemoveRemoteState(rs, step.RenamedFrom); err != nil {
			return err
		}
	}
	if current, err := os.ReadFile(rs.ContentPath(step.Path)); err == nil && bytes.Equal(current, step.Content) {
		return nil
	}
	return config.WriteRemoteContent(rs, step.Path, step.Content)
}

// writeState records one fetched record's provenance, naming the source the
// record's declaration resolves to and the commit it resolved. A sidecar that
// already records the same source and commit is not rewritten, so the
// pulled-at time of a repeat apply stays as it was.
func writeState(rs store.Remotes, step plan.Step) error {
	url, ref, err := source.ResolveRecord(step.Record.URL, step.Record.Ref)
	if err != nil {
		return err
	}
	if st, ok := config.ReadRemoteState(rs, step.Path); ok && st.URL == url && st.Ref == ref && st.Commit == step.Commit {
		return nil
	}
	return config.WriteRemoteState(rs, step.Path, config.RemoteState{
		URL:      url,
		Ref:      ref,
		Commit:   step.Commit,
		PulledAt: time.Now().UTC(),
	})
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
