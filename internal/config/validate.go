package config

import (
	"errors"
	"fmt"
	"github.com/neiromaster/enver/internal/store"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
)

// IssueKind labels the class of a config-health finding.
type IssueKind string

const (
	KindDanglingExtends    IssueKind = "dangling-extends"
	KindCycle              IssueKind = "cycle"
	KindEmpty              IssueKind = "empty"
	KindContradictoryUnset IssueKind = "contradictory-unset"
	KindPlaintextSecret    IssueKind = "plaintext-secret"
	KindMarkedEmpty        IssueKind = "marked-empty"
	KindDanglingDefault    IssueKind = "dangling-default"
	KindReadableSecrets    IssueKind = "readable-secrets"
)

// detailURLCredentials grades a plaintext-secret issue as a URL credential
// value rather than a ~-marked key.
const detailURLCredentials = "url-credentials"

// Severity grades how loudly an Issue surfaces.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	// SeverityNote grades an advisory that never fails a check: ciphertext
	// that decrypts only for its author, KDF parameters above this build's
	// defaults, an extends target file mode cannot verify.
	SeverityNote Severity = "note"
)

// Issue is one config-health finding.
type Issue struct {
	Profile  string
	Kind     IssueKind
	Severity Severity
	Target   string // dangling target, unset key
	Detail   string // kind-specific detail (cycle chain path, what makes a plaintext value a secret)
	Hint     string // actionable lead: which remote expects a missing parent, the pull that supplies it
	File     string // source scope when known (e.g. "global"); "" means the merged view
}

func (i Issue) String() string {
	if i.Profile == "" {
		return i.Reason()
	}
	return fmt.Sprintf("%s: %s", i.Profile, i.Reason())
}

// Reason renders the finding without the profile name, so a caller that names
// the profile itself does not repeat it.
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
	case KindContradictoryUnset:
		return fmt.Sprintf("unsets %q which it also defines in env", i.Target)
	case KindPlaintextSecret:
		if i.Detail == detailURLCredentials {
			return fmt.Sprintf("%q embeds URL credentials but is stored in plaintext", i.Target)
		}
		return fmt.Sprintf("%q is marked secret but stored in plaintext", i.Target)
	case KindMarkedEmpty:
		return "marked for publication but declares neither profiles nor remotes"
	case KindDanglingDefault:
		return fmt.Sprintf("default %q names no profile", i.Target)
	case KindReadableSecrets:
		return fmt.Sprintf("%s is readable by other users (mode %s) and holds plaintext secrets; run `chmod 600 %s` or `%s`", i.Target, i.Detail, i.Target, HintCommand("encrypt"))
	}
	return string(i.Kind)
}

// ValidateOwn reports the health findings that concern one file's own
// declarations: an empty profile, a ~-marked key or a URL credential stored
// in plaintext, and a profile that defines and unsets the same key in one
// layer. It names no extends relations, so a file that legitimately extends
// into a record it declares can be checked with it alone; Validate adds the
// dangling and cycle rules the merged view needs.
func ValidateOwn(cfg Config) []Issue {
	var issues []Issue
	for _, n := range cfg.ProfileNames() {
		p := cfg.Profiles[n]
		if len(p.Env) == 0 && len(p.Extends) == 0 && len(p.Unset) == 0 {
			issues = append(issues, Issue{Profile: n, Kind: KindEmpty, Severity: SeverityWarning})
		}
		for _, k := range slices.Sorted(maps.Keys(p.Env)) {
			if crypto.IsEncrypted(p.Env[k]) {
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
		for _, u := range p.Unset {
			if !envname.Has(p.Env, u) {
				continue
			}
			// A definition and an unset from different layers is the documented
			// cross-layer fence (a local unset stripping a shared global key),
			// not a contradiction; only same-layer pairs misconfigure one file.
			if cfg.unsetLayer(n, u) != cfg.layerOf(n, u) {
				continue
			}
			issues = append(issues, Issue{Profile: n, Kind: KindContradictoryUnset, Severity: SeverityWarning, Target: u})
		}
	}
	return issues
}

// ValidateFileAccess reports a config file that users other than its owner
// can read while it holds ~-marked values in plaintext. enver creates its
// files private, but one written by an older version or by hand may not be.
// label names the file in the report ("global", "local", or "" for a named
// file). Never reported on Windows, where mode bits say nothing about access.
func ValidateFileAccess(path, label string, cfg Config) []Issue {
	mode, open := store.OthersCanRead(path)
	if !open || !hasMarkedPlaintext(cfg) {
		return nil
	}
	return []Issue{{Kind: KindReadableSecrets, Severity: SeverityWarning, Target: path, Detail: fmt.Sprintf("%04o", uint32(mode)), File: label}}
}

func hasMarkedPlaintext(cfg Config) bool {
	return len(MarkedPlaintext(cfg)) > 0
}

// MarkedPlaintext lists the ~-marked values cfg still holds in plaintext,
// each with the layer whose file carries it, so a caller can say which file
// to encrypt.
func MarkedPlaintext(cfg Config) []MarkedValue {
	var out []MarkedValue
	for _, n := range cfg.ProfileNames() {
		p := cfg.Profiles[n]
		for _, k := range slices.Sorted(maps.Keys(p.Env)) {
			if p.Marked[k] && !crypto.IsEncrypted(p.Env[k]) {
				out = append(out, MarkedValue{Profile: n, Key: k, Layer: cfg.layerOf(n, k)})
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

// Validate audits cfg for dangling extends, cycles, no-op profiles, unset
// contradictions, marked secrets still stored in plaintext, and a default
// naming no profile.
func Validate(cfg Config) []Issue {
	exists := map[string]bool{}
	for n := range cfg.Profiles {
		exists[n] = true
	}
	var issues []Issue
	for _, n := range cfg.ProfileNames() {
		p := cfg.Profiles[n]
		for _, parent := range p.Extends {
			if !exists[parent] {
				issues = append(issues, cfg.danglingIssue(n, parent))
			}
		}
		if len(p.Extends) > 0 {
			if _, err := cfg.ResolveProfile(n); err != nil {
				if errors.Is(err, ErrExtendsCycle) {
					issues = append(issues, Issue{Profile: n, Kind: KindCycle, Severity: SeverityError, Detail: err.Error()})
				}
			}
		}
	}
	return append(append(issues, ValidateOwn(cfg)...), ValidateDefault(cfg)...)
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
	global, err := load(store.GlobalPath(globalPath))
	if err != nil {
		return nil, err
	}
	view, err := LoadMerged(globalPath, false)
	if err != nil {
		return nil, err
	}
	var issues []Issue
	for _, is := range Validate(view) {
		if _, declared := global.Profiles[is.Profile]; !declared {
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
func (c Config) danglingIssue(profile, parent string) Issue {
	return Issue{Profile: profile, Kind: KindDanglingExtends, Severity: SeverityError, Target: parent, Hint: c.pullHint(parent)}
}

// pullHint names the pull that would supply parent when its prefix is a record
// declared but never pulled. It stays empty when no pull can help: an
// undeclared prefix is a typo, and a pulled record that lacks the profile
// upstream will not gain it by fetching again.
func (c Config) pullHint(parent string) string {
	name, rest, ok := strings.Cut(parent, "/")
	if !ok || rest == "" || !ValidRecordName(name) {
		return ""
	}
	if _, declared := c.Remotes[name]; !declared {
		return ""
	}
	if fi, err := os.Stat(store.RemoteContentPath(name)); err == nil && !fi.IsDir() {
		return ""
	}
	return fmt.Sprintf("remote %q is declared but its content is not pulled, so run `%s` to fetch it", name, PullCommand(name))
}
