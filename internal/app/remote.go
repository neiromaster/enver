package app

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/project"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

// AddName resolves the record name a source registers under. An explicit name
// is used as given; without one a github source takes its repository name and
// a gist gist-<id>, while https and file sources have none and need --as. A
// derived name that is unusable or already names a record is refused: the user
// did not pick it, so re-registering over an existing record is exactly the
// accident the rule prevents.
func AddName(rawSource, as string, existing map[string]config.RemoteRecord) (string, error) {
	body, ref, err := remote.SplitRef(rawSource)
	if err != nil {
		return "", apperr.Wrap(err, apperr.Usage, err.Error())
	}
	name := as
	derived := as == ""
	if derived {
		if !source.IsGitHub(body) && !source.IsGist(body) {
			kind := "an https:"
			if source.IsFile(body) {
				kind = "a file:"
			}
			return "", apperr.New(apperr.Usage, fmt.Sprintf("a name is required for %s source; pass --as <name>", kind))
		}
		derivedName, ok := source.DefaultName(rawSource)
		if !ok {
			return "", apperr.New(apperr.Usage, "a name is required for this source; pass --as <name>")
		}
		name = derivedName
	}
	checkURL, err := recordURL(body)
	if err != nil {
		return "", apperr.Wrap(err, apperr.Usage, err.Error())
	}
	if err := config.ValidateRemotes(map[string]config.RemoteRecord{name: {URL: checkURL, Ref: ref}}); err != nil {
		if derived {
			return "", apperr.WithHint(apperr.Wrap(err, apperr.Usage, err.Error()), apperr.Hint{Text: "pass --as <name> to register it under another name"})
		}
		return "", apperr.Wrap(err, apperr.Usage, err.Error())
	}
	if derived {
		if _, ok := existing[name]; ok {
			return "", apperr.New(apperr.Usage, fmt.Sprintf("remote %q already exists; pass --as <name> to register it under another name", name))
		}
	}
	return name, nil
}

// AddGuard carries the confirmations a remote add needs beyond a takeover:
// --yes accepts a new host or a dangerous key without asking, and Ask asks
// the one question both share. A nil Ask is a non-interactive run, where
// neither can be accepted without --yes.
type AddGuard struct {
	Yes       bool
	Ask       func(title string, defaultYes bool) (bool, error)
	confirmed bool
}

// errDeclined marks a question the user answered no: the run stops quietly
// with nothing written.
var errDeclined = errors.New("declined")

// confirm asks the single add question when neither --yes nor an earlier
// answer already settled it, and returns refusal when there is nobody to ask.
func (g *AddGuard) confirm(root string, refusal error) error {
	if g.Yes || g.confirmed {
		return nil
	}
	if g.Ask == nil {
		return refusal
	}
	ok, err := g.Ask(fmt.Sprintf("Add remote %q?", root), true)
	if err != nil {
		return apperr.WithHint(err, apperr.Hint{Text: "pass --yes to add the remote without confirming"})
	}
	if !ok {
		return errDeclined
	}
	g.confirmed = true
	return nil
}

// newHostError is the refusal a new host raises before the plan connects to
// it; Pull turns it into a usage error naming the root record.
type newHostError struct{ host string }

func (e newHostError) Error() string { return "declares a new host " + e.host }

// dangerousKeyError is the refusal a key that can change what runs raises
// after the content is fetched and before anything is written.
type dangerousKeyError struct{ list string }

func (e dangerousKeyError) Error() string { return "sets keys that can change what runs: " + e.list }

// hostGuard is the plan's HostPolicy for an add: the root host and every host
// a saved sidecar records are known, and any other host passes through the
// AddGuard question.
type hostGuard struct {
	rootHost string
	known    map[string]bool
	guard    *AddGuard
	root     string
}

func (g *hostGuard) Check(host string) error {
	if host == "" || host == g.rootHost || g.known[host] {
		return nil
	}
	return g.guard.confirm(g.root, newHostError{host: host})
}

// newHostGuard builds the policy of an add for the record rec under name.
func newHostGuard(name string, rec config.RemoteRecord, opts PullOptions) *hostGuard {
	known := map[string]bool{}
	for _, host := range (storedRemotes{rs: opts.View.Store}).Hosts() {
		known[host] = true
	}
	rootHost := ""
	if u, _, err := source.ResolveRecord(rec.URL, rec.Ref); err == nil {
		if parsed, err := url.Parse(u); err == nil {
			rootHost = parsed.Hostname()
		}
	}
	return &hostGuard{rootHost: rootHost, known: known, guard: opts.Guard, root: name}
}

// dangerousKeys lists every key the plan's fetched content sets that can
// change what runs, as <profile>/<KEY>, skipping the keys the record's
// allow_keys grant.
func dangerousKeys(p plan.Plan, allow []string) ([]string, error) {
	docs, err := projectedSteps(p)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range docs {
		for _, name := range slices.Sorted(maps.Keys(d.projected.Profiles)) {
			prof := d.projected.Profiles[name]
			keys := prof.Env.Keys()
			slices.Sort(keys)
			for _, k := range keys {
				if !dangerousKey(k, allow) {
					continue
				}
				entry := string(name) + "/" + k
				if !seen[entry] {
					seen[entry] = true
					out = append(out, entry)
				}
			}
		}
	}
	return out, nil
}

// dangerousKey reports whether k can steer what runs and neither the process
// nor the record's grant allows it. The grant test is the gate's own: a key
// listed under allow_keys answers it case-insensitively.
func dangerousKey(k string, allow []string) bool {
	if slices.ContainsFunc(allow, func(a string) bool { return strings.EqualFold(a, k) }) {
		return false
	}
	return config.DangerousKey(k)
}

// stepDoc is one non-swept step's content decoded and projected into the
// namespace its prefix names.
type stepDoc struct {
	path      string
	projected model.Document
}

// projectedSteps decodes and projects every record the plan walks, in step
// order, the way composition lands it at load.
func projectedSteps(p plan.Plan) ([]stepDoc, error) {
	prefixes := make(map[string]string, len(p.Steps))
	var out []stepDoc
	for _, step := range p.Steps {
		if step.Kind == plan.Sweep {
			continue
		}
		parentPath, recordName := stepParent(step.Path)
		prefix := childPrefix(prefixes[parentPath], recordName, step.Record.NoPrefix)
		prefixes[step.Path] = prefix
		doc, err := model.DecodeRemote(step.Content, step.Path)
		if err != nil {
			return nil, fmt.Errorf("remote %q: %w", step.Path, err)
		}
		projected, err := project.Document(doc, prefix)
		if err != nil {
			return nil, fmt.Errorf("remote %q: %w", step.Path, err)
		}
		out = append(out, stepDoc{path: step.Path, projected: projected})
	}
	return out, nil
}

// stepParent splits a step path into the declaring record's path and the
// record's own name; a top-level step has no parent path.
func stepParent(path string) (parent, name string) {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[:i], path[i+1:]
	}
	return "", path
}

// need is one requirement no layer and no process variable supplies.
type need struct {
	name    string
	profile string
}

// unmetRequirements lists the requires of the plan's profile that neither the
// profile's resolved environment nor the process supplies, in profile and
// declaration order. The prospective stack puts the plan's projected records
// under the user layers, as composition will once the plan is applied.
func unmetRequirements(p plan.Plan, opts PullOptions) ([]need, error) {
	docs, err := projectedSteps(p)
	if err != nil {
		return nil, err
	}
	var remotes, users resolve.Stack
	for _, l := range opts.View.Stack {
		if l.Kind == resolve.Remote {
			if l.Record == p.Root || strings.HasPrefix(l.Record, p.Root+"/") {
				continue
			}
			remotes = append(remotes, l)
		} else {
			users = append(users, l)
		}
	}
	for _, d := range docs {
		remotes = append(remotes, resolve.Layer{Kind: resolve.Remote, Record: d.path, Doc: d.projected})
	}
	stack := slices.Concat(config.OrderRemoteLayers(remotes), users)
	var out []need
	seen := map[need]bool{}
	for _, d := range docs {
		for _, name := range slices.Sorted(maps.Keys(d.projected.Profiles)) {
			prof := d.projected.Profiles[name]
			resolved, resolveErr := stack.Resolve(name)
			for _, req := range prof.Requires {
				if _, set := os.LookupEnv(req.Name); set {
					continue
				}
				if resolveErr == nil && resolved.Env.Has(req.Name) {
					continue
				}
				entry := need{name: req.Name, profile: string(name)}
				if !seen[entry] {
					seen[entry] = true
					out = append(out, entry)
				}
			}
		}
	}
	return out, nil
}

// screenSource spells a step's source the way the trust screen and the plan
// read it: the record's spelling, the ref it pins after an @, and the commit
// in parentheses when one is known.
func screenSource(step plan.Step) string {
	_, ref, err := source.ResolveRecord(step.Record.URL, step.Record.Ref)
	if err != nil {
		ref = step.Record.Ref
	}
	label := step.Record.URL
	if ref != "" {
		label += " @ " + ref
	}
	if step.Commit != "" {
		label += " (commit " + step.Commit + ")"
	}
	return label
}

// renderPlan renders a plan without applying it: what would be fetched, kept
// and swept, the profiles each fetch would bring, the hosts the plan would
// first contact, and its advisories.
func renderPlan(p plan.Plan) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "\nplan for remote %q:\n", p.Root)
	prefixes := make(map[string]string, len(p.Steps))
	for _, step := range p.Steps {
		if step.Kind == plan.Sweep {
			fmt.Fprintf(&b, "  sweep %s\n", step.Path)
			continue
		}
		parentPath, recordName := stepParent(step.Path)
		prefix := childPrefix(prefixes[parentPath], recordName, step.Record.NoPrefix)
		prefixes[step.Path] = prefix
		label := screenSource(step)
		switch step.Kind {
		case plan.Fetch:
			fmt.Fprintf(&b, "  fetch %s ← %s\n", step.Path, label)
			_, projected, err := projectFetched(step.Content, prefix)
			if err != nil {
				return "", fmt.Errorf("remote %q: %w", step.Path, err)
			}
			if names := projected.ProfileNames(); len(names) > 0 {
				fmt.Fprintf(&b, "    profiles: %s\n", strings.Join(names, ", "))
			}
		case plan.Keep:
			fmt.Fprintf(&b, "  keep %s ← %s\n", step.Path, label)
		}
	}
	if len(p.NewHosts) > 0 {
		fmt.Fprintf(&b, "  new hosts: %s\n", strings.Join(p.NewHosts, ", "))
	}
	for _, warning := range p.Warnings {
		fmt.Fprintf(&b, "  warning: %s\n", warning)
	}
	return b.String(), nil
}

// Diff renders the plan updating name would apply and writes nothing.
func Diff(name string, opts PullOptions) (string, error) {
	rec, ok := opts.View.Records()[name]
	if !ok {
		return "", notRegistered(name)
	}
	p, err := buildPlan(name, rec, opts)
	if err != nil {
		return "", err
	}
	return renderPlan(p)
}

// renderTrust renders the screen remote add prints after the plan is applied:
// what was connected, the profiles it brings, what needs the user's attention
// and where to go next. The lines that carry nothing are omitted.
func renderTrust(name string, rec config.RemoteRecord, p plan.Plan, res pullResult, opts PullOptions) (string, error) {
	steps := make(map[string]plan.Step, len(p.Steps))
	for _, s := range p.Steps {
		steps[s.Path] = s
	}
	keys, err := dangerousKeys(p, rec.AllowKeys)
	if err != nil {
		return "", err
	}
	needs, err := unmetRequirements(p, opts)
	if err != nil {
		return "", err
	}
	focus := ""
	if len(needs) > 0 {
		focus = needs[0].profile
	} else {
		focus = firstProfile(&res)
	}
	var b strings.Builder
	var block func(r *pullResult, depth int)
	block = func(r *pullResult, depth int) {
		indent := strings.Repeat("  ", depth)
		step := steps[r.name]
		fmt.Fprintf(&b, "\n%s✓ %s ← %s\n", indent, r.name, screenSource(step))
		for _, change := range r.changes {
			fmt.Fprintf(&b, "%s  %s\n", indent, change)
		}
		if len(r.profiles) > 0 {
			fmt.Fprintf(&b, "%s  profiles: %s\n", indent, strings.Join(r.profiles, ", "))
		}
		if depth == 0 {
			if len(p.NewHosts) > 0 {
				fmt.Fprintf(&b, "  new hosts: %s\n", strings.Join(p.NewHosts, ", "))
			}
			if len(keys) > 0 {
				fmt.Fprintf(&b, "  keys that can change what runs: %s\n", strings.Join(keys, ", "))
			}
			if len(needs) > 0 {
				entries := make([]string, len(needs))
				for i, n := range needs {
					entries[i] = fmt.Sprintf("%s (%s)", n.name, n.profile)
				}
				fmt.Fprintf(&b, "  needs from you: %s\n", strings.Join(entries, ", "))
				fmt.Fprintf(&b, "  hint: %s, or %s\n", opts.command("edit", needs[0].profile), opts.command("import", "<file>", needs[0].profile))
			}
			if focus != "" {
				fmt.Fprintf(&b, "  next: %s\n", opts.command("x", focus, "--", "<command>"))
			}
		}
		for _, warning := range r.warnings {
			fmt.Fprintf(&b, "%s  warning: %s\n", indent, warning)
		}
		for _, child := range r.children {
			block(child, depth+1)
		}
	}
	block(&res, 0)
	return b.String(), nil
}

// firstProfile names the profile the next step runs: the first the pulled
// tree provides, parents before children and sorted within a record.
func firstProfile(r *pullResult) string {
	if len(r.profiles) > 0 {
		return r.profiles[0]
	}
	for _, child := range r.children {
		if name := firstProfile(child); name != "" {
			return name
		}
	}
	return ""
}

// Pin changes the ref a registered record is pinned to. Without a ref it pins
// the record to the commit its sidecar records as downloaded and rewrites the
// sidecar to that pinned source, so the next update finds the stored copy
// current and fetches nothing. With a ref the record points at that ref and
// downloaded provenance stays unchanged until the next update. The layer selection is the
// same as for a removal.
func Pin(name, ref string, opts PullOptions) (string, error) {
	if parent, _, nested := strings.Cut(name, "/"); nested && config.ValidRecordName(parent) {
		return "", apperr.WithHint(fmt.Errorf("remote %q is not a top-level record; nested records are pinned with the record that declares them", name),
			apperr.Hint{Run: &apperr.Command{Verb: "remote pin", Args: []string{parent}}})
	}
	if !config.ValidRecordPath(name) {
		return "", fmt.Errorf("remote name %q is not a valid record name", name)
	}
	from, other, err := layerFor(name, opts)
	if err != nil {
		return "", err
	}
	rec := from.cfg.Remotes[name]
	target, err := config.OpenRemotePin(from.path, name, rec, from.version)
	if err != nil {
		return "", err
	}
	rs := opts.View.Store
	if err := opts.checkRemoteConfig(name, false); err != nil {
		return "", err
	}
	if ref == "" {
		args := []string{name}
		if from.global && (opts.OtherHidden || declaresRemote(other.cfg, name)) {
			args = []string{"--no-local", name}
		}
		ref, err = pinDownloaded(rs, target, name, rec, args)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("\n✓ pinned remote %q to %s\n", name, ref), nil
	}
	url, _, err := source.ResolveRecord(rec.URL, ref)
	if err != nil {
		return "", apperr.Wrap(err, apperr.Usage, err.Error())
	}
	var kind source.RefKind
	if owner, repo, ok := source.GitHubRepo(rec.URL); ok {
		kind = source.GitHubKind(ref, "")
		if kind != source.RefCommit && kind != source.RefHead {
			if err := opts.checkLookup(name, url); err != nil {
				return "", err
			}
			kind, _, err = opts.refResolver()(owner, repo, ref)
			if err != nil {
				return "", apperr.Wrap(err, apperr.Remote, err.Error())
			}
			if kind == source.RefBranch {
				ref = kind.Qualified(ref)
			}
		}
	}
	if kind == source.RefTag && source.GitHubKind(ref, "") == "" {
		err = target.WriteTag(rs, url, ref)
	} else {
		err = target.Write(ref)
	}
	if err != nil {
		return "", err
	}
	if kind == source.RefBranch || kind == source.RefHead {
		return fmt.Sprintf("\n✓ remote %q is tracking %s\n", name, ref), nil
	}
	return fmt.Sprintf("\n✓ pinned remote %q to %s\n", name, ref), nil
}

func pinDownloaded(rs store.Remotes, target config.RemotePin, name string, rec config.RemoteRecord, args []string) (string, error) {
	update := apperr.Hint{Run: &apperr.Command{Verb: "remote update", Args: args}}
	url, ref, err := source.ResolveRecord(rec.URL, rec.Ref)
	if err != nil {
		return "", err
	}
	verified := func() (config.RemoteMetadata, error) {
		meta, err := config.ReadRemoteMetadata(rs, name)
		st := meta.RemoteState
		if err != nil || st.URL != "" && !st.MatchesSource(rec.URL, url, ref) || meta.SelectsTagFor(rec.URL, url, ref) {
			return meta, apperr.New(apperr.Config, fmt.Sprintf("remote %q has no matching download for this source", name)).WithHint(update)
		}
		if st.URL == "" || st.Commit == "" {
			return meta, apperr.New(apperr.Config, fmt.Sprintf("remote %q has no downloaded commit to pin", name)).
				WithHint(apperr.Hint{Run: &apperr.Command{Verb: "remote pin", Args: append(args, "<ref>")}})
		}
		gistMatches := source.IsGist(rec.URL) && (ref == "" || ref == st.Commit)
		if !source.IsGitHub(rec.URL) && !gistMatches {
			return meta, apperr.New(apperr.Config, fmt.Sprintf("remote %q has no matching commit for this source", name)).WithHint(update)
		}
		if _, ok := (storedRemotes{rs: rs}).Content(name, st.SHA256); !ok {
			return meta, apperr.New(apperr.Config, fmt.Sprintf("remote %q has no verified content to pin", name)).WithHint(update)
		}
		return meta, nil
	}
	st, err := verified()
	if err != nil {
		return "", err
	}
	pinnedURL, pinnedRef, err := source.ResolveRecord(rec.URL, st.Commit)
	if err != nil {
		return "", apperr.Wrap(err, apperr.Usage, err.Error())
	}
	var pinned string
	next := st
	next.TagSelections = st.RetainPublishedTag(st.SourceForm, st.RefKind, st.URL, st.Ref)
	next.URL, next.Ref = pinnedURL, pinnedRef
	if source.IsGitHub(rec.URL) {
		next.RefKind = source.RefCommit
	}
	err = target.WriteDownload(rs, next, func() error {
		current, err := verified()
		if err != nil {
			return err
		}
		if current != st {
			return apperr.New(apperr.Config, fmt.Sprintf("remote %q changed while pinning", name)).WithHint(update)
		}
		pinned = st.Commit
		return nil
	})
	if err == nil && pinned == "" {
		return "", apperr.New(apperr.Config, fmt.Sprintf("remote %q disappeared while pinning", name)).WithHint(update)
	}
	if err != nil {
		return "", err
	}
	return pinned, nil
}

// RemoteLookups are the network seams a listing refresh compares each record
// with; nil leaves that lookup out.
type RemoteLookups struct {
	ResolveGitHubRef source.RefResolver
	Tags             func(owner, repo string) ([]string, bool)
	HeadCommit       func(owner, repo string) string
}

// RefreshRemoteStatuses compares against the selected branch, the default
// branch (HEAD and commits), or the available versions of a release tag.
func RefreshRemoteStatuses(rows []RemoteStatus, lookups RemoteLookups) []RemoteStatus {
	out := slices.Clone(rows)
	for i := range out {
		row := &out[i]
		owner, repo, ok := source.GitHubRepo(row.URL)
		if !ok {
			continue
		}
		kind := source.GitHubKind(row.Ref, row.RefKind)
		var tip string
		if kind == "" || kind == source.RefBranch {
			if lookups.ResolveGitHubRef == nil {
				continue
			}
			var err error
			kind, tip, err = lookups.ResolveGitHubRef(owner, repo, kind.Qualified(row.Ref))
			if err != nil {
				continue
			}
		}
		row.setKind(kind)
		current := row.Commit
		switch kind {
		case source.RefTag:
			tag := strings.TrimPrefix(row.Ref, "refs/tags/")
			if lookups.Tags != nil && source.IsVersionTag(tag) {
				if names, listed := lookups.Tags(owner, repo); listed {
					if newer, ok := source.NewerTag(tag, names); ok {
						row.Update = newer
					}
				}
			}
			continue
		case source.RefCommit, source.RefHead:
			if kind == source.RefCommit {
				current = row.Ref
			}
			if current != "" && lookups.HeadCommit != nil {
				tip = lookups.HeadCommit(owner, repo)
			}
		}
		if current != "" && tip != "" && !strings.EqualFold(current, tip) {
			row.Update = tip
		}
	}
	return out
}
