// Package plan builds what a pull of one remote record would do with its
// declaration tree: the steps to fetch or keep, the stored records no longer
// declared to sweep, the hosts the plan contacts, and the advisories.
//
// Building a plan writes nothing. It reads the saved side through Stored,
// contacts the network through Fetch, asks Policy about every host before
// connecting to it, and hands each record's content to Gate, so a pull, a dry
// run and a diff share one walk.
package plan

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/project"
	"github.com/neiromaster/enver/internal/remote/source"
)

// Tree limits: the unique sources one record may declare below it, the sum of
// their content, and the length of the longest chain of declarations.
const (
	MaxRecords   = 64
	MaxTreeBytes = 16 << 20
	MaxDepth     = 8
)

// Limits caps one record's tree.
type Limits struct {
	Records int // unique sources
	Bytes   int // sum of their content
	Depth   int // longest chain of declarations
}

// DefaultLimits is the cap a zero Limits asks for.
var DefaultLimits = Limits{Records: MaxRecords, Bytes: MaxTreeBytes, Depth: MaxDepth}

func (l Limits) orDefault() Limits {
	if l.Records <= 0 {
		l.Records = MaxRecords
	}
	if l.Bytes <= 0 {
		l.Bytes = MaxTreeBytes
	}
	if l.Depth <= 0 {
		l.Depth = MaxDepth
	}
	return l
}

// StepKind says what applying a step does.
type StepKind int

const (
	Fetch StepKind = iota // download and check
	Keep                  // the saved copy stands, touch nothing
	Sweep                 // stored content no record declares any more, remove it
)

func (k StepKind) String() string {
	switch k {
	case Fetch:
		return "fetch"
	case Keep:
		return "keep"
	case Sweep:
		return "sweep"
	}
	return "unknown"
}

// Step is one record the plan acts on.
type Step struct {
	RefKind source.RefKind
	Path    string // "presets", "presets/base"
	Kind    StepKind
	Record  model.Record
	Content []byte // Fetch: the bytes fetched; Keep: the saved bytes
	Commit  string // the sha the source resolved to; "" when none is known
	Change  string // why the step is not Keep: "new", "re-pointed from …", `renamed from "…"`
	// RenamedFrom is the old spelling of a record whose declaration now
	// spells the path differently; applying the step clears it before writing.
	RenamedFrom string
}

// Plan is what a pull of the record Root would do.
type Plan struct {
	RootState *State // root metadata observed before fetching, checked at publication
	Root      string
	Steps     []Step   // in walk order, parents before children; Sweep steps last
	Hosts     []string // hosts the plan contacts, sorted, no repeats
	NewHosts  []string // hosts of Hosts no saved record knows and the user did not name
	Warnings  []string // what the gate and the fold admit with an advisory
}

// State is the sidecar a saved record carries: the resolved source it was
// pulled from and the commit that source resolved to.
type State struct {
	RenameDigest string
	SourceForm   string
	source.TagSelections
	RefKind source.RefKind
	SHA256  string
	URL     string
	Ref     string
	Commit  string
}

// Stored is the saved side of the tree as the plan reads it. The plan imports
// neither os nor store, so the caller answers every question about what is on
// disk, keyed by record path.
type Stored interface {
	// State returns the sidecar saved for path.
	State(path string) (State, bool)
	// Content returns the saved bytes only if they match the sidecar checksum.
	Content(path, checksum string) ([]byte, bool)
	// Spelling reports whether the saved files for path sit spelled exactly as
	// path spells them and, when they sit under another spelling, that old
	// record path.
	Spelling(path string) (exact bool, old string)
	// Paths returns every valid record path with saved content under root.
	Paths(root string) []string
	// Hosts returns the fetch hosts saved sidecars record.
	Hosts() []string
}

type noStored struct{}

func (noStored) State(string) (State, bool)            { return State{}, false }
func (noStored) Content(string, string) ([]byte, bool) { return nil, false }
func (noStored) Spelling(string) (bool, string)        { return false, "" }
func (noStored) Paths(string) []string                 { return nil }
func (noStored) Hosts() []string                       { return nil }

// HostPolicy decides whether the plan may contact host. A refusal reads as
// the sentence after the record's name: the plan reports it as
// `remote "<name>" <err>`, with the policy's class when it has one and the
// remote class otherwise.
type HostPolicy interface{ Check(host string) error }

// GateOpts is what the gate needs to judge one record's content.
type GateOpts struct {
	Record    string
	NoPrefix  bool
	Existing  map[string]bool
	AllowKeys []string
}

// GateFunc is the content gate: it refuses content that may not be stored and
// returns the advisories that do not refuse it.
type GateFunc func(content []byte, opts GateOpts) (warnings []string, err error)

// Options are the seams and inputs of one Build.
type Options struct {
	ResolveGitHubRef source.RefResolver
	AutoTag          bool
	UnresolvedHead   bool

	// Stored is the saved side; nil reads as nothing saved.
	Stored Stored
	// Existing holds the profile names outside the subtree, for the gate's
	// collision check. Build does not change it.
	Existing map[string]bool
	Fetch    func(url string, exactEndpoint bool) ([]byte, error)
	// GistHead resolves a gist's current revision; nil skips the lookup.
	GistHead func(rawURL string) (pinned, revision string)
	// Gate admits or refuses each record's content; required.
	Gate GateFunc
	// Policy vets every host before the plan connects to it; nil allows all.
	Policy HostPolicy
	// Consent covers content hosts named by declarations, not the provider API.
	Consent HostPolicy
	// Limits caps the tree; zero fields take DefaultLimits.
	Limits Limits
}

type download struct {
	url   string
	exact bool
}

type resolution struct {
	download
	commit string
}

type sourceKey struct {
	url, ref string
	form     string
}

type node struct {
	path      string
	prefix    string
	raw       model.Document
	projected model.Document
}

type builder struct {
	opts       Options
	limits     Limits
	stored     Stored
	rootState  State
	rootAllow  []string
	rootHost   string
	existing   map[string]bool
	knownHosts map[string]bool
	bareKinds  map[sourceKey]source.RefKind
	resolved   map[sourceKey]resolution
	downloads  map[download][]byte
	freshBytes int
	charged    map[sourceKey]charge
	totalBytes int
	records    int
	hostSet    map[string]bool
	reached    map[string]bool
	renamedOld []string
	nodes      []*node
	steps      []Step
	warnings   []string
}

// Build walks the declaration tree of rec under the record name root and
// returns what pulling it would do. A refusal leaves nothing changed: the
// plan writes nothing at any point.
func Build(root string, rec model.Record, opts Options) (Plan, error) {
	if opts.Fetch == nil {
		return Plan{}, apperr.New(apperr.General, "plan: fetch is required")
	}
	if opts.Gate == nil {
		return Plan{}, apperr.New(apperr.General, "plan: gate is required")
	}
	st := opts.Stored
	if st == nil {
		st = noStored{}
	}
	existing := make(map[string]bool, len(opts.Existing))
	for name, taken := range opts.Existing {
		existing[name] = taken
	}
	known := map[string]bool{}
	for _, host := range st.Hosts() {
		known[host] = true
	}
	b := &builder{
		opts:       opts,
		limits:     opts.Limits.orDefault(),
		stored:     st,
		rootAllow:  rec.AllowKeys,
		existing:   existing,
		knownHosts: known,
		bareKinds:  map[sourceKey]source.RefKind{},
		resolved:   map[sourceKey]resolution{},
		downloads:  map[download][]byte{},
		charged:    map[sourceKey]charge{},
		hostSet:    map[string]bool{},
		reached:    map[string]bool{},
	}
	if err := b.record(root, root, rec, childPrefix("", root, rec.NoPrefix), nil, nil, true); err != nil {
		return Plan{}, err
	}
	if err := b.checkBytes(b.totalBytes); err != nil {
		return Plan{}, err
	}
	if err := b.checkTree(); err != nil {
		return Plan{}, err
	}
	b.sweep(root)

	out := Plan{RootState: new(b.rootState), Root: root, Steps: b.steps, Warnings: b.warnings}
	out.Hosts = slices.Sorted(maps.Keys(b.hostSet))
	for _, host := range out.Hosts {
		if host != b.rootHost && !known[host] {
			out.NewHosts = append(out.NewHosts, host)
		}
	}
	return out, nil
}

type keepInfo struct {
	kind    source.RefKind
	content []byte
	commit  string
	change  string
	old     string
	kept    bool
}

// classify decides whether the saved copy of path stands. A child is kept when
// its saved files sit spelled exactly as declared and its sidecar names the
// source the declaration resolves to. The root is the record this run is
// about: while its ref floats it is fetched on every run, and only a pinned
// root with a matching sidecar is kept. Without stored provenance the step is
// new; a sidecar naming another source is re-pointed; a stored entry under
// another spelling is a rename, fetched fresh with the old spelling cleared;
// content that vanished refetches silently.
func (b *builder) classify(path string, rec model.Record, url, ref string, isRoot bool) keepInfo {
	st, ok := b.stored.State(path)
	if isRoot {
		b.rootState = st
	}
	exact, old := b.stored.Spelling(path)
	selected := ok && isRoot && !b.opts.AutoTag && st.SelectsTagFor(rec.URL, url, ref)
	matches := ok && st.URL == url && st.Ref == ref && source.MatchesForm(st.SourceForm, st.RefKind, rec.URL)
	if !exact && old != "" {
		info := keepInfo{change: fmt.Sprintf("renamed from %q", old), old: old}
		if selected {
			info.kind = source.RefTag
		} else if matches && source.IsGitHub(rec.URL) {
			info.kind = source.GitHubKind(ref, st.RefKind)
		}
		return info
	}
	if selected {
		info := keepInfo{kind: source.RefTag, change: "new"}
		if st.URL != "" {
			info.change = fmt.Sprintf("re-pointed from %s to %s", recordSource(st.URL, st.RefKind.Qualified(st.Ref)), recordSource(rec.URL, source.RefTag.Qualified(ref)))
		}
		return info
	}
	if !ok || st.URL == "" {
		return keepInfo{change: "new"}
	}
	if !matches {
		before, after := source.ChangeLabels(st.SourceForm, st.RefKind, rec.URL, recordSource(st.URL, st.Ref), recordSource(rec.URL, rec.Ref))
		return keepInfo{change: fmt.Sprintf("re-pointed from %s to %s", before, after)}
	}
	info := keepInfo{}
	// Old gist downloads allowed endpoint changes even when a revision
	// was saved, and the same URL/ref could have been literal HTTPS.
	if st.SourceForm == "" && source.CouldBeGist(url, ref) {
		return info
	}
	pinned := !source.Unpinned(ref)
	if source.IsGitHub(rec.URL) {
		info.kind = source.GitHubKind(ref, st.RefKind)
		pinned = info.kind == source.RefCommit || info.kind == source.RefTag
		// A literal raw URL can also carry a HEAD label. Inferring the
		// namespace from the new declaration cannot authenticate old bytes.
		if st.SourceForm == "" && st.RefKind == "" {
			return info
		}
		if info.kind == "" || pinned && !source.IsCommit(st.Commit) {
			return info
		}
	}
	if !exact || isRoot && !pinned || st.SHA256 == "" {
		return info
	}
	if content, ok := b.stored.Content(path, st.SHA256); ok {
		info.content, info.commit, info.kept = content, st.Commit, true
	}
	return info
}

func (b *builder) record(path, name string, rec model.Record, prefix string, chainNames []string, chainSources []sourceKey, isRoot bool) error {
	u, ref, err := source.ResolveRecord(rec.URL, rec.Ref)
	if err != nil {
		return remoteErr(fmt.Errorf("remote %q: %w", path, err))
	}
	// A file: record reads the user's own disk: it has no host to check and
	// costs nothing against the tree limits, while the records it declares are
	// walked by the common rules.
	local := source.IsFile(rec.URL)
	nextNames := slices.Clone(chainNames)
	if !local {
		nextNames = append(nextNames, name)
		if len(nextNames) > b.limits.Depth {
			return apperr.New(apperr.Remote, fmt.Sprintf("remote tree exceeds the depth limit of %d: %s", b.limits.Depth, strings.Join(nextNames, " -> ")))
		}
	}
	info := b.classify(path, rec, u, ref, isRoot)
	owner, repo, github := source.GitHubRepo(rec.URL)
	if github {
		info.kind = source.GitHubKind(ref, info.kind)
		if isRoot && b.opts.AutoTag {
			info.kind = source.RefTag
		}
	}
	key := sourceKey{url: u, ref: ref, form: source.Form(rec.URL)}
	hint := ""
	if github && info.kind == "" {
		// A qualified lookup cannot prove that the bare name is unambiguous.
		info.kind = b.bareKinds[key]
		if info.kind == "" {
			if err := b.checkHost(name, u); err != nil {
				return err
			}
			info.kind, hint, err = b.resolveRef(name, owner, repo, ref)
			if err != nil {
				return err
			}
			b.bareKinds[key] = info.kind
		}
	}
	if github && (info.kind == source.RefBranch || info.kind == source.RefTag) {
		key.url, key.ref, err = source.ResolveRecord(rec.URL, info.kind.Qualified(ref))
		if err != nil {
			return fetchErr(name, err)
		}
	}
	if slices.Contains(chainSources, key) {
		return apperr.New(apperr.Remote, fmt.Sprintf("remote %q: its declaration tree loops back to a source this pull is already fetching: %s", path, strings.Join(nextNames, " -> ")))
	}
	nextSources := append(slices.Clone(chainSources), key)
	if _, seen := b.charged[key]; !seen && !local {
		b.records++
		if b.records > b.limits.Records {
			return apperr.New(apperr.Remote, fmt.Sprintf("remote tree exceeds the %d record limit (%d)", b.limits.Records, b.records))
		}
	}
	content, commit := info.content, info.commit
	if !info.kept {
		r, ok := b.resolved[key]
		if !ok {
			r, err = b.resolve(name, rec.URL, key, info.kind, hint, isRoot)
			if err != nil {
				return err
			}
			b.resolved[key] = r
		}
		commit = r.commit
		content, ok = b.downloads[r.download]
		if !ok {
			if err := b.checkHost(name, r.url); err != nil {
				return err
			}
			content, err = b.opts.Fetch(r.url, r.exact)
			if err != nil {
				return fetchErr(name, err)
			}
			b.downloads[r.download] = content
		}
		if host := hostOf(r.url); host != "" {
			b.hostSet[host] = true
		}
	}
	if isRoot {
		b.rootHost = hostOf(u)
	}
	if !local {
		if err := b.charge(key, len(content), !info.kept); err != nil {
			return err
		}
	}
	warnings, err := b.opts.Gate(content, GateOpts{
		Record:    path,
		NoPrefix:  prefix == "",
		Existing:  b.existing,
		AllowKeys: b.rootAllow,
	})
	if err != nil {
		if isGistPage(u) {
			err = apperr.WithHint(fmt.Errorf("%w: that is the gist page, not a config", err),
				apperr.Hint{Text: "name a file of the gist: gist:<owner>/<id>[/<file>]"})
		}
		return remoteErr(err)
	}
	b.warnings = append(b.warnings, warnings...)

	doc, err := model.DecodeRemote(content, "remote content")
	if err != nil {
		return remoteErr(fmt.Errorf("remote %q: %w", path, err))
	}
	projected, err := project.Document(doc, prefix)
	if err != nil {
		return remoteErr(fmt.Errorf("remote %q: %w", path, err))
	}
	for name := range projected.Profiles {
		b.existing[string(name)] = true
	}
	kind := Fetch
	if info.kept {
		kind = Keep
	}
	b.steps = append(b.steps, Step{
		Path:        path,
		Kind:        kind,
		Record:      rec,
		Content:     content,
		Commit:      commit,
		RefKind:     info.kind,
		Change:      info.change,
		RenamedFrom: info.old,
	})
	b.reached[path] = true
	if info.old != "" {
		b.renamedOld = append(b.renamedOld, info.old)
	}
	b.nodes = append(b.nodes, &node{path: path, prefix: prefix, raw: doc, projected: projected})
	for _, childName := range slices.Sorted(maps.Keys(doc.Remotes)) {
		child := doc.Remotes[childName]
		name := string(childName)
		if err := b.record(path+"/"+name, name, child, childPrefix(prefix, name, child.NoPrefix), nextNames, nextSources, false); err != nil {
			return err
		}
	}
	return nil
}

func (b *builder) checkHost(name, u string) error {
	if err := CheckHost(b.opts.Policy, name, u); err != nil {
		return err
	}
	return CheckHost(b.opts.Consent, name, u)
}

func CheckHost(policy HostPolicy, name, u string) error {
	if host := hostOf(u); policy != nil && host != "" {
		if err := policy.Check(host); err != nil {
			return policyErr(name, err)
		}
	}
	return nil
}

func (b *builder) resolve(name, raw string, key sourceKey, kind source.RefKind, hint string, root bool) (resolution, error) {
	u, ref := key.url, key.ref
	if owner, repo, github := source.GitHubRepo(raw); github {
		switch {
		case kind == source.RefCommit:
			hint = ref
		case kind == source.RefHead && root && b.opts.UnresolvedHead:
			if b.rootState.URL != "" {
				return resolution{}, remoteErr(fmt.Errorf("remote %q: cannot replace a saved snapshot without resolving GitHub HEAD", name))
			}
		case hint == "":
			if err := b.checkHost(name, u); err != nil {
				return resolution{}, err
			}
			_, sha, err := b.resolveRef(name, owner, repo, ref)
			if err != nil {
				return resolution{}, err
			}
			hint = sha
		}
		if hint != "" {
			var err error
			u, _, err = source.ResolveRecord(raw, hint)
			if err != nil {
				return resolution{}, fetchErr(name, err)
			}
		}
	} else if source.IsGist(raw) {
		hint = ref
		if ref == "" && b.opts.GistHead != nil {
			if err := b.checkHost(name, u); err != nil {
				return resolution{}, err
			}
			if err := CheckHost(b.opts.Policy, name, source.GitHubAPI); err != nil {
				return resolution{}, err
			}
			if url, rev := b.opts.GistHead(u); rev != "" {
				u, hint = url, rev
			}
		}
	}
	return resolution{download: download{url: u, exact: hint != ""}, commit: hint}, nil
}

func (b *builder) resolveRef(name, owner, repo, ref string) (source.RefKind, string, error) {
	if b.opts.ResolveGitHubRef == nil {
		return "", "", remoteErr(fmt.Errorf("remote %q: missing GitHub ref resolver", name))
	}
	if err := CheckHost(b.opts.Policy, name, source.GitHubAPI); err != nil {
		return "", "", err
	}
	kind, hint, err := b.opts.ResolveGitHubRef(owner, repo, ref)
	if err != nil {
		return "", "", fetchErr(name, err)
	}
	expected := source.GitHubKind(ref, "")
	validKind := kind == expected
	if expected == "" {
		validKind = kind == source.RefBranch || kind == source.RefTag
	}
	if !source.IsCommit(hint) || !validKind {
		return "", "", remoteErr(fmt.Errorf("remote %q: incomplete GitHub ref resolution", name))
	}
	return kind, hint, nil
}

type charge struct {
	size  int
	fresh bool
}

// A later fetch replaces a Keep charge, even if the fresh body is smaller.
// Only the fresh subtotal is irreversible before the walk ends.
func (b *builder) charge(key sourceKey, n int, fetched bool) error {
	prev, seen := b.charged[key]
	if seen && (prev.fresh || !fetched) {
		return nil
	}
	b.charged[key] = charge{n, fetched}
	b.totalBytes += n - prev.size
	if fetched {
		b.freshBytes += n
	}
	return b.checkBytes(b.freshBytes)
}

func (b *builder) checkBytes(n int) error {
	if n > b.limits.Bytes {
		return apperr.New(apperr.Remote, fmt.Sprintf("remote tree exceeds the %s limit", bytesLabel(b.limits.Bytes)))
	}
	return nil
}

// checkTree applies the rules that see the whole tree: every projected extends
// target of the pulled subtree must resolve inside it, and the fold's
// duplicate-name advisories ride along as warnings.
func (b *builder) checkTree() error {
	defined := map[model.ProfileName]bool{}
	for _, n := range b.nodes {
		for name := range n.projected.Profiles {
			defined[name] = true
		}
	}
	for _, n := range b.nodes {
		for _, name := range slices.Sorted(maps.Keys(n.projected.Profiles)) {
			for _, target := range n.projected.Profiles[name].Extends {
				if defined[target] {
					continue
				}
				return danglingError(n.path, string(name), string(target), n.prefix, n.raw.Remotes)
			}
		}
	}
	owner := map[string]string{}
	for _, n := range b.nodes {
		for _, name := range slices.Sorted(maps.Keys(n.projected.Profiles)) {
			profile := string(name)
			if prev, taken := owner[profile]; taken {
				b.warnings = append(b.warnings, fmt.Sprintf("remote %q: its profile %q collides with the same profile name already loaded from remote %q; the fold runs parent-first then in sorted record order, so %q wins", n.path, profile, prev, n.path))
			}
			owner[profile] = n.path
		}
	}
	return nil
}

func danglingError(record, name, target, prefix string, declared map[model.RecordName]model.Record) error {
	miss := fmt.Sprintf("remote %q: profile %q extends %q, which no profile in the pulled subtree defines", record, name, target)
	raw := target
	if prefix != "" {
		raw = strings.TrimPrefix(target, prefix+"/")
	}
	head, _, _ := strings.Cut(raw, "/")
	child, ok := declared[model.RecordName(head)]
	if !ok {
		return apperr.New(apperr.Remote, miss+"; a remote file resolves only its own profiles and the records in its own remotes: section")
	}
	if child.NoPrefix {
		return apperr.New(apperr.Remote, fmt.Sprintf("%s; the file declares record %q without a prefix, and a no-prefix record contributes no name segment, so its profiles never sit under the record's own name", miss, head))
	}
	return apperr.New(apperr.Remote, fmt.Sprintf("%s; the file declares record %q, but no profile of it lands at that name", miss, head))
}

// sweep appends a Sweep step for every saved record under root the walk no
// longer reached. Entries under an old spelling the walk renamed away are left
// to that Fetch step, which clears them before writing the declared spelling.
func (b *builder) sweep(root string) {
	stale := map[string]bool{}
	for _, path := range b.stored.Paths(root) {
		if b.reached[path] || !strings.HasPrefix(path, root+"/") || !validRecordPath(path) {
			continue
		}
		if underAny(path, b.renamedOld) {
			continue
		}
		stale[path] = true
	}
	for _, path := range slices.Sorted(maps.Keys(stale)) {
		b.steps = append(b.steps, Step{Path: path, Kind: Sweep})
	}
}

func underAny(path string, prefixes []string) bool {
	for _, old := range prefixes {
		if path == old || strings.HasPrefix(path, old+"/") {
			return true
		}
	}
	return false
}

func validRecordPath(path string) bool {
	if path == "" {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if !model.ValidRecordName(segment) {
			return false
		}
	}
	return true
}

// childPrefix is the namespace a record's profiles land under inside the
// subtree, given the namespace its parent lands under. A no-prefix record
// contributes no segment of its own.
func childPrefix(parent, name string, noPrefix bool) string {
	if noPrefix {
		return parent
	}
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func isGistPage(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == "https" && u.Host == "gist.github.com"
}

// recordSource names a record's source the way a summary does: the spelling
// the record holds, with the ref it resolves to when the source carries one.
func recordSource(rawURL, ref string) string {
	_, resolved, err := source.ResolveRecord(rawURL, ref)
	if err != nil {
		resolved = ref
	}
	if resolved == "" {
		return rawURL
	}
	return rawURL + " at ref " + resolved
}

func bytesLabel(n int) string {
	switch {
	case n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	case n%(1<<10) == 0:
		return fmt.Sprintf("%d KiB", n>>10)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

// remoteErr gives err the remote class unless it already carries one: a walk
// refusal is about the source it fetched from and the content it got.
func remoteErr(err error) error {
	if err == nil || apperr.CodeOf(err) != apperr.General {
		return err
	}
	return apperr.Wrap(err, apperr.Remote, err.Error())
}

// fetchErr reports a failed fetch under the record's name. A fetch that
// refused a private address is a policy refusal — the address it would have
// connected to is what the policy is about — so its sentence follows the
// record's name the way a HostPolicy error does.
func fetchErr(name string, err error) error {
	var refusal interface{ PrivateAddress() string }
	if errors.As(err, &refusal) {
		return policyErr(name, err)
	}
	return remoteErr(fmt.Errorf("remote %q: %w", name, err))
}

// policyErr reports a policy refusal under the record's name. The policy's own
// class and hint survive; a plain error becomes a remote-class refusal.
func policyErr(name string, err error) error {
	code := apperr.CodeOf(err)
	if code == apperr.General {
		code = apperr.Remote
	}
	return apperr.Wrap(err, code, fmt.Sprintf("remote %q %s", name, err.Error()))
}
