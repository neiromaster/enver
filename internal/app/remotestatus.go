package app

import (
	"errors"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/remote"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
	"gopkg.in/yaml.v3"
)

// RemoteStatus is one record the merged view declares and the freshness of the
// content stored for it: the source the record resolves to, whether that source
// is pinned, and what the sidecar records about the last pull. It is what
// enver remote list renders.
type RemoteStatus struct {
	Name string
	// Depth is how deep the record sits in its tree: 1 for a record the config
	// declares, one more per stored declaration below it.
	Depth int
	// Source is the source as a reader should see it: the record's spelling with
	// the ref it resolves to when the record pins one, the record's spelling
	// alone when it does not. URL is the record's own spelling, which a refresh
	// looks the repository up by. Ref carries the resolved ref either way.
	Source  string
	URL     string
	Ref     string
	Pinned  bool
	RefKind source.RefKind
	// Update names what a refresh found newer at the source: a tag for a
	// tag-pinned record, the commit the branch now points at for an unpinned
	// one or one pinned to a commit. Empty until refreshed, and empty when the
	// record is current.
	Update string
	// Stored reports that a content file is there, or cannot be shown to be
	// absent — which is not the same as never pulled; Pulled that a sidecar
	// attests a fetch. Stored without Pulled is content no pull state can vouch
	// for, Pulled without Stored a sidecar whose content was removed.
	Stored bool
	Pulled bool
	// Commit and PulledAt are what the last pull recorded; zero when the sidecar
	// carries neither. An unpinned record's commit is the only fixed point its
	// content has.
	Commit   string
	PulledAt time.Time
	// Stale marks stored content the sidecar says came from another source;
	// StaleFrom labels that source.
	Stale     bool
	StaleFrom string
}

// RemoteStatuses lists every record the merged view declares plus every child
// its stored content declares, recursively, depth-first with siblings sorted:
// the same tree a pull stores and the summary indents. Declarations are read
// the light way — the plain parse of stored content — since a listing needs no
// projection, and content that is absent or unparseable ends its walk there,
// where load and pull already report it. It only reads: no fetch and no write,
// so a listing never changes what a later resolve sees.
func RemoteStatuses(view config.StackView) []RemoteStatus {
	records := view.Records()
	out := make([]RemoteStatus, 0, len(records))
	seen := make(map[string]bool, len(records))
	var walk func(path string, rec config.RemoteRecord, depth int)
	walk = func(path string, rec config.RemoteRecord, depth int) {
		if seen[path] {
			return
		}
		seen[path] = true
		status := remoteStatus(view.Store, path, rec, depth)
		data, _, err := config.ReadRemoteContent(view.Store, path, rec)
		if errors.Is(err, config.ErrRemoteChecksum) || errors.Is(err, config.ErrRemotePending) {
			status.Pulled = false
			status.Commit = ""
			status.PulledAt = time.Time{}
		}
		out = append(out, status)
		if err != nil {
			return
		}
		var stored config.Config
		if err := yaml.Unmarshal(data, &stored); err != nil {
			return
		}
		for _, name := range slices.Sorted(maps.Keys(stored.Remotes)) {
			walk(path+"/"+name, stored.Remotes[name], depth+1)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(records)) {
		walk(name, records[name], 1)
	}
	return out
}

// remoteStatus assembles one record's row. An unresolvable source keeps the
// spelling the record holds and contributes no pin state: the load path already
// reports what the resolver could not read.
func remoteStatus(rs store.Remotes, name string, rec config.RemoteRecord, depth int) RemoteStatus {
	status := RemoteStatus{Name: name, Depth: depth, URL: rec.URL}
	url, ref, err := remote.ResolveRecord(rec)
	if err != nil {
		status.Source = rec.URL
		status.Ref = rec.Ref
	} else {
		status.Ref = ref
		status.Pinned = !remote.Unpinned(ref)
		if status.Pinned {
			status.Source = sourceLabel(rec, ref)
		} else {
			status.Source = rec.URL
		}
	}
	if _, err := os.Stat(rs.ContentPath(name)); err == nil || !os.IsNotExist(err) {
		status.Stored = true
	}
	meta, _ := config.ReadRemoteMetadata(rs, name)
	st, ok := meta.RemoteState, meta.URL != ""
	selected := source.IsGitHub(rec.URL) && meta.TagSelected(url, ref)
	if err == nil && source.IsGitHub(rec.URL) {
		var saved source.RefKind
		if selected {
			saved = source.RefTag
		} else if ok && st.MatchesSource(rec.URL, url, ref) {
			saved = st.RefKind
		}
		status.setKind(source.GitHubKind(ref, saved))
	}
	if !ok {
		return status
	}
	status.Pulled = true
	status.Commit = st.Commit
	status.PulledAt = st.PulledAt
	if status.Stored && url != "" && (selected || !st.MatchesSource(rec.URL, url, ref)) {
		status.Stale = true
		status.StaleFrom = sourceLabelURL(st.URL, st.RefKind.Qualified(st.Ref))
	}
	return status
}

func (r *RemoteStatus) setKind(k source.RefKind) {
	r.RefKind = k
	r.Pinned = k == source.RefTag || k == source.RefCommit
}

func (r RemoteStatus) Floating() bool {
	return !r.Pinned && (!source.IsGitHub(r.URL) || r.RefKind == source.RefHead || r.RefKind == source.RefBranch)
}
