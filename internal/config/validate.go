package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/gate"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

// IssueKind labels the class of a config-health finding.
type IssueKind string

const (
	KindDanglingExtends IssueKind = "dangling-extends"
	KindCycle           IssueKind = "cycle"
	KindEmpty           IssueKind = "empty"
	KindLayerSemantics  IssueKind = "layer-semantics-changed"
	KindPlaintextSecret IssueKind = "plaintext-secret"
	KindMarkedEmpty     IssueKind = "marked-empty"
	KindDanglingDefault IssueKind = "dangling-default"
	KindReadableSecrets IssueKind = "readable-secrets"
	// KindRemotePolicy is a profile that does not resolve because a remote
	// value breaks the rules for pulled content; Detail is the refusal.
	KindRemotePolicy IssueKind = "remote-policy"
	// KindUnreadableValue is a value in a format this build cannot read. No
	// key opens it, so the profile does not load; Detail is the refusal and
	// Hint the advice for that format, when it is a sentence.
	KindUnreadableValue IssueKind = "unreadable-value"
	// KindRequiresUnmet is a profile whose requires names variables no layer
	// and no process variable supplies; Detail lists them.
	KindRequiresUnmet IssueKind = "requires-unmet"
	// KindRequiresConflict is an author's profile whose requires names a
	// variable the same profile sets or unsets; Target is the variable.
	KindRequiresConflict IssueKind = "requires-conflict"
)

// detailURLCredentials grades a plaintext-secret issue as a URL credential
// value rather than a ~-marked key.
const detailURLCredentials = "url-credentials"

// The cases of a layer-semantics-changed warning: a configuration that older
// releases resolved one way and the current rule resolves another, or no
// longer loads.
const (
	// DetailSetAndUnset is one copy of a profile that sets and unsets the same
	// key. Older releases ignored the unset; the loader now refuses the file.
	DetailSetAndUnset = "set-and-unset"
	// DetailParentOrder is a parent several copies list. Older releases kept
	// the place of the lowest mention; the topmost copy's place now decides,
	// which can change which parent's value wins.
	DetailParentOrder = "parent-order"
	// DetailUnsetHidesHigher is an unset in a copy that now also hides the
	// value a parent from a higher layer brings. Older releases let a value
	// from above the unset's layer through.
	DetailUnsetHidesHigher = "unset-hides-higher"
)

// Severity grades how loudly an Issue surfaces. It is the gate's severity: a
// file check and a pulled-content check speak the same grades.
type Severity = gate.Severity

const (
	SeverityError   = gate.SeverityError
	SeverityWarning = gate.SeverityWarning
	// SeverityNote grades an advisory that never fails a check: ciphertext
	// that decrypts only for its author, KDF parameters above this build's
	// defaults, an extends target file mode cannot verify.
	SeverityNote = gate.SeverityNote
)

// Issue is one config-health finding.
type Issue struct {
	Profile  string
	Kind     IssueKind
	Severity Severity
	Target   string      // dangling target, unset key
	Detail   string      // kind-specific detail (cycle chain path, what makes a plaintext value a secret)
	Hint     string      // actionable lead on a report line: which remote expects a missing parent, the pull that supplies it, the next step for a value this build cannot read
	Step     apperr.Hint // the next step apart from the fact, as a refusal carries it: one command, or a sentence
	Layer    string      // the copy a layer-semantics finding concerns, by layer label
	Parent   string      // the parent whose value an unset now hides
	File     string      // source scope when known (e.g. "global"); "" means the merged view
}

func (i Issue) String() string {
	if i.Profile == "" {
		return i.Reason()
	}
	return fmt.Sprintf("%s: %s", i.Profile, i.Reason())
}

// Reason renders the finding without the profile name, so a caller that names
// the profile itself does not repeat it. It is the fact, and a sentence step
// after it on the same line; a command step is not spelled here: the shell
// that prints the report puts it on a line of its own, with the flags of the
// session, which this layer does not know.
func (i Issue) Reason() string {
	switch i.Kind {
	case KindDanglingExtends:
		reason := fmt.Sprintf("extends %q which does not exist", i.Target)
		if i.Hint != "" {
			reason += " (" + i.Hint + ")"
		}
		return reason
	case KindCycle:
		return fmt.Sprintf("extends cycle (%s)", i.Detail)
	case KindEmpty:
		return "no env vars, no extends, and no unset"
	case KindLayerSemantics:
		return i.layerSemanticsReason()
	case KindPlaintextSecret:
		if i.Detail == detailURLCredentials {
			return fmt.Sprintf("%q embeds URL credentials but is stored in plaintext", i.Target)
		}
		return fmt.Sprintf("%q is marked secret but stored in plaintext", i.Target)
	case KindMarkedEmpty:
		return "marked for publication but declares neither profiles nor remotes"
	case KindRemotePolicy:
		return i.Detail + i.sentenceStep()
	case KindUnreadableValue:
		return fmt.Sprintf("%q: %s%s", i.Target, i.Detail, i.sentenceStep())
	case KindDanglingDefault:
		return fmt.Sprintf("default %q names no profile", i.Target)
	case KindReadableSecrets:
		return fmt.Sprintf("%s is readable by other users (mode %s) and holds plaintext secrets", i.Target, i.Detail)
	case KindRequiresUnmet:
		return "requires " + i.Detail
	case KindRequiresConflict:
		return fmt.Sprintf("requires lists %q, which the profile also sets", i.Target)
	}
	return string(i.Kind)
}

// sentenceStep is the step of the finding when it is a sentence: after the
// fact, on the same line. A sentence is not one command to copy, so it is
// read where it stands; a command goes on a line of its own and prints as
// nothing here.
func (i Issue) sentenceStep() string {
	if i.Step.Text == "" {
		return ""
	}
	return "; " + i.Step.Text
}

// ValidateOwn reports the health findings that concern one file's own
// declarations: an empty profile, a ~-marked key or a URL credential stored
// in plaintext, and a value in a format this build cannot read. Such a value
// is neither plaintext nor ciphertext here — an error, since no key opens
// it, and never a hint to encrypt, which would refuse the same value. It
// names no extends relations, so a file that legitimately extends
// into a record it declares can be checked with it alone; Validate adds the
// dangling and cycle rules the merged view needs.
func ValidateOwn(cfg Config) []Issue {
	var issues []Issue
	for _, n := range cfg.ProfileNames() {
		p := cfg.Profiles[n]
		if len(p.Env) == 0 && len(p.Extends) == 0 && len(p.Unset) == 0 && len(p.Requires) == 0 {
			issues = append(issues, Issue{Profile: n, Kind: KindEmpty, Severity: SeverityWarning})
		}
		for _, req := range p.Requires {
			if envname.Has(p.Env, req.Name) || envname.MatchesAny(p.Unset, req.Name) {
				issues = append(issues, Issue{Profile: n, Kind: KindRequiresConflict, Severity: SeverityWarning, Target: req.Name})
			}
		}
		for _, k := range slices.Sorted(maps.Keys(p.Env)) {
			if prefix := crypto.ForeignEncPrefix(p.Env[k]); prefix != "" {
				refusal := crypto.ForeignEncError(prefix)
				issue := Issue{Profile: n, Kind: KindUnreadableValue, Severity: SeverityError, Target: k, Detail: refusal.Error()}
				if cfg.Sealed {
					issue.Detail = "unsupported encrypted value"
				}
				// The finding carries the step the way the refusal does,
				// apart from the fact. The report prints a sentence after the
				// fact on the same line and a command on a line of its own.
				issue.Step, _ = apperr.HintOf(refusal)
				issues = append(issues, issue)
				continue
			}
			if crypto.IsEncrypted(p.Env[k]) {
				if cfg.Sealed && !crypto.HasCiphertextFrame(p.Env[k]) {
					issues = append(issues, Issue{
						Profile: n, Kind: KindUnreadableValue, Severity: SeverityError,
						Target: k, Detail: "malformed encrypted value",
					})
				}
				continue
			}
			marked := p.Marked[k]
			if !marked && !IsSensitive(p.Env[k]) {
				continue
			}
			issue := Issue{Profile: n, Kind: KindPlaintextSecret, Severity: SeverityWarning, Target: k}
			if !marked {
				issue.Detail = detailURLCredentials
			}
			issues = append(issues, issue)
		}
	}
	return issues
}

// ValidateFileAccess reports a config file that users other than its owner
// can read while it holds ~-marked values in plaintext. enver creates its
// files private, but one written by an older version or by hand may not be.
// A value in a format this build cannot read is ciphertext all the same, and
// does not count.
// label names the file in the report ("global", "local", or "" for a named
// file). Never reported on Windows, where mode bits say nothing about access.
// The step the finding carries is a choice of two commands, each about this
// file and no other. Making the file private is a chmod of its path. Encrypt
// writes one file: the global one takes -g, the local one no flag, and a
// named file is named by the command, since an encrypt without a file writes
// the local one and leaves a named file as it is.
func ValidateFileAccess(path, label string, cfg Config) []Issue {
	mode, open := store.OthersCanRead(path)
	if !open || !hasMarkedPlaintext(cfg) {
		return nil
	}
	var encrypt apperr.Command
	switch label {
	case "global":
		encrypt = apperr.Command{Verb: "encrypt", Args: []string{"-g"}}
	case "local":
		encrypt = apperr.Command{Verb: "encrypt"}
	default:
		encrypt = apperr.Command{Verb: "encrypt", File: path}
	}
	chmod := apperr.Command{Program: "chmod", Args: []string{"600", path}}
	return []Issue{{
		Kind:     KindReadableSecrets,
		Severity: SeverityWarning,
		Target:   path,
		Detail:   fmt.Sprintf("%04o", uint32(mode)),
		Step:     apperr.Hint{Run: &chmod, Or: &encrypt},
		File:     label,
	}}
}

// MarkedPlaintextKeys lists the ~-marked keys the profile in cfg holds in
// plaintext, sorted: the ones the encrypt step would seal. A value this
// build cannot read is ciphertext, not plaintext, and is left out.
func MarkedPlaintextKeys(cfg Config, profile string) []string {
	p, ok := cfg.Profiles[profile]
	if !ok {
		return nil
	}
	var keys []string
	for k, v := range p.Env {
		if p.Marked[k] && !crypto.IsEncrypted(v) && crypto.ForeignEncPrefix(v) == "" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

func hasMarkedPlaintext(cfg Config) bool {
	for _, n := range cfg.ProfileNames() {
		if len(MarkedPlaintextKeys(cfg, n)) > 0 {
			return true
		}
	}
	return false
}

// MarkedPlaintext lists the ~-marked values the view resolves in plaintext,
// each with the layer whose file carries it, so a caller can say which file
// to encrypt. A value counts where it decides: the first mention of its key
// among a profile's copies, from the top layer down. A value in a format
// this build cannot read is left out: encrypt refuses it, so the advice to
// encrypt would only send the user into that refusal.
func (v StackView) MarkedPlaintext() []MarkedValue {
	var out []MarkedValue
	for _, n := range v.ProfileNames() {
		var decided envmap.Map[struct{}]
		for _, l := range v.Stack.Copies(model.ProfileName(n)) {
			p := l.Doc.Profiles[model.ProfileName(n)]
			for _, k := range p.Env.Keys() {
				if decided.Has(k) {
					continue
				}
				decided.Set(k, struct{}{})
				if e, _ := p.Env.Get(k); e.Marked && !crypto.IsEncrypted(e.Value) && crypto.ForeignEncPrefix(e.Value) == "" {
					out = append(out, MarkedValue{Profile: n, Key: k, Layer: layerLabel(resolve.Source{Layer: l.Kind, Record: l.Record})})
				}
			}
			for _, u := range p.Unset {
				decided.Set(u, struct{}{})
			}
		}
	}
	return out
}

// MarkedValue is one marked plaintext value and the layer that holds it.
type MarkedValue struct {
	Profile, Key, Layer string
}

// ValidateDefault reports a top-level default no profile answers to. A default
// a declared record can still project is left alone: the name is legal before
// the pull that supplies it, so a file checked offline must not fail on it.
func ValidateDefault(cfg Config) []Issue {
	if cfg.Default == "" {
		return nil
	}
	if _, declared := cfg.Profiles[cfg.Default]; declared {
		return nil
	}
	if cfg.remoteProjected(cfg.Default) {
		return nil
	}
	return []Issue{{Kind: KindDanglingDefault, Severity: SeverityError, Target: cfg.Default}}
}

// remoteProjected reports whether a declared record can still supply name: a
// prefixed name belongs to the record its first segment names, and a record
// pulled without a prefix lands its profiles bare.
func (c Config) remoteProjected(name string) bool {
	for _, rec := range c.Remotes {
		if rec.NoPrefix {
			return true
		}
	}
	prefix, rest, ok := strings.Cut(name, "/")
	if !ok || rest == "" {
		return false
	}
	_, declared := c.Remotes[prefix]
	return declared
}

// Validate audits the view for dangling extends, cycles, no-op profiles,
// marked secrets still stored in plaintext, values in a format this build
// cannot read, a default naming no profile, and the configurations whose
// resolution changed with the current layer rule.
// Each profile is judged as it resolves: its copies taken together.
func (v StackView) Validate() []Issue {
	var issues, own []Issue
	flat := Config{
		Profiles: map[string]Profile{},
		Sealed:   len(v.Stack) == 1 && v.Stack[0].Doc.Sealed,
	}
	for _, n := range v.ProfileNames() {
		name := model.ProfileName(n)
		parents := v.Stack.Parents(name)
		for _, parent := range parents {
			if !v.Stack.Has(parent) {
				issues = append(issues, v.danglingIssue(n, string(parent)))
			}
		}
		if len(parents) > 0 {
			if _, err := v.Resolve([]string{n}); errors.Is(err, ErrExtendsCycle) {
				issues = append(issues, Issue{Profile: n, Kind: KindCycle, Severity: SeverityError, Detail: err.Error()})
			}
		}
		issues = append(issues, v.remotePolicyIssues(n)...)
		issues = append(issues, v.requiresIssues(n)...)
		issues = append(issues, v.parentOrderIssues(name)...)
		issues = append(issues, v.unsetHidesHigherIssues(name)...)
		flat.Profiles[n] = profileFromModel(v.Stack.Flatten(name))
	}
	own = ValidateOwn(flat)
	defaults := ValidateDefault(Config{Default: v.Default(), Profiles: flat.Profiles, Remotes: v.Records()})
	return slices.Concat(issues, own, defaults)
}

// remotePolicyIssues reports the refusal name would meet at run time when a
// remote value breaks the rules for pulled content. The process environment
// plays no part in the verdict, so none is consulted.
func (v StackView) remotePolicyIssues(name string) []Issue {
	r, err := v.Resolve([]string{name})
	if err != nil {
		return nil
	}
	if err = v.CheckRemoteKeys(r); err == nil {
		_, err = ExpandResolved(r, nil)
	}
	if err == nil {
		return nil
	}
	// The finding carries the step the way the refusal does, apart from the
	// fact: a command is printed by the shell that knows the flags of the
	// session, a sentence after the fact on the same line.
	issue := Issue{Profile: name, Kind: KindRemotePolicy, Severity: SeverityWarning, Detail: err.Error()}
	issue.Step, _ = apperr.HintOf(err)
	return []Issue{issue}
}

// requiresIssues reports the variables name's requires names that neither the
// resolved composition nor the process environment supplies. The check is the
// one the launching commands apply, so a variable exported in the shell closes
// the requirement here too.
func (v StackView) requiresIssues(name string) []Issue {
	r, err := v.Resolve([]string{name})
	if err != nil {
		return nil
	}
	unmet := r.UnmetRequires(func(k string) bool {
		_, ok := os.LookupEnv(k)
		return ok
	})
	if len(unmet) == 0 {
		return nil
	}
	names := make([]string, len(unmet))
	for i, req := range unmet {
		names[i] = req.Name
	}
	return []Issue{{Profile: name, Kind: KindRequiresUnmet, Severity: SeverityWarning, Detail: strings.Join(names, ", ")}}
}

// Validate audits one decoded file as a view of its own; see StackView.Validate.
func Validate(cfg Config) []Issue {
	kind := resolve.Global
	if cfg.Sealed {
		kind = resolve.File
	}
	return StackView{Stack: resolve.Stack{{Kind: kind, Doc: cfg.Model()}}, Store: cfg.Store}.Validate()
}

// SetAndUnset reports every profile of one decoded file that sets and unsets
// the same key. The loader refuses such a file, so the finding comes from a
// lenient parse and explains the refusal to a user upgrading from a release
// that ignored the unset.
func SetAndUnset(cfg Config) []Issue {
	var issues []Issue
	for _, n := range cfg.ProfileNames() {
		p := cfg.Profiles[n]
		for _, u := range p.Unset {
			if envname.Has(p.Env, u) {
				issues = append(issues, Issue{Profile: n, Kind: KindLayerSemantics, Severity: SeverityWarning, Target: u, Detail: DetailSetAndUnset})
			}
		}
	}
	return issues
}

// parentOrderIssues reports each parent more than one copy of name lists:
// the parent now keeps the place its topmost mention gives it, where older
// releases kept the lowest, so the copies' combined order may differ.
func (v StackView) parentOrderIssues(name model.ProfileName) []Issue {
	count := map[model.ProfileName]int{}
	var order []model.ProfileName
	for _, l := range v.Stack.Copies(name) {
		seen := map[model.ProfileName]bool{}
		for _, parent := range l.Doc.Profiles[name].Extends {
			if seen[parent] {
				continue
			}
			seen[parent] = true
			if count[parent] == 0 {
				order = append(order, parent)
			}
			count[parent]++
		}
	}
	var issues []Issue
	for _, parent := range order {
		if count[parent] > 1 {
			issues = append(issues, Issue{Profile: string(name), Kind: KindLayerSemantics, Severity: SeverityWarning, Target: string(parent), Detail: DetailParentOrder})
		}
	}
	return issues
}

// unsetHidesHigherIssues reports each key an unset in a copy of name decides
// while one of name's parents brings a value for it from a layer above that
// copy. Older releases confined an unset to its own layer and those below, so
// the value came through; the unset now decides wherever the value comes from.
func (v StackView) unsetHidesHigherIssues(name model.ProfileName) []Issue {
	parents := v.Stack.Parents(name)
	if len(parents) == 0 {
		return nil
	}
	inherited, err := v.Stack.Resolve(parents...)
	if err != nil {
		return nil
	}
	var issues []Issue
	var decided envmap.Map[struct{}]
	for i := len(v.Stack) - 1; i >= 0; i-- {
		l := v.Stack[i]
		p, ok := l.Doc.Profiles[name]
		if !ok {
			continue
		}
		for _, k := range p.Env.Keys() {
			decided.Set(k, struct{}{})
		}
		for _, u := range p.Unset {
			if decided.Has(u) {
				continue
			}
			decided.Set(u, struct{}{})
			src, ok := inherited.Sources.Get(u)
			if !ok || v.layerIndex(src) <= i {
				continue
			}
			issues = append(issues, Issue{
				Profile: string(name), Kind: KindLayerSemantics, Severity: SeverityWarning,
				Target: u, Detail: DetailUnsetHidesHigher,
				Layer:  layerLabel(resolve.Source{Layer: l.Kind, Record: l.Record}),
				Parent: string(src.Profile) + " (" + layerLabel(src) + ")",
			})
		}
	}
	return issues
}

// layerIndex is the position in the stack of the topmost layer src can name:
// its kind, its record for remote content, and a copy of its profile.
func (v StackView) layerIndex(src resolve.Source) int {
	for i := len(v.Stack) - 1; i >= 0; i-- {
		l := v.Stack[i]
		if l.Kind != src.Layer || (l.Kind == resolve.Remote && l.Record != src.Record) {
			continue
		}
		if _, ok := l.Doc.Profiles[src.Profile]; ok {
			return i
		}
	}
	return -1
}

// layerSemanticsReason renders a layer-semantics-changed finding.
func (i Issue) layerSemanticsReason() string {
	switch i.Detail {
	case DetailSetAndUnset:
		return fmt.Sprintf("sets and unsets %q in one copy; older releases ignored the unset, and the file no longer loads: keep the value or the unset", i.Target)
	case DetailParentOrder:
		return fmt.Sprintf("several copies extend %q; it now keeps the place the topmost copy gives it, which can change which parent's value wins", i.Target)
	case DetailUnsetHidesHigher:
		return fmt.Sprintf("the %s copy's unset of %q now also hides the value %s brings from a higher layer; set %q in the topmost copy to keep it", i.Layer, i.Target, i.Parent, i.Target)
	}
	return string(i.Kind)
}

// ValidateGlobal audits the global config over the remote layers it sits on
// (File="global"), catching a global profile that extends a name only the local
// file provides. Remote content is a lower layer, not a project-local one, so a
// global profile extending a remote-provided profile resolves through those
// layers and must not read as dangling. Only the profiles the global file itself
// declares are attributed to this pass; remote content's own findings belong to
// the merged pass. A load or parse failure is returned as an error, not reported
// as a valid file.
func ValidateGlobal(globalPath string) ([]Issue, error) {
	view, err := LoadStack(globalPath, false, "")
	if err != nil {
		return nil, err
	}
	global := view.Stack[len(view.Stack)-1].Doc
	var issues []Issue
	for _, is := range view.Validate() {
		// A requirement is judged by the merged pass: this view has no local
		// file, so a variable the project supplies would read as missing.
		if is.Kind == KindRequiresUnmet {
			continue
		}
		if _, declared := global.Profiles[model.ProfileName(is.Profile)]; !declared {
			continue
		}
		is.File = "global"
		issues = append(issues, is)
	}
	return issues, nil
}

// danglingIssue grades one extends parent no profile defines as an error and
// carries the pull that would supply it when the parent's prefix is a declared
// but unpulled record. Strict scoping leaves no authorship to grade: a remote
// file cannot name a parent outside its own namespace, so a reference no
// profile defines is a concrete breakage whoever declared it.
func (v StackView) danglingIssue(profile, parent string) Issue {
	issue := Issue{Profile: profile, Kind: KindDanglingExtends, Severity: SeverityError, Target: parent}
	if name, ok := unpulledRecord(v.Records(), v.Store, parent); ok {
		issue.Hint = fmt.Sprintf("remote %q is declared but its content is not pulled", name)
		issue.Step = apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{name}}}
	}
	return issue
}

// unpulledRecord names the record whose pull would supply parent: its prefix
// is a record declared but never pulled. It stays empty when no pull can help:
// an undeclared prefix is a typo, and a pulled record that lacks the profile
// upstream will not gain it by fetching again.
func unpulledRecord(records map[string]RemoteRecord, rs store.Remotes, parent string) (string, bool) {
	name, rest, ok := strings.Cut(parent, "/")
	if !ok || rest == "" || !ValidRecordName(name) {
		return "", false
	}
	if _, declared := records[name]; !declared {
		return "", false
	}
	if fi, err := os.Stat(rs.ContentPath(name)); err == nil && !fi.IsDir() {
		return "", false
	}
	return name, true
}
