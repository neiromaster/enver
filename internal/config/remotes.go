package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/project"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/store"
	"gopkg.in/yaml.v3"
)

// RemoteRecord is one entry of a config file's remotes: section: the source a
// remote's pristine content is pulled from and the ref pinned for it. The
// record name is the map key, since it prefixes the pulled profiles, names the
// content file, and identifies the record for pull.
type RemoteRecord struct {
	URL string `yaml:"url"`
	Ref string `yaml:"ref,omitempty"`
	// NoPrefix is the pull mode the content was stored under: its profiles keep
	// their bare upstream names instead of landing under the record prefix. The
	// mode lives in the record because it is how the namespace already reads — a
	// re-pull that guessed from flags would silently rewrite what profiles
	// resolve to.
	NoPrefix bool `yaml:"no_prefix,omitempty"`
	// AllowKeys lists the dangerous keys the user lets this record's content
	// set (see DangerousKey). Only a record in the user's own files counts:
	// one a remote's content declares cannot grant itself anything.
	AllowKeys []string `yaml:"allow_keys,omitempty"`
}

// Equal reports whether two records are the same declaration, field by field.
func (r RemoteRecord) Equal(o RemoteRecord) bool {
	return r.URL == o.URL && r.Ref == o.Ref && r.NoPrefix == o.NoPrefix && slices.Equal(r.AllowKeys, o.AllowKeys)
}

// recordFromModel converts a decoded record.
func recordFromModel(r model.Record) RemoteRecord {
	return RemoteRecord{URL: r.URL, Ref: r.Ref, NoPrefix: r.NoPrefix, AllowKeys: r.AllowKeys}
}

// toModel converts the record to its decoded form.
func (r RemoteRecord) toModel() model.Record {
	return model.Record{URL: r.URL, Ref: r.Ref, NoPrefix: r.NoPrefix, AllowKeys: r.AllowKeys}
}

// recordNameRe matches a single-level record name: the name becomes a profile
// prefix and a file name under the remotes directory, so a slash would escape
// the prefix namespace the pull writes into.
var recordNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// ValidRecordName reports whether name is a legal remote record name.
func ValidRecordName(name string) bool {
	return recordNameRe.MatchString(name)
}

// ValidRecordPath reports whether path is a legal remote record identity: a
// non-empty slash path whose every segment is a valid record name. The path is
// what maps a record to its files under the remotes dir, so an empty segment
// would name no directory and a segment outside the record-name rule could
// climb out of that directory.
func ValidRecordPath(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if !ValidRecordName(segment) {
			return false
		}
	}
	return true
}

// RemoteState is the fetch provenance recorded for a remote's stored content:
// the URL and ref it was fetched from, the commit sha a fetch resolved, and when
// the pull ran. It lives in a machine-local sidecar next to the content, so a
// checked-in config never carries machine-local state.
type RemoteState struct {
	SourceForm       string         `yaml:"source_form,omitempty"`
	RevisionVerified bool           `yaml:"revision_verified,omitempty"`
	RefKind          source.RefKind `yaml:"ref_kind,omitempty"`
	SHA256           string         `yaml:"sha256,omitempty"`
	URL              string         `yaml:"url"`
	Ref              string         `yaml:"ref,omitempty"`
	Commit           string         `yaml:"commit,omitempty"`
	PulledAt         time.Time      `yaml:"pulled-at"`
}

func (st RemoteState) MatchesSource(raw, url, ref string) bool {
	return st.URL == url && st.Ref == ref && source.MatchesForm(st.SourceForm, st.RefKind, raw)
}

func RemoteChecksum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

var (
	ErrRemoteChecksum = errors.New("stored content does not match its checksum")
	ErrRemotePending  = errors.New("incomplete cache update")
)

func CheckRemoteContent(st RemoteState, data []byte) error {
	if st.SHA256 == "" {
		return errors.New("stored content has no checksum")
	}
	if st.SHA256 != RemoteChecksum(data) {
		return ErrRemoteChecksum
	}
	return nil
}

// RemoteGuard protects the entries needed to reach either config, not just
// the final targets: removing an intermediate link can also break a config.
type RemoteGuard struct {
	entries []os.FileInfo
	missing []string
}

func ProtectConfigs(paths ...string) (RemoteGuard, error) {
	var g RemoteGuard
	seen := make(map[string]bool)
	for _, path := range paths {
		if path == "" {
			continue
		}
		abs, err := absolutePath(path)
		if err != nil {
			return g, err
		}
		if err := g.track(abs, seen, 0); err != nil {
			return g, err
		}
		if _, err := os.Stat(abs); os.IsNotExist(err) {
			target, err := canonicalTarget(abs)
			if err != nil {
				return g, err
			}
			g.missing = append(g.missing, target)
		}
	}
	return g, nil
}

func (g *RemoteGuard) track(path string, seen map[string]bool, depth int) error {
	if depth > 40 {
		return fmt.Errorf("too many levels of symbolic links: %s", path)
	}
	for len(path) > len(filepath.VolumeName(path))+1 {
		if seen[path] {
			break
		}
		seen[path] = true
		dir, _ := filepath.Split(path)
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			g.entries = append(g.entries, info)
			if info.Mode()&os.ModeSymlink != 0 {
				link, err := os.Readlink(path)
				if err != nil {
					return err
				}
				if !filepath.IsAbs(link) {
					link = dir + link
				}
				if err := g.track(link, seen, depth+1); err != nil {
					return err
				}
			}
		}
		path = dir
		for len(path) > len(filepath.VolumeName(path))+1 && os.IsPathSeparator(path[len(path)-1]) {
			path = path[:len(path)-1]
		}
	}
	return nil
}

func (g RemoteGuard) Check(rs store.Remotes, name string, removeTree bool) error {
	paths := []string{rs.ContentPath(name), rs.StatePath(name), rs.StatePath(name) + ".pending"}
	if removeTree {
		paths = append(paths, filepath.Join(rs.Root(), filepath.FromSlash(name)))
	}
	for _, path := range paths {
		overlap, err := g.overlaps(path)
		if err != nil {
			return err
		}
		if overlap {
			return apperr.New(apperr.Config, fmt.Sprintf("remote %q: config file overlaps its cache", name))
		}
	}
	return nil
}

func (g RemoteGuard) overlaps(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if len(g.missing) == 0 {
			return false, nil
		}
		target, err := canonicalTarget(path)
		if err != nil {
			return false, err
		}
		// Missing parents are also destinations: the store creates them before writing.
		for dir := target; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			for _, missing := range g.missing {
				if dir == missing {
					return true, nil
				}
				if strings.EqualFold(dir, missing) {
					folded, err := sameFoldedTarget(dir, missing)
					if folded || err != nil {
						return folded, err
					}
				}
			}
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if g.contains(info) {
		return true, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Stat(path)
		if err == nil && !target.IsDir() {
			return g.contains(target), nil
		}
	}
	return false, nil
}

// Existing parents may differ in case policy from the missing names below them.
func sameFoldedTarget(a, b string) (bool, error) {
	sameSuffix := true
	for {
		sameSuffix = sameSuffix && filepath.Base(a) == filepath.Base(b)
		a, b = filepath.Dir(a), filepath.Dir(b)
		if a == b {
			return foldsCase(a)
		}
		left, err := os.Stat(a)
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		right, err := os.Stat(b)
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		if left == nil && right == nil && a != filepath.Dir(a) {
			continue
		}
		if left == nil || right == nil || !os.SameFile(left, right) {
			return false, nil
		}
		if sameSuffix {
			return true, nil
		}
		return foldsCase(a)
	}
}

// Missing directories inherit from the nearest existing directory. An empty
// directory, however, can have a different case policy from its parent.
func foldsCase(dir string) (bool, error) {
	for {
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) && dir != filepath.Dir(dir) {
			dir = filepath.Dir(dir)
			continue
		}
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			name := entry.Name()
			i := strings.IndexAny(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
			if i < 0 {
				continue
			}
			alt := name[:i] + string(name[i]^0x20) + name[i+1:]
			if slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == alt }) {
				return false, nil
			}
			other, err := os.Lstat(filepath.Join(dir, alt))
			if os.IsNotExist(err) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			original, err := entry.Info()
			if err != nil {
				return false, err
			}
			return os.SameFile(original, other), nil
		}
		return directoryFoldsCase(dir)
	}
}

func (g RemoteGuard) contains(info os.FileInfo) bool {
	return slices.ContainsFunc(g.entries, func(entry os.FileInfo) bool { return os.SameFile(info, entry) })
}

// A separate marker survives an interrupted first migration, when the old
// sidecar still has no checksum to distinguish old bytes from new ones.
func BeginRemoteWrite(rs store.Remotes, name string) error {
	if !ValidRecordPath(name) {
		return fmt.Errorf("remote %q: not a valid record path", name)
	}
	return rs.Write(rs.StatePath(name)+".pending", nil)
}

// Stage at the existing sidecar, which may already have the new spelling.
// An interrupted rename must never leave two competing snapshots.
func BeginRemoteRename(rs store.Remotes, old, name, digest string, pending RemoteMetadata) error {
	if !ValidRecordPath(old) {
		return fmt.Errorf("remote %q: not a valid record path", old)
	}
	if !ValidRecordPath(name) {
		return fmt.Errorf("remote %q: not a valid record path", name)
	}
	// A retry on a folding volume must not unlink its own marker through old.
	if pending.RenameDigest == "" || !RemoteRenamePending(rs, name, digest) {
		if err := FinishRemoteWrite(rs, old); err != nil {
			return err
		}
	}
	if err := rs.Write(rs.StatePath(name)+".pending", []byte(digest)); err != nil {
		return err
	}
	if pending.RenameDigest == "" {
		return removeRemoteFile(old, rs.StatePath(old), "state")
	}
	if _, err := os.Lstat(rs.StatePath(old)); os.IsNotExist(err) {
		return WriteRemoteMetadata(rs, name, pending)
	} else if err != nil {
		return err
	}
	if err := WriteRemoteMetadata(rs, old, pending); err != nil {
		return err
	}
	return os.Rename(rs.StatePath(old), rs.StatePath(name))
}

func RemoteRenamePending(rs store.Remotes, name, digest string) bool {
	if _, err := os.Lstat(rs.StatePath(name)); !os.IsNotExist(err) {
		meta, err := ReadRemoteMetadata(rs, name)
		if err != nil || meta.RenameDigest != digest {
			return false
		}
	}
	path := rs.StatePath(name) + ".pending"
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(digest)) {
		return false
	}
	marker, err := os.ReadFile(path)
	return err == nil && string(marker) == digest
}

func FinishRemoteWrite(rs store.Remotes, name string) error {
	return removeRemoteFile(name, rs.StatePath(name)+".pending", "pending marker")
}

func RemotePending(rs store.Remotes, name string) bool {
	_, err := os.Lstat(rs.StatePath(name) + ".pending")
	return !os.IsNotExist(err)
}

var errRemoteDiverged = errors.New("stored content has no matching pull state")

// ReadRemoteContent only admits a legacy copy for its original declaration.
func ReadRemoteContent(rs store.Remotes, path string, rec RemoteRecord) (data []byte, legacy bool, err error) {
	data, st, err := readRemoteCopy(rs, path, rec)
	return data, err == nil && st.SHA256 == "", err
}

func readRemoteCopy(rs store.Remotes, path string, rec RemoteRecord) ([]byte, RemoteState, error) {
	if !ValidRecordPath(path) {
		return nil, RemoteState{}, fmt.Errorf("remote %q: not a valid record path", path)
	}
	data, err := os.ReadFile(rs.ContentPath(path))
	if err != nil {
		return nil, RemoteState{}, err
	}
	if RemotePending(rs, path) {
		return nil, RemoteState{}, ErrRemotePending
	}
	meta, _ := ReadRemoteMetadata(rs, path)
	st := meta.RemoteState
	if st.URL == "" {
		return nil, RemoteState{}, errRemoteDiverged
	}
	if st.SHA256 == "" {
		if st.SourceForm != "" || st.RevisionVerified || st.RefKind != "" {
			return nil, RemoteState{}, ErrRemoteChecksum
		}
		url, ref, err := source.ResolveRecord(rec.URL, rec.Ref)
		if err != nil || st.URL != url || st.Ref != ref || meta.SelectsTagFor(rec.URL, url, ref) {
			return nil, RemoteState{}, errRemoteDiverged
		}
		return data, st, nil
	}
	if err := CheckRemoteContent(st, data); err != nil {
		return nil, RemoteState{}, err
	}
	return data, st, nil
}

// ReadRemoteState reads the fetch provenance recorded for name. ok is false when
// no state can be trusted: the remote was never pulled, the sidecar is
// unreadable or records no source URL, or name falls outside the record-path
// rule. All of those leave the content's provenance unknown, which the load-time
// check reports as content due for a re-pull rather than as content whose source
// is verified.
func ReadRemoteState(rs store.Remotes, name string) (RemoteState, bool) {
	meta, err := ReadRemoteMetadata(rs, name)
	if err != nil || meta.URL == "" {
		return RemoteState{}, false
	}
	return meta.RemoteState, true
}

// A short tag selected by pin is not evidence that the cached bytes came from it.
type RemoteMetadata struct {
	RenameDigest         string `yaml:"rename_digest,omitempty"`
	RemoteState          `yaml:",inline"`
	source.TagSelections `yaml:",inline"`
}

type metadataFile struct {
	RemoteMetadata `yaml:",inline"`
	AdditionalTags []source.TagSelection `yaml:"additional_tags,omitempty"`
}

func ReadRemoteMetadata(rs store.Remotes, name string) (RemoteMetadata, error) {
	if !ValidRecordPath(name) {
		return RemoteMetadata{}, fmt.Errorf("remote %q: not a valid record path", name)
	}
	data, err := os.ReadFile(rs.StatePath(name))
	if os.IsNotExist(err) {
		return RemoteMetadata{}, nil
	}
	if err != nil {
		return RemoteMetadata{}, err
	}
	meta, err := decodeRemoteMetadata(name, data)
	if err != nil {
		return RemoteMetadata{}, err
	}
	return trustedMetadata(meta), nil
}

func decodeRemoteMetadata(name string, data []byte) (RemoteMetadata, error) {
	var file metadataFile
	if err := yaml.Unmarshal(data, &file); err != nil {
		return RemoteMetadata{}, fmt.Errorf("remote %q: invalid metadata", name)
	}
	meta := file.RemoteMetadata
	meta.TagSelections = meta.WithTags(file.AdditionalTags...)
	return meta, nil
}

func trustedMetadata(meta RemoteMetadata) RemoteMetadata {
	// A legacy commit alone cannot establish that the bytes were fetched
	// by SHA. Require the same evidence before and after an implicit pin.
	if source.IsGitHubRaw(meta.URL) {
		if !meta.RevisionVerified || !source.IsCommit(meta.Commit) || source.IsCommit(meta.Ref) && meta.Ref != meta.Commit {
			meta.Commit = ""
		}
	}
	return meta
}

// PinRemoteTag saves the selected namespace before exposing a short ref in
// the declaration. Restore the exact previous sidecar if the declaration fails.
func PinRemoteTag(rs store.Remotes, name, url, ref string, writeRecord func() error) error {
	if !ValidRecordName(name) {
		return fmt.Errorf("remote %q: not a valid record name", name)
	}
	return rs.WithLock(true, func() error {
		path := rs.StatePath(name)
		before, err := os.ReadFile(path)
		absent := os.IsNotExist(err)
		if err != nil && !absent {
			return err
		}
		meta, err := decodeRemoteMetadata(name, before)
		if err != nil {
			return err
		}
		if meta.TagSelected(url, ref) || meta.URL == url && meta.Ref == ref && meta.RefKind == source.RefTag && (meta.SourceForm == "" || meta.SourceForm == "github") {
			return writeRecord()
		}
		meta.TagSelections = meta.WithTags(source.TagSelection{URL: url, Ref: ref})
		if err := WriteRemoteMetadata(rs, name, meta); err != nil {
			return err
		}
		if err := writeRecord(); err != nil {
			if absent {
				return errors.Join(err, removeRemoteFile(name, path, "state"))
			}
			return errors.Join(err, rs.Write(path, before))
		}
		return nil
	})
}

// WriteRemoteState records name's fetch provenance in its sidecar, creating the
// remotes directory. The sidecar is replaced whole through a temp file and a
// rename, so a pull that dies mid-write leaves the old state, never a truncated
// one.
func WriteRemoteState(rs store.Remotes, name string, st RemoteState) error {
	return WriteRemoteMetadata(rs, name, RemoteMetadata{RemoteState: st})
}

func WriteRemoteMetadata(rs store.Remotes, name string, st RemoteMetadata) error {
	if !ValidRecordPath(name) {
		return fmt.Errorf("remote %q: not a valid record path", name)
	}
	data, err := yaml.Marshal(metadataFile{RemoteMetadata: st, AdditionalTags: st.AdditionalTags()})
	if err != nil {
		return fmt.Errorf("remote %q: encode state: %w", name, err)
	}
	if err := rs.Write(rs.StatePath(name), data); err != nil {
		return fmt.Errorf("remote %q: write state: %w", name, err)
	}
	return nil
}

// WriteRemoteContent replaces name's pristine content with data, creating the
// remotes directory. The file is replaced whole through a temp file and a
// rename, so a pull that dies mid-write leaves the previous content, never a
// truncated one.
func WriteRemoteContent(rs store.Remotes, name string, data []byte) error {
	if !ValidRecordPath(name) {
		return fmt.Errorf("remote %q: not a valid record path", name)
	}
	if err := rs.Write(rs.ContentPath(name), data); err != nil {
		return fmt.Errorf("remote %q: write content: %w", name, err)
	}
	return nil
}

// RemoveRemoteContent deletes name's stored content and, with it, the directory
// its name maps to: a record's path created that directory for its files, and
// for a path-shaped name it is the subtree its child records live in, so
// dropping the record drops it whole. Content already absent is not an error:
// the call reports that no content is left, which is what a pull dropping a
// record's last declaration wants.
func RemoveRemoteContent(rs store.Remotes, name string) error {
	if err := removeRemoteFile(name, rs.ContentPath(name), "content"); err != nil {
		return err
	}
	dir := filepath.Join(rs.Root(), filepath.FromSlash(name))
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remote %q: remove content directory: %w", name, err)
	}
	return nil
}

// RemoveRemoteState deletes name's state sidecar, with the same absent-is-done
// contract as RemoveRemoteContent.
func RemoveRemoteState(rs store.Remotes, name string) error {
	if err := removeRemoteFile(name, rs.StatePath(name), "state"); err != nil {
		return err
	}
	return FinishRemoteWrite(rs, name)
}

// removeRemoteFile deletes one of name's remote files, treating an already
// absent file as done. kind names the file in the error, since the two callers
// differ only in which one it is.
func removeRemoteFile(name, path, kind string) error {
	if !ValidRecordPath(name) {
		return fmt.Errorf("remote %q: not a valid record path", name)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remote %q: remove %s: %w", name, kind, err)
	}
	return nil
}

// RemoteLayer is the provenance label the content of remote name carries. It
// appears in the sources a resolved value reports, so
// callers that need to tell one remote's profiles from another read it here
// rather than spelling the prefix themselves.
func RemoteLayer(name string) string {
	return remoteLayerPrefix + name
}

// MaxRemoteDepth caps how many records one remote subtree may stack. Each level
// is another file parsed and folded at every load, and composition walks a
// contentOf that need not be finite, so the cap is what keeps a hostile or
// hand-built tree from turning resolution unbounded. The pull side guards the
// same cap when it walks a tree.
const MaxRemoteDepth = 16

// walkRecords visits every record path the declarations reach: every declared
// top-level record plus every child each reachable record's stored content
// declares, recursively. It reads declarations only — the plain parse every
// stored file gets — so a record with no stored content reaches nothing
// further, and content the load cannot parse ends the walk there, where
// composition itself refuses the file. present is true only when the content
// was read and parsed. Each path is visited at most once, a child after its
// parent, siblings in sorted order.
func walkRecords(rs store.Remotes, records map[string]RemoteRecord, visit func(path string, present bool)) {
	visited := make(map[string]bool, len(records))
	var walk func(path string, rec RemoteRecord)
	walk = func(path string, rec RemoteRecord) {
		if visited[path] {
			return
		}
		visited[path] = true
		data, _, err := ReadRemoteContent(rs, path, rec)
		if err != nil {
			visit(path, false)
			return
		}
		content, err := parseConfig("stored content", data)
		if err != nil {
			visit(path, false)
			return
		}
		visit(path, true)
		for _, name := range slices.Sorted(maps.Keys(content.Remotes)) {
			walk(path+"/"+name, content.Remotes[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(records)) {
		walk(name, records[name])
	}
}

// reachableRecords collects the record paths the config's declarations reach:
// every declared top-level record plus every child each reachable record's
// stored content declares, recursively. Whatever a path's stored content looks
// like, reaching it is what lets the orphan scan leave it alone. A false
// value means the declarations below it are unknown, not absent.
func reachableRecords(rs store.Remotes, records map[string]RemoteRecord) map[string]bool {
	reachable := make(map[string]bool, len(records))
	walkRecords(rs, records, func(path string, present bool) {
		reachable[path] = present
	})
	return reachable
}

// UnpulledRecords reports records skipped when this view was composed,
// including missing children in declaration walk order. A later repair is
// visible only to a new load.
func (v StackView) UnpulledRecords() []string { return slices.Clone(v.unpulled) }

// RemoteStates returns the sidecars checked against the bytes in the view.
func (v StackView) RemoteStates() map[string]RemoteState { return maps.Clone(v.remoteStates) }

// orphanWarnings reports stored entries no declared record reaches: the files
// outlived their records, so their profiles can never load and no pull would
// refresh them. Reachability follows stored declarations, so a subtree left
// behind by a renamed or removed record is reported by its root path, once —
// the directory tells the whole story, and the files under it add nothing.
// Content and sidecar entries that could never be record paths are reported
// too: they still sit where enver stores fetched content, and only removal can
// resolve them. The step of a report names every file the record left, so
// following it ends the advisory rather than trading it for one about a file
// the step left out. A remotes directory that cannot be walked yields no
// advisories — the per-record checks already report content they cannot
// inspect.
func orphanWarnings(rs store.Remotes, records map[string]RemoteRecord) []Warning {
	type orphan struct {
		text     string
		toRemove []string
	}
	reachable := reachableRecords(rs, records)
	var order []string
	orphans := map[string]*orphan{}
	report := func(name, text, path string) {
		o, ok := orphans[name]
		if !ok {
			o = &orphan{text: text}
			orphans[name] = o
			order = append(order, name)
		}
		o.toRemove = append(o.toRemove, path)
	}
	_ = filepath.Walk(rs.Root(), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(rs.Root(), path)
		if err != nil {
			return nil
		}
		if rel == "." {
			return nil
		}
		name := filepath.ToSlash(rel)
		if info.IsDir() {
			if present, declared := reachable[name]; declared && !present {
				return filepath.SkipDir
			}
			if reachable[name] || orphans[name] != nil {
				return nil
			}
			report(name, fmt.Sprintf("remote %q: stored content has no record declaring it, so the whole subtree is orphaned and its profiles are not loaded", name), path)
			return filepath.SkipDir
		}
		recordPath, ok := strings.CutSuffix(name, ".yaml")
		if !ok {
			recordPath, ok = strings.CutSuffix(name, ".meta")
		}
		if _, declared := reachable[recordPath]; !ok || declared {
			return nil
		}
		report(recordPath, fmt.Sprintf("remote %q: stored content has no record declaring it, so its profiles are not loaded", recordPath), path)
		return nil
	})
	var out []Warning
	for _, name := range order {
		o := orphans[name]
		out = append(out, Warning{Text: o.text, Hint: apperr.Hint{Text: fmt.Sprintf("remove %s or register the record", strings.Join(o.toRemove, ", "))}})
	}
	return out
}

// InNamespace is project.InNamespace over a config's remotes section; the
// gate and both projections enforce that one rule.
func InNamespace(target string, defined map[string]bool, children map[string]RemoteRecord) bool {
	return project.InNamespace(target, defined, children)
}

// Project rewrites a remote's content into the namespace its record prefixes:
// every profile lands under name+"/", and every extends target inside the
// file's own namespace moves with it — a bare target the file defines, or a
// target under a record the file's own remotes: section declares. A target
// outside that namespace is an error: the file resolves only what it declares,
// never whatever the pulling user happens to have. A no-prefix record names the
// empty prefix instead: its profiles keep their bare upstream names, so
// in-namespace targets already carry their projected form and pass through
// unchanged. The two top-level sections a remote author must not own are
// dropped: default, because which profile is default is the user's decision, and
// remotes, because a remote can never register a fetch. Control characters are
// stripped from every string the content supplies — profile names, extends
// targets, env keys, unset entries, values, comments — since they reach
// terminals, error messages and completion candidates, where an escape sequence
// or an embedded line break can rewrite what the user reads. Only value and
// comment text keeps its newlines: a multi-line value and a multi-line comment
// are structure the config and dotenv formats support, while a name carrying one
// is a rendering hazard and never a legitimate name. Secret marks ride through
// unchanged: a mark is not a secret, and a patch written over a marked remote
// value must stay masked and remain an encrypt candidate. Only what the file
// declares is projected, and the input is left untouched.
func Project(c Config, name string, noPrefix bool) (Config, error) {
	prefix := ""
	if !noPrefix {
		prefix = name + "/"
	}
	defined := make(map[string]bool, len(c.Profiles))
	for pname := range c.Profiles {
		defined[stripControls(pname)] = true
	}
	out := Config{Profiles: make(map[string]Profile, len(c.Profiles))}
	// Sorted so two upstream names that strip to one projected name resolve
	// deterministically, the later spelling winning as a later entry does.
	for _, pname := range slices.Sorted(maps.Keys(c.Profiles)) {
		p := c.Profiles[pname]
		projected := prefix + stripControls(pname)
		ext, err := projectExtends(p.Extends, defined, c.Remotes, prefix)
		if err != nil {
			return Config{}, fmt.Errorf("profile %s: %w", projected, err)
		}
		out.Profiles[projected] = Profile{
			Extends:  ext,
			Unset:    Unsets(stripControlsAll(p.Unset)),
			Env:      projectEnv(p.Env),
			Comments: projectComments(p.Comments),
			Marked:   projectMarks(p.Marked),
		}
	}
	return out, nil
}

// projectExtends rewrites every target the file's namespace defines to its
// prefixed form and refuses the rest: a remote file resolves its own profiles
// and the records its own remotes: section declares, so a target the user or
// another record owns has no meaning inside this file.
func projectExtends(list Extends, defined map[string]bool, children map[string]RemoteRecord, prefix string) (Extends, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := make(Extends, 0, len(list))
	for _, target := range list {
		target = stripControls(target)
		if !InNamespace(target, defined, children) {
			return nil, fmt.Errorf("extends %q, which is outside this file: a remote file resolves only its own profiles and the records in its own remotes: section", target)
		}
		out = append(out, prefix+target)
	}
	return out, nil
}

// stripControlsAll cleans a name list, keeping nil for an empty list so a
// projected profile carries exactly the sections its file did.
func stripControlsAll(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, stripControls(s))
	}
	return out
}

// projectEnv rebuilds an env map under its cleaned names: a key loses every
// control character, since a name is an identifier, while a value keeps its
// newlines, since a value is data. Sorted so two keys that clean to one name
// resolve deterministically instead of by write order.
func projectEnv(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out[stripControls(k)] = stripControlsKeepLines(m[k])
	}
	return out
}

// projectComments rebuilds a comment map: the key names the env key it
// annotates and loses every control character, while the text keeps its lines.
func projectComments(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out[stripControls(k)] = stripControlsKeepLines(m[k])
	}
	return out
}

// projectMarks rebuilds a mark set under its cleaned keys, keeping the nil
// contract: no marks is nil, never an empty map.
func projectMarks(m map[string]bool) map[string]bool {
	var out map[string]bool
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !m[k] {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[stripControls(k)] = true
	}
	return out
}

// stripControls removes every control character; see project.StripControls.
func stripControls(s string) string { return project.StripControls(s) }

// stripControlsKeepLines keeps newlines; see project.StripControlsKeepLines.
func stripControlsKeepLines(s string) string { return project.StripControlsKeepLines(s) }

// remoteWarnings reports the records whose stored content disagrees with the
// source its declaration points at: content fetched from another URL or ref,
// or content with no recorded provenance at all. The declaration is the
// config's remotes: section for a top-level record and the parent's stored
// content for a nested one, and the check recurses through stored
// declarations, so a child its parent re-pointed is named by its own path.
// A checksummed copy can still be read after its declaration changes.
// A record that pins no ref also reports the commit its content came from:
// with no fixed ref, that sha is the only
// thing the stale content can be held to. A record with no content yet has
// nothing to disagree with and contributes nothing.
func remoteWarnings(rs store.Remotes, records map[string]RemoteRecord) []Warning {
	var out []Warning
	for _, name := range slices.Sorted(maps.Keys(records)) {
		out = append(out, divergenceWarnings(rs, name, records[name], name)...)
	}
	return out
}

// divergenceWarnings checks one record's stored content against the source its
// declaration resolves to, then recurses into the children that content
// declares, each checked against the declaration its parent carries. pullTarget
// is the top-level record the re-pull hints name: pull fetches a subtree whole,
// never by a nested path. The sidecar comparison needs no content bytes, so it
// runs on whatever a stat can see; only the recursion into declared children
// needs the file itself, and unreadable or unparseable content ends the walk
// there, where the read seam and composition report the file.
func divergenceWarnings(rs store.Remotes, path string, rec RemoteRecord, pullTarget string) []Warning {
	if _, err := os.Stat(rs.ContentPath(path)); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return []Warning{{
			Text: fmt.Sprintf("remote %q: stored content cannot be inspected (%v)", path, err),
			Hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{pullTarget}}},
		}}
	}
	out := stateDivergenceWarning(rs, path, rec, pullTarget)
	data, _, err := ReadRemoteContent(rs, path, rec)
	if err != nil {
		return out
	}
	content, err := parseConfig("stored content", data)
	if err != nil {
		return out
	}
	for _, name := range slices.Sorted(maps.Keys(content.Remotes)) {
		out = append(out, divergenceWarnings(rs, path+"/"+name, content.Remotes[name], pullTarget)...)
	}
	return out
}

// stateDivergenceWarning compares the sidecar stored for path against the
// source its declaration resolves to, in the voice the top-level check has
// always used, with the unpinned-commit note for a record whose source can
// serve different content at any time.
func stateDivergenceWarning(rs store.Remotes, path string, rec RemoteRecord, pullTarget string) []Warning {
	url, ref, err := source.ResolveRecord(rec.URL, rec.Ref)
	if err != nil {
		label := "[redacted]"
		// Unsupported shorthand can be identified without quoting a parser
		// error, which may contain a private URL or ref.
		if u, ok := plainSourceURL(rec.URL); ok && u.Scheme != "https" && u.Opaque != "" && !strings.ContainsAny(u.Opaque, ":@") {
			label = rec.URL
		}
		return []Warning{{
			Text: fmt.Sprintf("remote %q: the record's source is unusable (%s), so the stored content cannot be verified", path, label),
			Hint: apperr.Hint{Text: fmt.Sprintf("fix the record, then run enver pull %s", pullTarget)},
		}}
	}
	declared, _ := RemoteSourceLabel(url, ref)
	if _, ok := plainSourceURL(rec.URL); !ok {
		declared = "[redacted]"
	}
	meta, _ := ReadRemoteMetadata(rs, path)
	st := meta.RemoteState
	if st.URL == "" {
		return []Warning{{
			Text: fmt.Sprintf("remote %q: content has no pull state to compare, and the record points at %s", path, declared),
			Hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{pullTarget}}},
		}}
	}
	if st.MatchesSource(rec.URL, url, ref) {
		if meta.SelectsTagFor(rec.URL, url, ref) {
			return []Warning{{Text: fmt.Sprintf("remote %q: stored content predates the tag pin", path), Hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{pullTarget}}}}}
		}
		return nil
	}
	stored, safe := RemoteSourceLabel(st.URL, st.Ref)
	stored, declared = source.ChangeLabels(st.SourceForm, st.RefKind, rec.URL, stored, declared)
	warning := fmt.Sprintf("remote %q: content was fetched from %s, but the record now points at %s", path, stored, declared)
	if safe && source.Unpinned(ref) && st.Commit != "" {
		warning += fmt.Sprintf("; the record pins no ref, so that source can serve different content at any time and the stored content is commit %s", st.Commit)
	}
	return []Warning{{
		Text: warning,
		Hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{pullTarget}}},
	}}
}

// RemoteSourceLabel formats only a resolved, credential-free source. A
// sidecar is not validated as a declaration; never echo a parse error or
// guess which parts of a query or fragment are safe to publish.
func RemoteSourceLabel(raw, ref string) (string, bool) {
	u, ok := plainSourceURL(raw)
	if !ok {
		return "[redacted]", false
	}
	switch u.Scheme {
	case "https":
		if u.Hostname() == "" || u.String() != raw {
			return "[redacted]", false
		}
	case "file":
		if u.Host != "" {
			return "[redacted]", false
		}
	default:
		return "[redacted]", false
	}
	declaration := raw
	if strings.Contains(ref, "/") {
		// A resolved raw URL carries the ref between the repo and the file.
		owner, rest, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
		repo, rest, _ := strings.Cut(rest, "/")
		file, ok := strings.CutPrefix(rest, ref+"/")
		if !ok {
			return "[redacted]", false
		}
		declaration = "github:" + owner + "/" + repo + "/" + file
	}
	resolved, pin, err := source.ResolveRecord(declaration, ref)
	if err != nil || resolved != raw || pin != ref {
		return "[redacted]", false
	}
	if ref == "" {
		return raw, true
	}
	return fmt.Sprintf("%s at ref %s", raw, ref), true
}

func plainSourceURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && u.User == nil && !IsSensitive(raw) && !strings.ContainsAny(raw, "?#")
}
