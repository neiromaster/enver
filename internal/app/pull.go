package app

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app/remotes"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote"
	"github.com/neiromaster/enver/internal/remote/fetch"
	"github.com/neiromaster/enver/internal/remote/gate"
	"github.com/neiromaster/enver/internal/remote/plan"
	"github.com/neiromaster/enver/internal/remote/source"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
	"gopkg.in/yaml.v3"
)

// PullOptions is one pull run: the layer it writes, the view it judges fetched
// content against, and the seams tests inject.
type PullOptions struct {
	Policy           plan.HostPolicy
	ResolveGitHubRef source.RefResolver
	autoTag          bool
	unresolvedHead   bool
	rootMetadata     *rootSnapshot
	// TargetIsGlobal selects the layer a registration writes: the global config
	// by default, the project's .enver.yaml under --local.
	TargetIsGlobal bool
	// TargetLabel names the layer a registration writes when it is neither user
	// layer — the --file target, spelled the way the invocation typed it. Empty
	// keeps the existing user-layer names in every message.
	TargetLabel string
	// NoPrefix registers the remote with bare upstream names. It is a
	// registration mode, not an update one: a stored record owns its mode.
	NoPrefix bool
	// Force accepts a takeover without asking.
	Force bool
	// View is every layer plus the projection of every pulled remote. Its
	// records are the effective ones, and the gate reads its profile names to
	// see collisions with any remote or user profile.
	View config.StackView
	// Target and TargetPath are the file the pull writes and its parsed view;
	// Other and OtherPath are the layer it leaves alone. A registration writes
	// the record to Target, while the takeover check judges the effective record
	// in View, which is whichever layer wins.
	Target, Other               config.Config
	TargetPath, OtherPath       string
	TargetVersion, OtherVersion config.Version
	// LayerPinned marks an explicit -g/--local choice, so a removal targets that
	// layer instead of the closest declaration.
	LayerPinned bool
	// OtherHidden marks the other layer as out of view, as --no-local puts the
	// project file for a removal: the write layer is then the only declaration a
	// removal may target, while the hidden layer's record still protects stored
	// content from deletion.
	OtherHidden bool
	// Confirm asks the user about a takeover; nil on a non-interactive path,
	// where Force is the only way through. A nil error with ok=false aborts.
	Confirm func(msg string, def bool) (bool, error)
	// Guard gates a registration's new hosts and dangerous keys: --yes
	// accepts them, Ask asks about both with one question, and a nil Ask is a
	// non-interactive run where neither is accepted without --yes. It is set
	// only for remote add; an update leaves both unchecked.
	Guard *AddGuard
	// DryRun builds the plan and renders it without writing anything; no
	// question is asked and no guard refuses.
	DryRun bool
	// AllowPrivate lets a pull connect to loopback, link-local, CGNAT and
	// private addresses, which the fetcher refuses otherwise.
	AllowPrivate bool
	// Fetch downloads a resolved source; nil means the default fetcher built
	// with AllowPrivate. Tests inject it to make a pull hermetic and to fail one
	// on purpose.
	Fetch func(url string, exactEndpoint bool) ([]byte, error)
	// GistHead resolves the revision a gist head serves; nil uses the default fetcher.
	// Tests inject it so a pull never reaches the network.
	GistHead func(rawURL string) (pinned, revision string)
	// Tags lists the tag names of a github repository, reporting false when the
	// API could not be asked; nil asks the default fetcher. It feeds the default
	// pin of a github source registered without a ref.
	Tags func(owner, repo string) (tags []string, ok bool)
	// HeadCommit resolves the commit a github repository's HEAD points at, ""
	// when unknown; nil asks the default fetcher. It is the default pin's
	// fallback when the repository has no tag.
	HeadCommit func(owner, repo string) string
	// Command spells the enver command a summary of this run suggests, with the
	// flags of the session, which only the shell knows; nil spells it with no
	// flags.
	Command func(verb string, args ...string) string
}

// command spells one enver command for a summary through the builder the
// shell passed, or bare when none was passed.
func (o PullOptions) command(verb string, args ...string) string {
	if o.Command != nil {
		return o.Command(verb, args...)
	}
	return strings.Join(append([]string{"enver", verb}, args...), " ")
}

func (opts PullOptions) applyOptions(reg *remotes.Registration) remotes.Options {
	return remotes.Options{Store: opts.View.Store, ConfigPaths: []string{opts.TargetPath, opts.OtherPath}, Registration: reg}
}

func (opts PullOptions) checkRemoteConfig(name string, removeTree bool) error {
	guard, err := config.ProtectConfigs(opts.TargetPath, opts.OtherPath)
	if err != nil {
		return err
	}
	return guard.Check(opts.View.Store, name, removeTree)
}

// Pull registers a source under name in the target layer and fetches it. A name
// the target already declares is re-registered: the summary prints the source it
// pointed at and the one it points at now, and when user-layer patch profiles
// under the prefix exist, a changed source or pull mode is a takeover, shown and
// confirmed first — either one changes which content the user's credentials
// compose with, which is exactly the moment that must not happen silently.
//
// Nothing is written until the fetch and the gate both accept the content: a
// refused upstream leaves the record, the stored content, and the sidecar as
// they were.
func Pull(rawSource, name string, opts PullOptions) (string, error) {
	if opts.Target.Sealed {
		return "", fmt.Errorf("sealed snapshots cannot register remotes")
	}
	body, ref, err := remote.SplitRef(rawSource)
	if err != nil {
		return "", err
	}
	if body, err = recordURL(body); err != nil {
		return "", err
	}
	var notes []string
	if ref == "" {
		if source.IsGitHub(body) {
			u, _, err := source.ResolveRecord(body, "")
			if err != nil {
				return "", err
			}
			if err := opts.checkLookup(name, u); err != nil {
				return "", err
			}
		}
		ref, notes = defaultRef(body, opts)
		opts.autoTag = source.IsGitHub(body) && source.IsVersionTag(ref)
		opts.unresolvedHead = source.IsGitHub(body) && ref == ""
	}
	rec := config.RemoteRecord{URL: body, Ref: ref, NoPrefix: opts.NoPrefix}
	// A re-pull of the same source keeps the keys the user granted it; a
	// grant is about whose content it trusts, so pointing the record at
	// another source drops it.
	if existing, ok := opts.Target.Remotes[name]; ok && existing.URL == body {
		rec.AllowKeys = existing.AllowKeys
	}
	if err := checkNewRecord(name, rec, opts); err != nil {
		return "", err
	}
	changes, proceed, err := confirmTakeover(name, rec, &opts)
	if err != nil {
		return "", err
	}
	if !proceed {
		return "", nil
	}
	p, err := buildPlan(name, rec, opts)
	if err != nil {
		if errors.Is(err, errDeclined) {
			return "", nil
		}
		var hostRefusal newHostError
		if errors.As(err, &hostRefusal) {
			return "", addRefusal(name, hostRefusal)
		}
		return "", err
	}
	if opts.Guard != nil && !opts.DryRun {
		keys, err := dangerousKeys(p, rec.AllowKeys)
		if err != nil {
			return "", err
		}
		if len(keys) > 0 {
			if err := opts.Guard.confirm(name, dangerousKeyError{list: strings.Join(keys, ", ")}); err != nil {
				if errors.Is(err, errDeclined) {
					return "", nil
				}
				var keyRefusal dangerousKeyError
				if errors.As(err, &keyRefusal) {
					return "", addRefusal(name, keyRefusal)
				}
				return "", err
			}
		}
	}
	if opts.DryRun {
		return renderPlan(p)
	}
	if err := remotes.Apply(p, opts.applyOptions(&remotes.Registration{Path: opts.TargetPath, TargetVersion: opts.TargetVersion, Name: name, Record: rec})); err != nil {
		return "", err
	}
	res, err := summarizePlan(p)
	if err != nil {
		return "", err
	}
	res.warnings = append(notes, res.warnings...)
	res.changes = append(changes, res.changes...)
	return renderTrust(name, rec, p, res, opts)
}

// addRefusal turns a guard's refusal into the usage error a remote add fails
// with outside a terminal, carrying the flag that needs no answer as its step.
func addRefusal(name string, refusal error) error {
	return apperr.New(apperr.Usage, fmt.Sprintf("remote %q %s", name, refusal.Error())).
		WithHint(apperr.Hint{Text: "pass --yes to add the remote without confirming"})
}

// defaultRef picks the ref a newly registered source without one is stored
// with, and the notes to show beside it. A github source is pinned to its
// highest semver tag, or to the commit behind HEAD when it has no tag; an
// https source has nothing to pin and stays without a ref, which the note
// says. A gist, a file: and a source that named its own ref carry no default.
func defaultRef(body string, opts PullOptions) (ref string, notes []string) {
	switch {
	case source.IsGitHub(body):
		return pinGitHub(body, opts)
	case source.IsHTTPS(body):
		return "", []string{"an https source has no ref: the record is unpinned, and its content is whatever the address serves"}
	}
	return "", nil
}

// pinGitHub resolves the default ref of a github source registered without
// one: the highest semver tag, else the commit HEAD points at. When the tag
// list cannot be fetched it still pins to that commit and the note says the
// tag pinning fell back; when neither commit resolves the record keeps no ref
// and the note says so, so the pull still stores the content.
func pinGitHub(body string, opts PullOptions) (ref string, notes []string) {
	owner, repo, ok := source.GitHubRepo(body)
	if !ok {
		return "", nil
	}
	tags, head := opts.Tags, opts.HeadCommit
	if tags == nil || head == nil {
		f := fetch.DefaultFetcher()
		f.AllowPrivate = opts.AllowPrivate
		if tags == nil {
			tags = f.Tags
		}
		if head == nil {
			head = f.HeadCommit
		}
	}
	names, listed := tags(owner, repo)
	if listed {
		if tag, ok := source.LatestTag(names); ok {
			return tag, nil
		}
	}
	commit := head(owner, repo)
	switch {
	case source.IsCommit(commit) && !listed:
		return commit, []string{"could not pin to a tag: the tag list could not be fetched; pinned to commit " + commit}
	case source.IsCommit(commit):
		return commit, nil
	default:
		return "", []string{"could not pin to a tag or a commit: the record has no ref and follows the default branch"}
	}
}

// PullUpdate re-fetches one registered remote from the source its effective
// record names. The record is not rewritten: an update refreshes content, while
// the source and the pull mode stay whatever the config declares. A record whose
// stored content the sidecar says came from another source is a takeover when
// patch profiles sit under its prefix, exactly as a re-registration is, and is
// confirmed before anything is fetched.
func PullUpdate(name string, opts PullOptions) (string, error) {
	rec, ok := opts.View.Records()[name]
	if !ok {
		return "", notRegistered(name)
	}
	if opts.NoPrefix {
		return "", apperr.New(apperr.Usage, fmt.Sprintf("--no-prefix applies only when registering a source; remote %q keeps the mode stored in its record", name))
	}
	if opts.DryRun {
		p, err := buildPlan(name, rec, opts)
		if err != nil {
			return "", err
		}
		return renderPlan(p)
	}
	changes, proceed, err := confirmRefetch(name, rec, &opts)
	if err != nil {
		return "", err
	}
	if !proceed {
		return "", nil
	}
	res, err := pullTree(name, rec, opts, nil)
	if err != nil {
		return "", err
	}
	res.changes = append(changes, res.changes...)
	return res.render(), nil
}

// PullAll re-fetches every remote the merged view registers, in sorted record
// order. One failing remote does not stop the rest: every record is attempted,
// each outcome is reported, and the run fails if any of them did. Each record
// passes the same takeover gate a single re-fetch does before it is fetched.
func PullAll(opts PullOptions) (string, error) {
	if opts.Target.Sealed {
		return "", fmt.Errorf("sealed snapshots cannot pull remotes")
	}
	var b strings.Builder
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(opts.View.Records())) {
		rec := opts.View.Records()[name]
		if opts.DryRun {
			p, err := buildPlan(name, rec, opts)
			if err != nil {
				fmt.Fprintf(&b, "\n✗ %v\n", err)
				errs = append(errs, err)
				continue
			}
			out, err := renderPlan(p)
			if err != nil {
				fmt.Fprintf(&b, "\n✗ %v\n", err)
				errs = append(errs, err)
				continue
			}
			b.WriteString(out)
			continue
		}
		changes, proceed, err := confirmRefetch(name, rec, &opts)
		if err != nil {
			fmt.Fprintf(&b, "\n✗ %v\n", err)
			errs = append(errs, err)
			continue
		}
		if !proceed {
			fmt.Fprintf(&b, "\n- remote %q left unchanged: takeover declined\n", name)
			continue
		}
		res, err := pullTree(name, rec, opts, nil)
		if err != nil {
			fmt.Fprintf(&b, "\n✗ %v\n", err)
			errs = append(errs, err)
			continue
		}
		res.changes = append(changes, res.changes...)
		b.WriteString(res.render())
	}
	return b.String(), errors.Join(errs...)
}

// PullUpdateMany updates the named records in order, each through the same
// takeover gate and reporting a single update gives: one failing record does
// not stop the rest, and the run fails if any did. With no names it updates
// every record a view declares.
func PullUpdateMany(names []string, opts PullOptions) (string, error) {
	if len(names) == 0 {
		return PullAll(opts)
	}
	if len(names) == 1 {
		return PullUpdate(names[0], opts)
	}
	var b strings.Builder
	var errs []error
	for _, name := range names {
		rec, ok := opts.View.Records()[name]
		if !ok {
			err := notRegistered(name)
			fmt.Fprintf(&b, "\n✗ %v\n", err)
			errs = append(errs, err)
			continue
		}
		if opts.NoPrefix {
			err := apperr.New(apperr.Usage, fmt.Sprintf("--no-prefix applies only when registering a source; remote %q keeps the mode stored in its record", name))
			fmt.Fprintf(&b, "\n✗ %v\n", err)
			errs = append(errs, err)
			continue
		}
		if opts.DryRun {
			p, err := buildPlan(name, rec, opts)
			if err == nil {
				var out string
				if out, err = renderPlan(p); err == nil {
					b.WriteString(out)
					continue
				}
			}
			fmt.Fprintf(&b, "\n✗ %v\n", err)
			errs = append(errs, err)
			continue
		}
		changes, proceed, err := confirmRefetch(name, rec, &opts)
		if err != nil {
			fmt.Fprintf(&b, "\n✗ %v\n", err)
			errs = append(errs, err)
			continue
		}
		if !proceed {
			fmt.Fprintf(&b, "\n- remote %q left unchanged: takeover declined\n", name)
			continue
		}
		res, err := pullTree(name, rec, opts, nil)
		if err != nil {
			fmt.Fprintf(&b, "\n✗ %v\n", err)
			errs = append(errs, err)
			continue
		}
		res.changes = append(changes, res.changes...)
		b.WriteString(res.render())
	}
	return b.String(), errors.Join(errs...)
}

// PullRemove removes one declaration of name and reports what is left. An
// explicit layer targets that layer; otherwise the closest declaration goes —
// the one that controls the source right now. A layer marked OtherHidden takes no
// part in that choice: it is the write layer or nothing. Stored content is
// deleted only when no declaration anywhere still needs it, hidden layers
// included, since deleting content a surviving record needs would blank every
// profile under the prefix. The summary names a surviving declaration and its
// source, and lists user-layer profiles under the prefix, which survive as
// standalone profiles but lose every inherited key.
func PullRemove(name string, opts PullOptions) (string, error) {
	if parent, _, nested := strings.Cut(name, "/"); nested && config.ValidRecordName(parent) {
		return "", apperr.WithHint(fmt.Errorf("remote %q is not a top-level record; nested records are removed with the record that declares them", name),
			apperr.Hint{Run: &apperr.Command{Verb: "remote rm", Args: []string{parent}}})
	}
	if !config.ValidRecordPath(name) {
		return "", fmt.Errorf("remote name %q is not a valid record name", name)
	}
	from, into, err := layerFor(name, opts)
	if err != nil {
		return "", err
	}
	survivor, survives := into.cfg.Remotes[name]
	if err := opts.checkRemoteConfig(name, !survives); err != nil {
		return "", err
	}
	next := maps.Clone(from.cfg.Remotes)
	delete(next, name)
	if err := config.WriteRemotesAt(from.path, next, from.version); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n✓ removed remote %q from the %s\n", name, from.layerName())
	if survives {
		fmt.Fprintf(&b, "  remote %q is still declared in the %s and now resolves to %s; run %s to refresh its content\n",
			name, into.layerName(), recordSource(survivor), opts.command("pull", name))
		return b.String(), nil
	}
	sweep := plan.Plan{Root: name, Steps: []plan.Step{{Path: name, Kind: plan.Sweep}}}
	if err := remotes.Apply(sweep, opts.applyOptions(nil)); err != nil {
		return "", err
	}
	b.WriteString("  its stored content and pull state are deleted\n")
	for _, patch := range patchProfiles(name, opts.Target, opts.Other) {
		fmt.Fprintf(&b, "  profile %q no longer inherits from remote %q; it keeps its own values only\n", patch, name)
	}
	return b.String(), nil
}

// layerFor picks the layer a removal or a pin rewrites and the other one it
// leaves alone: an explicit layer flag targets that layer, --no-local's
// hidden other layer leaves only the write layer in view, and otherwise the
// closest declaration wins — the local one when it exists, since it is the
// layer that controls the source right now.
func layerFor(name string, opts PullOptions) (from, into remoteLayerState, err error) {
	target := remoteLayerState{path: opts.TargetPath, version: opts.TargetVersion, cfg: opts.Target, global: opts.TargetIsGlobal, label: opts.TargetLabel}
	other := remoteLayerState{path: opts.OtherPath, version: opts.OtherVersion, cfg: opts.Other, global: !opts.TargetIsGlobal}
	closest, farthest := target, other
	if target.global && !other.global {
		closest, farthest = other, target
	}
	from, into = target, other
	switch {
	case opts.LayerPinned:
		if !declaresRemote(from.cfg, name) {
			if declaresRemote(into.cfg, name) {
				return remoteLayerState{}, remoteLayerState{}, apperr.WithHint(fmt.Errorf("remote %q is not declared in the %s; it is declared in the %s", name, from.layerName(), into.layerName()),
					apperr.Hint{Text: "run without the layer flag to target it"})
			}
			return remoteLayerState{}, remoteLayerState{}, fmt.Errorf("remote %q is not declared in the %s", name, from.layerName())
		}
	case opts.OtherHidden:
		if !declaresRemote(target.cfg, name) {
			return remoteLayerState{}, remoteLayerState{}, notRegistered(name)
		}
	case declaresRemote(closest.cfg, name):
		from, into = closest, farthest
	case declaresRemote(farthest.cfg, name):
		from, into = farthest, closest
	default:
		return remoteLayerState{}, remoteLayerState{}, notRegistered(name)
	}
	return from, into, nil
}

// notRegistered refuses a record no config declares. A path-shaped name can
// never be one: the config sections hold top-level records only, and a nested
// record is refreshed by pulling the record that declares it. The name is
// looked up in the user's own files, so a miss is a configuration problem.
func notRegistered(name string) error {
	if parent, _, nested := strings.Cut(name, "/"); nested {
		return apperr.New(apperr.Config, fmt.Sprintf("remote %q is not registered; nested records are fetched with the record that declares them", name)).
			WithHint(apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{parent}}})
	}
	return apperr.New(apperr.Config, fmt.Sprintf("remote %q is not registered", name)).
		WithHint(apperr.Hint{Run: &apperr.Command{Verb: "remote add", Args: []string{"<source>", "--as", name}}})
}

// remoteLayerState is one config file a pull can read or write, named the way
// the summary and errors refer to it.
type remoteLayerState struct {
	version config.Version
	path    string
	cfg     config.Config
	global  bool
	label   string
}

// layerName is the name a layer carries in a summary or error: the label a
// caller pinned for a layer that is neither user layer, else the user-layer
// name its flag picks.
func layerName(global bool, label string) string {
	if label != "" {
		return label
	}
	if global {
		return "global config"
	}
	return "local .enver.yaml"
}

func (s remoteLayerState) layerName() string {
	return layerName(s.global, s.label)
}

func declaresRemote(cfg config.Config, name string) bool {
	_, ok := cfg.Remotes[name]
	return ok
}

// checkNewRecord refuses a registration the config could not survive: an
// unusable name or source, a name that differs only in case from another record
// (the two would name one file on a case-insensitive filesystem), and a
// registration in the global layer that the local layer already shadows, which
// would fetch content the effective record never asks for.
//
// The validation covers the whole prospective section, not just the new record:
// WriteRemotes rewrites the section and validates all of it, so a sibling record
// that is already unusable would otherwise fail the write after the content and
// the sidecar had landed, leaving artifacts for a record that never existed.
func checkNewRecord(name string, rec config.RemoteRecord, opts PullOptions) error {
	next := maps.Clone(opts.Target.Remotes)
	if next == nil {
		next = map[string]config.RemoteRecord{}
	}
	next[name] = rec
	if err := config.ValidateRemotes(next); err != nil {
		return fmt.Errorf("the remotes section of the %s would not survive a rewrite: %w", layerName(opts.TargetIsGlobal, opts.TargetLabel), err)
	}
	for _, existing := range slices.Sorted(maps.Keys(opts.View.Records())) {
		if existing != name && strings.EqualFold(existing, name) {
			return fmt.Errorf("remote name %q differs only in case from the record %q already in your config; record names become file names, and the filesystem may not tell them apart", name, existing)
		}
	}
	if _, inTarget := opts.Target.Remotes[name]; !inTarget && declaresRemote(opts.Other, name) && opts.TargetIsGlobal {
		return apperr.WithHint(fmt.Errorf("remote %q is declared in the local .enver.yaml, which overrides the global layer", name),
			apperr.Hint{Text: "register it with --local"})
	}
	return nil
}

// confirmTakeover decides whether registering rec may proceed, and returns the
// summary lines describing what changed. A re-registration that changes nothing
// is silent; one that changes the source or the pull mode says so, and when
// user-layer patch profiles sit under the prefix, either change is a takeover:
// it is confirmed (or accepted under Force) before anything is fetched, so a
// declined takeover costs no network and no write. A mode change is as invasive
// as a re-point, since the patches stop meeting the profiles they were written
// against.
func confirmTakeover(name string, rec config.RemoteRecord, opts *PullOptions) (changes []string, proceed bool, err error) {
	effective, declared := opts.View.Records()[name]
	if !declared {
		return nil, true, nil
	}
	st, err := opts.snapshotRoot(name)
	if err != nil {
		return nil, false, err
	}
	before := storedSource(st, effective)
	sourceChanged := !sameSource(before, rec)
	url, ref, err := source.ResolveRecord(rec.URL, rec.Ref)
	if err == nil && st.URL != "" {
		sourceChanged = !st.MatchesSource(rec.URL, url, ref)
		if st.SelectsTagFor(rec.URL, url, ref) || opts.autoTag && st.RefKind != source.RefTag {
			sourceChanged = true
			before.Ref = st.RefKind.Qualified(st.Ref)
			rec.Ref = source.RefTag.Qualified(ref)
		}
	}
	oldLabel, newLabel := source.ChangeLabels(st.SourceForm, st.RefKind, rec.URL, recordSource(before), recordSource(rec))
	if sourceChanged {
		changes = append(changes, fmt.Sprintf("source changed from %s to %s", oldLabel, newLabel))
	}
	if before.NoPrefix != rec.NoPrefix {
		changes = append(changes, fmt.Sprintf("pull mode changed from %s to %s", pullMode(before.NoPrefix), pullMode(rec.NoPrefix)))
	}
	if len(changes) == 0 {
		return nil, true, nil
	}
	patches := patchProfiles(name, opts.Target, opts.Other)
	if len(patches) == 0 {
		return changes, true, nil
	}
	warning := takeoverWarning(name, oldLabel, newLabel, patches, sourceChanged, rec.NoPrefix)
	proceed, err = gateTakeover(warning, *opts)
	if err != nil {
		return nil, false, err
	}
	if !proceed {
		return nil, false, nil
	}
	return append(changes, warning), true, nil
}

// confirmRefetch decides whether re-fetching rec may proceed, and returns the
// summary lines describing why it asked. The stored content is the thing being
// replaced, so the comparison keys off the sidecar, which records the source it
// was actually fetched from: the effective record alone cannot tell a re-fetch
// from a first pull into a re-declared name, and after a project re-declares a
// global record it already names the new source. When the two disagree and
// user-layer patch profiles sit under the prefix, the fetch is a takeover and is
// confirmed (or accepted under Force) before any network call. With no sidecar
// there is nothing to disagree with, so the fetch proceeds: unverifiable
// provenance is the load path's advisory, not a takeover.
func confirmRefetch(name string, rec config.RemoteRecord, opts *PullOptions) (changes []string, proceed bool, err error) {
	url, ref, resolveErr := source.ResolveRecord(rec.URL, rec.Ref)
	if resolveErr != nil {
		return nil, true, nil // pullTree reports the unusable source
	}
	st, err := opts.snapshotRoot(name)
	if err != nil {
		return nil, false, err
	}
	selected := st.SelectsTagFor(rec.URL, url, ref)
	if st.URL == "" || (st.MatchesSource(rec.URL, url, ref) && !selected) {
		return nil, true, nil
	}
	stored := config.RemoteRecord{URL: st.URL, Ref: st.Ref}
	if selected {
		stored.Ref = st.RefKind.Qualified(st.Ref)
		rec.Ref = source.RefTag.Qualified(ref)
	}
	oldLabel, newLabel := source.ChangeLabels(st.SourceForm, st.RefKind, rec.URL, recordSource(stored), recordSource(rec))
	changes = append(changes, fmt.Sprintf("stored content came from %s, but the record now points at %s", oldLabel, newLabel))
	patches := patchProfiles(name, opts.Target, opts.Other)
	if len(patches) == 0 {
		return changes, true, nil
	}
	warning := takeoverWarning(name, oldLabel, newLabel, patches, true, rec.NoPrefix)
	proceed, err = gateTakeover(warning, *opts)
	if err != nil {
		return nil, false, err
	}
	if !proceed {
		return nil, false, nil
	}
	return append(changes, warning), true, nil
}

// gateTakeover asks the user about a takeover warning: --force accepts without
// asking and keeps the warning in the summary, and a declined prompt reports
// proceed=false without an error. A warning that cannot be asked about is
// refused with the flag that needs no answer: the warning is the fact, and
// what failed about asking it is the fact instead.
func gateTakeover(warning string, opts PullOptions) (bool, error) {
	if opts.Force {
		return true, nil
	}
	step := apperr.Hint{Text: "pass --force to accept the takeover without confirming"}
	if opts.Confirm == nil {
		return false, apperr.WithHint(errors.New(warning), step)
	}
	ok, err := opts.Confirm(warning, false)
	if err != nil {
		return false, apperr.WithHint(err, step)
	}
	return ok, nil
}

// storedSource is where name's stored content came from as far as the sidecar
// attests: the record itself when the record still resolves to what the sidecar
// recorded, so the summary keeps the spelling the user wrote, or the sidecar's
// source when the merged view already moved on. The sidecar is the only
// trustworthy record of the content's origin — after a re-declaration the merged
// record names the new source, so comparing against it would call a poisoned
// record unchanged. A record with no sidecar is its own prior source.
func storedSource(st config.RemoteMetadata, rec config.RemoteRecord) config.RemoteRecord {
	if st.URL == "" {
		return rec
	}
	url, ref, err := source.ResolveRecord(rec.URL, rec.Ref)
	if err == nil && st.MatchesSource(rec.URL, url, ref) {
		return rec
	}
	return config.RemoteRecord{URL: st.URL, Ref: st.Ref, NoPrefix: rec.NoPrefix}
}

// takeoverWarning names what the record now does differently, the profiles whose
// meaning the change touches, and what the user is being asked to decide. A
// mode change leaves the source alone, so its consequence is spelled out for
// what actually happens in that direction: a prefix dropped means the patches
// stop meeting the profiles they were written against, a prefix added means they
// start meeting profiles they did not patch before.
func takeoverWarning(name, before, after string, patches []string, sourceChanged, noPrefix bool) string {
	list := strings.Join(patches, ", ")
	what := fmt.Sprintf("now points at %s instead of %s", after, before)
	effect := list + " will now compose with content from that source"
	if !sourceChanged {
		what = fmt.Sprintf("now stores %s instead of %s", pullMode(noPrefix), pullMode(!noPrefix))
		effect = list + " will now patch the remote's profiles under the prefix they are stored with"
		if noPrefix {
			effect = list + " will no longer patch the remote's profiles under the names they use"
		}
	}
	return fmt.Sprintf("remote %q %s; %s, so review before trusting it with your credentials", name, what, effect)
}

func pullMode(noPrefix bool) string {
	if noPrefix {
		return "bare names"
	}
	return "prefixed names"
}

// sameSource reports whether two records resolve to the same fetch. A record
// whose source the resolver cannot read is never the same as another: a pull
// over it repairs the record rather than assume what it meant.
func sameSource(a, b config.RemoteRecord) bool {
	aURL, aRef, aErr := source.ResolveRecord(a.URL, a.Ref)
	bURL, bRef, bErr := source.ResolveRecord(b.URL, b.Ref)
	if aErr != nil || bErr != nil {
		return a.Equal(b)
	}
	return aURL == bURL && aRef == bRef && source.Form(a.URL) == source.Form(b.URL)
}

// patchProfiles lists the user-layer profiles under name's prefix, the ones a
// re-point or a removal changes the meaning of.
func patchProfiles(name string, layers ...config.Config) []string {
	prefix := name + "/"
	seen := map[string]struct{}{}
	var out []string
	for _, cfg := range layers {
		for _, profile := range cfg.ProfileNames() {
			if !strings.HasPrefix(profile, prefix) {
				continue
			}
			if _, ok := seen[profile]; ok {
				continue
			}
			seen[profile] = struct{}{}
			out = append(out, profile)
		}
	}
	slices.Sort(out)
	return out
}

// pullResult is what one record's pull reports: its own block plus one block
// per record its content declared, indented under it.
type pullResult struct {
	name     string
	source   string
	profiles []string
	commit   string
	changes  []string
	warnings []string
	children []*pullResult
}

func (r pullResult) render() string {
	var b strings.Builder
	r.renderBlock(&b, 0)
	return b.String()
}

// renderBlock writes one record's block and then its children's, two spaces
// further in per level, so a subtree reads as the tree it lands as on disk.
func (r *pullResult) renderBlock(b *strings.Builder, depth int) {
	indent := strings.Repeat("  ", depth)
	fmt.Fprintf(b, "\n%s✓ remote %q ← %s\n", indent, r.name, r.source)
	for _, change := range r.changes {
		fmt.Fprintf(b, "%s  %s\n", indent, change)
	}
	if len(r.profiles) > 0 {
		fmt.Fprintf(b, "%s  profiles: %s\n", indent, strings.Join(r.profiles, ", "))
	}
	if r.commit != "" {
		fmt.Fprintf(b, "%s  commit: %s\n", indent, r.commit)
	}
	for _, warning := range r.warnings {
		fmt.Fprintf(b, "%s  warning: %s\n", indent, warning)
	}
	for _, child := range r.children {
		child.renderBlock(b, depth+1)
	}
}

// pullTree builds the plan for one record's declaration tree, applies it to
// the store, and renders what the pull reports. reg is the registration a
// Pull writes; an update passes none.
func pullTree(name string, rec config.RemoteRecord, opts PullOptions, reg *remotes.Registration) (pullResult, error) {
	p, err := buildPlan(name, rec, opts)
	if err != nil {
		return pullResult{}, err
	}
	if err := remotes.Apply(p, opts.applyOptions(reg)); err != nil {
		return pullResult{}, err
	}
	return summarizePlan(p)
}

func (o PullOptions) checkLookup(name, rawURL string) error {
	if err := plan.CheckHost(o.Policy, name, rawURL); err != nil {
		return err
	}
	return plan.CheckHost(o.Policy, name, source.GitHubAPI)
}

func (o PullOptions) refResolver() source.RefResolver {
	if o.ResolveGitHubRef != nil {
		return o.ResolveGitHubRef
	}
	f := fetch.DefaultFetcher()
	f.AllowPrivate = o.AllowPrivate
	return f.ResolveGitHubRef
}

// buildPlan walks one record's declaration tree against the view through the
// injected seams without writing anything. An add arms the host guard so a
// host no saved record knows stops the plan before it connects; a dry run
// leaves it disarmed and lists the new hosts instead.
func buildPlan(name string, rec config.RemoteRecord, opts PullOptions) (plan.Plan, error) {
	if opts.rootMetadata == nil {
		if _, err := opts.snapshotRoot(name); err != nil {
			return plan.Plan{}, err
		}
	}
	f := fetch.DefaultFetcher()
	f.AllowPrivate = opts.AllowPrivate
	fetchFn := opts.Fetch
	if fetchFn == nil {
		fetchFn = f.Fetch
	}
	gistHead := opts.GistHead
	if gistHead == nil {
		gistHead = f.GistHead
	}
	planOpts := plan.Options{
		Policy:           opts.Policy,
		ResolveGitHubRef: opts.refResolver(),
		AutoTag:          opts.autoTag,
		UnresolvedHead:   opts.unresolvedHead,
		Stored:           storedRemotes{rs: opts.View.Store, root: opts.rootMetadata},
		Existing:         namesOutsideSubtree(opts.View, name),
		Fetch:            fetchFn,
		GistHead:         gistHead,
		Gate: func(content []byte, g plan.GateOpts) ([]string, error) {
			return gate.Gate(content, gate.GateOpts{
				Record:    g.Record,
				NoPrefix:  g.NoPrefix,
				Existing:  g.Existing,
				AllowKeys: g.AllowKeys,
			})
		},
	}
	if opts.Guard != nil && !opts.DryRun {
		planOpts.Consent = newHostGuard(name, rec, opts)
	}
	return plan.Build(name, model.Record{URL: rec.URL, Ref: rec.Ref, NoPrefix: rec.NoPrefix, AllowKeys: rec.AllowKeys}, planOpts)
}

// recordURL is the source spelling a record stores: a file: source stores an
// absolute path, since a relative one breaks when the working directory
// changes. Every other source is stored as written.
func recordURL(raw string) (string, error) {
	path, ok := source.FilePath(raw)
	if !ok {
		return raw, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", raw, err)
	}
	return source.FileSource(abs), nil
}

// summarizePlan renders what a plan did as the pull's report: one block per
// walked record, children under the record that declared them, and every
// swept entry reported under the nearest record the tree still reaches.
func summarizePlan(p plan.Plan) (pullResult, error) {
	nodes := make(map[string]*pullResult, len(p.Steps))
	prefixes := make(map[string]string, len(p.Steps))
	var root *pullResult
	for _, step := range p.Steps {
		if step.Kind == plan.Sweep {
			continue
		}
		_, _, nested := strings.Cut(step.Path, "/")
		parentPath := ""
		recordName := step.Path
		if i := strings.LastIndex(step.Path, "/"); i >= 0 {
			parentPath = step.Path[:i]
			recordName = step.Path[i+1:]
		}
		prefix := childPrefix(prefixes[parentPath], recordName, step.Record.NoPrefix)
		_, resolvedRef, err := source.ResolveRecord(step.Record.URL, step.Record.Ref)
		if err != nil {
			return pullResult{}, fmt.Errorf("remote %q: %w", step.Path, err)
		}
		out := &pullResult{
			name:   step.Path,
			source: sourceLabelURL(step.Record.URL, resolvedRef),
			commit: step.Commit,
		}
		_, projected, err := projectFetched(step.Content, prefix)
		if err != nil {
			return pullResult{}, fmt.Errorf("remote %q: %w", step.Path, err)
		}
		out.profiles = projected.ProfileNames()
		if change := reportChange(step, nested); change != "" {
			out.changes = append(out.changes, change)
		}
		nodes[step.Path] = out
		prefixes[step.Path] = prefix
		if nested {
			nodes[parentPath].children = append(nodes[parentPath].children, out)
		} else {
			root = out
		}
	}
	if root == nil {
		return pullResult{}, errors.New("plan has no root step")
	}
	for _, step := range p.Steps {
		if step.Kind != plan.Sweep {
			continue
		}
		owner := root
		for seg := step.Path; seg != p.Root; seg = seg[:strings.LastIndex(seg, "/")] {
			if n := nodes[seg]; n != nil {
				owner = n
				break
			}
		}
		owner.changes = append(owner.changes, fmt.Sprintf("removed stored content %q", step.Path))
	}
	attachWarnings(root, p.Warnings, nodes)
	return *root, nil
}

// reportChange renders the step's change the way the pull summary names it: a
// child the declaration added says "added", and the root reports no change of
// its own — a new root is simply a pull, and a root whose source moved is
// already named by the takeover lines. nested tells a child record from the
// root.
func reportChange(step plan.Step, nested bool) string {
	change := step.Change
	if !nested {
		if change == "new" || strings.HasPrefix(change, "re-pointed from ") {
			return ""
		}
		return change
	}
	if change == "new" {
		return "added"
	}
	return change
}

// attachWarnings hands each advisory to the record it names, when the text
// carries the remote it is about; an advisory naming no walked record stays
// with the root. Warnings keep the plan's order, so the gate's notes of one
// record stay together.
func attachWarnings(root *pullResult, warnings []string, nodes map[string]*pullResult) {
	for _, warning := range warnings {
		owner := root
		if path, ok := warningPath(warning); ok {
			if n := nodes[path]; n != nil {
				owner = n
			}
		}
		owner.warnings = append(owner.warnings, warning)
	}
}

// warningPath reads the record a gate advisory starts with: its text opens
// with remote "<path>": .
func warningPath(warning string) (string, bool) {
	rest, ok := strings.CutPrefix(warning, "remote \"")
	if !ok {
		return "", false
	}
	path, _, ok := strings.Cut(rest, "\": ")
	if !ok {
		return "", false
	}
	return path, true
}

type rootSnapshot struct {
	meta  config.RemoteMetadata
	exact bool
	old   string
}

// Confirmation, planning and the write guard must agree on the sidecar.
func (o *PullOptions) snapshotRoot(name string) (config.RemoteMetadata, error) {
	exact, old := storedSpelling(o.View.Store, name)
	meta, err := remotes.ReadRootMetadata(o.View.Store, name, old)
	if err != nil {
		return config.RemoteMetadata{}, err
	}
	o.rootMetadata = &rootSnapshot{meta: meta, exact: exact, old: old}
	return meta, nil
}

// storedRemotes is the remote store as the plan reads its saved side.
type storedRemotes struct {
	rs   store.Remotes
	root *rootSnapshot
}

// State returns the sidecar saved for path.
func (s storedRemotes) State(path string) (plan.State, bool) {
	var meta config.RemoteMetadata
	if s.root != nil && !strings.Contains(path, "/") {
		meta = s.root.meta
	} else {
		meta, _ = config.ReadRemoteMetadata(s.rs, path)
	}
	st := remotes.StoredState(meta)
	return st, st.URL != "" || st.TagURL != ""
}

// Content returns the content saved for path, a missing or non-regular entry
// reading as none.
func (s storedRemotes) Content(path, checksum string) ([]byte, bool) {
	p := s.rs.ContentPath(path)
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return nil, false
	}
	data, err := os.ReadFile(p)
	if err != nil || config.RemotePending(s.rs, path) || config.CheckRemoteContent(config.RemoteState{SHA256: checksum}, data) != nil {
		return nil, false
	}
	return data, true
}

// Spelling reports whether path's saved files sit spelled exactly as path
// spells them.
func (s storedRemotes) Spelling(path string) (exact bool, old string) {
	if s.root != nil && !strings.Contains(path, "/") {
		return s.root.exact, s.root.old
	}
	return storedSpelling(s.rs, path)
}

// Paths returns every valid record path with saved content under root.
func (s storedRemotes) Paths(root string) []string {
	base := filepath.Join(s.rs.Root(), filepath.FromSlash(root))
	var out []string
	_ = filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return nil
		}
		name := filepath.ToSlash(rel)
		tail, ok := strings.CutSuffix(name, ".yaml")
		if !ok {
			tail, ok = strings.CutSuffix(name, ".meta")
		}
		if !ok {
			return nil
		}
		full := root + "/" + tail
		if config.ValidRecordPath(full) {
			out = append(out, full)
		}
		return nil
	})
	return out
}

// Hosts returns the fetch hosts the saved sidecars record.
func (s storedRemotes) Hosts() []string {
	hosts := map[string]bool{}
	root := s.rs.Root()
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".meta") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		name := strings.TrimSuffix(filepath.ToSlash(rel), ".meta")
		st, ok := config.ReadRemoteState(s.rs, name)
		if !ok {
			return nil
		}
		u, err := url.Parse(st.URL)
		if err != nil {
			return nil
		}
		if host := u.Hostname(); host != "" {
			hosts[host] = true
		}
		return nil
	})
	return slices.Sorted(maps.Keys(hosts))
}

// storedSpelling reports whether the record's whole stored path sits spelled
// exactly as the declaration spells it, and — when the record's own files sit
// under another spelling — that other spelling as a record path. Every
// ancestor segment is checked against the directory entries along the way: a
// case-folded ancestor renames the subtree wholesale, and keep requires the
// exact path, or the sweep's byte-exact walk would drop entries a kept record
// still answers for. An entry under no spelling at all reports exact=false
// with no old spelling, which leaves the classification to the sidecar.
func storedSpelling(rs store.Remotes, path string) (exact bool, old string) {
	segments := strings.Split(path, "/")
	dir := rs.Root()
	for _, segment := range segments[:len(segments)-1] {
		entries, err := os.ReadDir(dir)
		if err != nil || !hasEntry(entries, segment) {
			return false, ""
		}
		dir = filepath.Join(dir, filepath.FromSlash(segment))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, ""
	}
	segment := segments[len(segments)-1]
	files := 0
	for _, entry := range entries {
		switch entry.Name() {
		case segment + ".yaml", segment + ".meta":
			files++
		}
	}
	if files == 2 {
		return true, ""
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".yaml")
		if !ok {
			name, ok = strings.CutSuffix(entry.Name(), ".meta")
		}
		if ok && name != segment && strings.EqualFold(name, segment) {
			return false, strings.Join(append(slices.Clone(segments[:len(segments)-1]), name), "/")
		}
	}
	return false, ""
}

// hasEntry reports whether one directory entry names name exactly, the check a
// case-folding filesystem cannot make through an open.
func hasEntry(entries []os.DirEntry, name string) bool {
	for _, entry := range entries {
		if entry.Name() == name {
			return true
		}
	}
	return false
}

// childPrefix is the namespace a record's profiles land under inside the
// subtree, given the namespace its parent lands under: a no-prefix record
// contributes no segment of its own, so its profiles land directly under the
// parent's prefix (bare at the top level), while a prefixed record appends its
// segment. A parent of "" is the top-level record, so the same arithmetic
// covers both levels. It restates what composition applies at load, so the
// gate and the summary name profiles by where they will resolve.
func childPrefix(parent, name string, noPrefix bool) string {
	if noPrefix {
		return parent
	}
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

// namesOutsideSubtree is the set of profile names the gate judges fetched
// content against: every name some layer outside the named record's subtree
// defines — the user files and every other remote's projection — leaving out
// the names only the subtree defines. The walk replaces that subtree
// wholesale, so keeping its names would make a repeat pull report the profiles
// it is about to replace as collisions.
func namesOutsideSubtree(view config.StackView, name string) map[string]bool {
	out := map[string]bool{}
	for _, l := range view.Stack {
		if l.Kind == resolve.Remote && (l.Record == name || strings.HasPrefix(l.Record, name+"/")) {
			continue
		}
		for n := range l.Doc.Profiles {
			out[string(n)] = true
		}
	}
	return out
}

// projectFetched parses one gated file and projects it into the namespace its
// composed prefix names, the way composition lands it at load. The projection
// supplies the profile names the report lists. The gate has already accepted the
// bytes, so a failure here means the gate and the projection disagree about the
// same content, which is an error rather than a silent gap in the report.
func projectFetched(content []byte, prefix string) (config.Config, config.Config, error) {
	var cfg config.Config
	if err := yaml.Unmarshal(content, &cfg); err != nil {
		return config.Config{}, config.Config{}, err
	}
	projected, err := config.Project(cfg, prefix, prefix == "")
	if err != nil {
		return config.Config{}, config.Config{}, err
	}
	return cfg, projected, nil
}

// recordSource names a record's source in a summary or warning: the spelling the
// record holds, with the ref it resolves to when the source carries one.
func recordSource(rec config.RemoteRecord) string {
	_, ref, err := source.ResolveRecord(rec.URL, rec.Ref)
	if err != nil {
		ref = rec.Ref
	}
	return sourceLabel(rec, ref)
}

// sourceLabel appends the ref to the record's spelling. A github ref is part of
// the resolved URL, but the spelling is what the user typed, so the ref is
// restated rather than left for the reader to infer.
func sourceLabel(rec config.RemoteRecord, ref string) string {
	return sourceLabelURL(rec.URL, ref)
}

// sourceLabelURL is sourceLabel for a URL that already stands on its own, such
// as the resolved URL a sidecar records.
func sourceLabelURL(url, ref string) string {
	if ref == "" {
		return url
	}
	return url + " at ref " + ref
}
