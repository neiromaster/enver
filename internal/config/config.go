// Package config loads, layers and resolves enver profiles.
package config

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// ErrExtendsCycle marks an extends chain that loops back on itself; callers
// detect it with errors.Is to tell a cycle apart from a dangling parent. It is
// the resolver's cycle sentinel under the name a config caller knows it by: a
// cycle the gate or the resolver finds is the same refusal.
var ErrExtendsCycle = resolve.ErrCycle

// Profile is one named environment profile.
type Profile struct {
	Restrictions map[string]model.Restriction `yaml:"-"`
	Extends      Extends                      `yaml:"extends"`
	Unset        Unsets                       `yaml:"unset"` // env keys enver must not set in the resolved env
	Env          map[string]string            `yaml:"env"`
	Comments     map[string]string            `yaml:"-"` // env key → comment; filled at decode
	// Marked holds the env keys written with a secret mark, by runtime name;
	// nil when the decoded profile carries none. Filled at decode.
	Marked      map[string]bool `yaml:"-"`
	Description string          `yaml:"description,omitempty"`
	Requires    Requirements    `yaml:"requires"`
}

// UnmarshalYAML decodes a profile and, in the same pass, rebuilds its env from
// the YAML nodes — stripping the secret mark into Marked, rejecting a malformed
// one, and keying each HeadComment by the stripped name. The plain map decode
// cannot: it leaves the mark in the keys and drops a bare `~` key silently. The
// unset list loses the mark too, so a fence spelled with it still bites.
func (p *Profile) UnmarshalYAML(value *yaml.Node) error {
	type raw Profile
	var r raw
	if err := value.Decode(&r); err != nil {
		return err
	}
	*p = Profile(r)
	var unset Unsets
	for _, u := range p.Unset {
		name, _ := envname.SplitMarked(u)
		unset = appendUniq(unset, name)
	}
	p.Unset = unset
	env := yamldoc.EnvMapping(value)
	if env == nil {
		// The decoder resolved an env the node walk cannot see; a silent drop
		// would lose the whole environment, so refuse the shape instead.
		if len(r.Env) > 0 {
			return fmt.Errorf("profile env is not a mapping enver can read")
		}
		return nil
	}
	p.Env = nil
	if err := p.applyEnvMapping(env); err != nil {
		return err
	}
	p.Marked = markedOrNil(p.Marked)
	return nil
}

// applyEnvMapping records one env mapping's entries, merge keys included: `<<`
// sources land lowest priority first, so an explicit key still overrides the
// merged copy it shares a name with, and a mark written inside an anchor is
// honored. Names collide only within the mapping that spells them out — an
// override is what a merge is for. A plain override clears a merged mark, the
// same way any later mention of a key wins.
func (p *Profile) applyEnvMapping(env *yaml.Node) error {
	sources := yamldoc.MergeSources(env)
	for i := len(sources) - 1; i >= 0; i-- {
		if err := p.applyEnvMapping(sources[i]); err != nil {
			return err
		}
	}
	authored := map[string]string{} // runtime name → key as written
	for i := 0; i+1 < len(env.Content); i += 2 {
		keyNode, valNode := env.Content[i], env.Content[i+1]
		if keyNode.Tag == "!!merge" {
			continue
		}
		name, marked := envname.SplitMarked(keyNode.Value)
		if name == "" && marked {
			return fmt.Errorf("env key %q carries the secret mark but no name", keyNode.Value)
		}
		if envname.IsMarked(name) || name == string(envname.SecretMark) {
			return fmt.Errorf("env key %q has a doubled secret mark; write one `~`", keyNode.Value)
		}
		if prev, ok := envname.Get(authored, name); ok {
			return fmt.Errorf("env keys %q and %q are the same variable; keep one", prev, keyNode.Value)
		}
		var v string
		if err := valNode.Decode(&v); err != nil {
			return err
		}
		envname.Set(authored, name, keyNode.Value)
		if p.Env == nil {
			p.Env = map[string]string{}
		}
		envname.Set(p.Env, name, v)
		if marked {
			if p.Marked == nil {
				p.Marked = map[string]bool{}
			}
			envname.Set(p.Marked, name, true)
		} else {
			envname.Delete(p.Marked, name)
		}
		if c := keyNode.HeadComment; c != "" {
			if p.Comments == nil {
				p.Comments = map[string]string{}
			}
			p.Comments[name] = stripCommentPrefix(c)
		}
	}
	return nil
}

// stripCommentPrefix removes the leading "# " the YAML parser keeps on the
// first line of a HeadComment. Later lines keep their prefixes; the dotenv
// formatter normalizes per line at render time.
func stripCommentPrefix(c string) string {
	if len(c) >= 2 && c[0] == '#' && c[1] == ' ' {
		return c[2:]
	}
	return c
}

// Layer labels the provenance of a resolved value names.
const (
	LayerGlobal = "global"
	LayerLocal  = "local"
	LayerFile   = "file"
)

// remoteLayerPrefix heads the label a remote's content carries, followed by the
// record name.
const remoteLayerPrefix = "remote:"

// RemoteName returns the record name a remote layer label carries. ok is false
// for a label that names a user layer.
func RemoteName(layer string) (string, bool) {
	return strings.CutPrefix(layer, remoteLayerPrefix)
}

// IsRemoteLayer reports whether layer names content a remote supplied. Callers
// that must tell a remote's values from the user's own — a decrypt failure a
// consumer may not be able to fix, say — read it here rather than spell the
// prefix themselves.
func IsRemoteLayer(layer string) bool {
	_, ok := RemoteName(layer)
	return ok
}

// Config is one decoded config file in the shape the writers and the file
// checks take. Resolution reads the layer stack instead; see StackView.
type Config struct {
	Sealed   bool                    `yaml:"-"`
	Default  string                  `yaml:"default"`
	Profiles map[string]Profile      `yaml:"profiles"`
	Remotes  map[string]RemoteRecord `yaml:"remotes"` // record name → source
	// Store is the remote store the file's records are pulled into, for the
	// pull hint a missing profile gets. Zero for a file loaded on its own.
	Store store.Remotes `yaml:"-"`
}

// load reads a single YAML file. A missing file yields an empty Config, no error.
func load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, nil
		}
		return Config{}, apperr.Wrap(err, apperr.Config, fmt.Sprintf("read %s", path))
	}
	return parseConfig(path, data)
}

// parseConfig decodes one config document and applies the load-time name
// validation every enver config file gets. Remote content goes through it too:
// a remote is just a config file, so invalid names a pull somehow landed are
// refused at load rather than resolved. label names the document in parse
// errors — a file path for user files, a role for content a caller already
// identifies in its own wrap.
func parseConfig(label string, data []byte) (Config, error) {
	var root yaml.Node
	if yaml.Unmarshal(data, &root) == nil && model.HasSnapshotFields(&root) {
		return Config{}, apperr.New(apperr.Config, "snapshot metadata requires --file")
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return c, apperr.Wrap(err, apperr.Config, fmt.Sprintf("parse %s: %v", label, err))
	}
	if err := CheckEnvNames(c); err != nil {
		return c, apperr.Wrap(err, apperr.Config, fmt.Sprintf("parse %s: %v", label, err))
	}
	return c, nil
}

// LoadFile parses one YAML config file; a missing file yields an empty Config.
func LoadFile(path string) (Config, error) {
	return load(path)
}

// LoadExplicitFile is reserved for standalone --file targets.
func LoadExplicitFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	doc, err := model.DecodeFile(data, path)
	if err != nil {
		return Config{}, err
	}
	return FromModel(doc), nil
}

func LoadTarget(path string, explicit bool) (Config, error) {
	if explicit {
		return LoadExplicitFile(path)
	}
	return LoadFile(path)
}

// CheckEnvNames rejects invalid names — hand-authored in YAML — for env keys
// and unset entries, and for remote record names. Env names reach eval'd
// export lines and child environments unquoted, so a name with shell
// metacharacters is code execution. Record names become profile prefixes and
// content file names, so one outside the single-level rule is an escape from
// the namespace pull writes into. Neither is a typo to carry silently. Every
// file the load path parses gets this check; the pull gate applies it to
// fetched content too, so a file load would refuse never reaches disk.
func CheckEnvNames(c Config) error {
	for _, name := range slices.Sorted(maps.Keys(c.Remotes)) {
		if !ValidRecordName(name) {
			return fmt.Errorf("remotes defines invalid record name %q (want [A-Za-z0-9][A-Za-z0-9_-]*)", name)
		}
	}
	for _, name := range c.ProfileNames() {
		if err := checkProfileEnvNames(name, c.Profiles[name]); err != nil {
			return err
		}
	}
	return nil
}

// checkProfileEnvNames is the write-side twin of the load-time check: no
// invalid name is ever written, whatever authored the Profile struct.
func checkProfileEnvNames(name string, p Profile) error {
	for _, k := range slices.Sorted(maps.Keys(p.Env)) {
		if !envname.Valid(k) {
			return fmt.Errorf("profile %q defines invalid env key name %q (want [A-Za-z_][A-Za-z0-9_]*)", name, k)
		}
	}
	for _, u := range p.Unset {
		if !envname.Valid(u) {
			return fmt.Errorf("profile %q unsets invalid env key name %q (want [A-Za-z_][A-Za-z0-9_]*)", name, u)
		}
	}
	for _, q := range p.Requires {
		if !envname.Valid(q.Name) {
			return fmt.Errorf("profile %q requires invalid env key name %q (want [A-Za-z_][A-Za-z0-9_]*)", name, q.Name)
		}
	}
	return nil
}

// findLocal reports the local layer as a 0-or-1-element slice for LoadStack.
func findLocal() []string {
	p := store.LocalPath()
	if _, err := os.Stat(p); err != nil {
		return nil
	}
	return []string{p}
}

// Source identifies where a resolved env value came from: the profile that last
// set it along the chain, and the layer whose copy of that profile carried the
// winning value ("global", "local", "file", or "remote:<name>"). A key
// overridden by a closer parent or child reports the override, matching value
// provenance.
type Source struct {
	Restriction model.Restriction `json:"-"`
	Profile     string            `json:"profile"`
	Layer       string            `json:"layer"`
}

// Requirement is one variable a resolved composition requires, with the
// profile in the chain that declared it and whether it is expected to be a
// secret.
type Requirement struct {
	Name    string
	Secret  bool
	Profile string
}

// Resolved is the outcome of resolving a profile: the merged env, the merged
// comments (nearest commented definer wins, matching value provenance), the
// per-key source provenance, the secret marks whose winning entry carried one,
// the unset tombstones, and the self-first lineage chain. Encrypted and
// Undecryptable are filled in by the run layer, not by resolution: config
// recognizes ciphertext but never decrypts, so the at-rest report belongs to
// the caller that does.
type Resolved struct {
	Env      map[string]string
	Comments map[string]string
	Sources  map[string]Source
	// Marked holds the keys written with a secret mark by their winning entry;
	// nil when no key ends up marked.
	Marked map[string]bool
	// Encrypted holds the keys whose value was ciphertext at rest before
	// resolution decrypted it; nil when no value was encrypted.
	Encrypted map[string]bool
	// Derived is for preview masking only, not a secret mark at rest.
	Derived map[string]bool
	// Undecryptable holds the keys whose ciphertext stayed unread because no key
	// source resolved, each with the reason to display; nil when every value was
	// readable.
	Undecryptable map[string]string
	// Unsets reports the keys deliberately absent from Env, each attributed to
	// the profile whose unset last removed (or declared) it. A closer
	// redefinition clears the tombstone; a tombstone never coexists with a
	// live key.
	Unsets map[string]Source
	Chain  []string
	// Requires lists the variables the chain requires through requires:, in
	// chain order, a name declared more than once keeping its first mention.
	Requires []Requirement
}

// UnmetRequires returns the requirements neither the resolved env nor present
// supplies, in declaration order; present reports what the process
// environment has.
func (r Resolved) UnmetRequires(present func(string) bool) []Requirement {
	var out []Requirement
	for _, req := range r.Requires {
		if envname.Has(r.Env, req.Name) || present(req.Name) {
			continue
		}
		out = append(out, req)
	}
	return out
}

// profileNotFound is the error a reference to a name no layer defines gets: the
// fact alone, and the next step apart from it — the pull that would supply the
// name when it is a profile of a declared but unpulled record, else a guess at
// what was meant, else the names that are there when they are few. Pull cannot
// help an undeclared prefix, so that case keeps no command. A name that is not
// there is a problem in the configuration, so the error carries that exit
// class.
func (c Config) profileNotFound(name string) error {
	notFound := func(format string, args ...any) *apperr.Error {
		return apperr.New(apperr.Config, fmt.Sprintf(format, args...))
	}
	if record, ok := unpulledRecord(c.Remotes, c.Store, name); ok {
		return notFound("profile %q not found", name).WithHint(apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{record}}})
	}
	names := c.ProfileNames()
	if guess := ClosestName(name, names); guess != "" {
		return notFound("profile %q not found", name).WithHint(apperr.Hint{Text: fmt.Sprintf("did you mean %q?", guess)})
	}
	if len(names) > 0 && len(names) <= maxListedProfiles {
		return notFound("profile %q not found", name).WithHint(apperr.Hint{Text: "available: " + strings.Join(names, ", ")})
	}
	return notFound("profile %q not found", name)
}

// maxListedProfiles caps the "available:" list a not-found error carries; a
// longer list is noise, and enver list shows it in full.
const maxListedProfiles = 10

// ClosestName picks the name a mistyped one most likely meant: one within
// two edits, or one sharing a prefix of at least three characters. The fewest
// edits wins, then the name that sorts first; "" when nothing is close. The
// "did you mean" step of a mistyped profile name and of a mistyped key name
// both read it.
func ClosestName(name string, names []string) string {
	best, bestDist := "", -1
	for _, cand := range names {
		d := editDistance(name, cand)
		if d > 2 && commonPrefixLen(name, cand) < 3 {
			continue
		}
		if bestDist < 0 || d < bestDist || (d == bestDist && cand < best) {
			best, bestDist = cand, d
		}
	}
	return best
}

func commonPrefixLen(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	n := 0
	for n < len(ra) && n < len(rb) && ra[n] == rb[n] {
		n++
	}
	return n
}

// editDistance is the Levenshtein distance between a and b, over runes.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// ProfileNames returns the profile names sorted alphabetically.
func (c Config) ProfileNames() []string {
	names := make([]string, 0, len(c.Profiles))
	for n := range c.Profiles {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// urlCredRe matches a value that embeds credentials in a URL authority, e.g.
// postgres://user:pass@db.internal:5432/app. Such values are secrets even under
// a generic key (DATABASE_URL, CONNECTION_STRING). The userinfo is matched
// before the @ so a password may contain `/` and a token may be the bare
// username (https://TOKEN@github.com/...). Plain URLs without a userinfo
// component (https://api.example.com) are not secrets.
var urlCredRe = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.\-]*://(?:[^/@\s:]*:[^@\s]*|[^/@\s:]+)@`)

// IsSensitive reports whether a value should be masked on display because it
// embeds credentials in a URL authority.
func IsSensitive(value string) bool {
	return urlCredRe.MatchString(value)
}

// ShouldEncrypt reports whether a key/value pair is a candidate for
// enver encrypt: the key carries the ~ mark, or the value embeds URL
// credentials.
func ShouldEncrypt(key, value string) bool {
	_, marked := envname.SplitMarked(key)
	return marked || IsSensitive(value)
}

// ShouldMask reports whether a resolved value must be masked in text output:
// the winning entry carries the ~ mark, the value is ciphertext at rest, or
// the value embeds credentials in a URL authority.
func ShouldMask(value string, marked, encrypted bool) bool {
	return marked || encrypted || IsSensitive(value)
}

// MaskValue redacts a value for display. A secret shows its first four
// characters only when the value is long enough to keep the prefix no more
// than a third of it; shorter values reveal just their length.
func MaskValue(v string, secret bool) string {
	if !secret || v == "" {
		return v
	}
	if len(v) >= 12 {
		return v[:4] + "…" + fmt.Sprintf("(len=%d)", len(v))
	}
	return fmt.Sprintf("(len=%d)", len(v))
}

// appendUniq appends entries not already present by envname.Equal semantics —
// on Windows a case-variant counts as present, keeping one entry per real
// variable.
func appendUniq(dst []string, add ...string) []string {
	for _, x := range add {
		if !slices.ContainsFunc(dst, func(d string) bool { return envname.Equal(d, x) }) {
			dst = append(dst, x)
		}
	}
	return dst
}

// markedOrNil returns m, or nil when it holds no key, so a profile with no
// marks carries none.
func markedOrNil(m map[string]bool) map[string]bool {
	if len(m) == 0 {
		return nil
	}
	return m
}
