package render

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/envname"
)

// dimStyle and boldStyle carry the text theme of a listing, mirroring the
// screen one: comments fade back, keys carry the emphasis. Values stay plain
// so they read and copy cleanly.
var (
	dimStyle  = lipgloss.NewStyle().Faint(true)
	boldStyle = lipgloss.NewStyle().Bold(true)
)

// EnvListing is what a resolved composition shows: the profiles that took
// part, the live values with the copy each came from, the keys deliberately
// absent, and the state of the secret-marked values.
type EnvListing struct {
	// Profile is the label the composition is shown under: the profiles asked
	// for, joined with "+".
	Profile string
	Chain   []string
	Env     map[string]string
	Sources map[string]config.Source
	Unsets  map[string]config.Source
	// Marked and Encrypted are the resolved secret marks and at-rest
	// encryption state, both nil when empty.
	Marked    map[string]bool
	Encrypted map[string]bool
	// Derived is for preview masking only, not a secret mark at rest.
	Derived map[string]bool
	// Undecryptable maps a key to why its ciphertext stayed unread; nil unless
	// no key source resolved.
	Undecryptable map[string]string
	// Requires lists the variables the composition requires through
	// requires:, in chain order, a secret expectation keeping its mark.
	Requires []config.Requirement
}

// RequirementNames spells requirements the way the config writes them: with
// the secret mark where the requirement expects one.
func RequirementNames(reqs []config.Requirement) []string {
	if len(reqs) == 0 {
		return nil
	}
	out := make([]string, len(reqs))
	for i, req := range reqs {
		out[i] = envname.JoinMarked(req.Name, req.Secret)
	}
	return out
}

// EnvOptions carries a listing's toggles so call sites read by name instead of
// trailing positional bools.
type EnvOptions struct {
	// File says the run read the one file named by --file: one file is the
	// whole config, so a global-labeled entry presents as the file layer.
	File     bool
	Unmasked bool
	// Color styles keys bold and every comment dim; the caller gates it on the
	// destination being a terminal (never under NO_COLOR or TERM=dumb) so pipes
	// stay clean.
	Color bool
	// KeysOnly prints the names of the live keys alone, one per line: no
	// header, no values, no tombstones. It applies to the text listing; the
	// JSON shape always carries the values.
	KeysOnly bool
}

// layerName is the layer a provenance render shows: under --file a
// global-labeled entry presents as the file layer.
func layerName(file bool, layer string) string {
	if file && layer == config.LayerGlobal {
		return config.LayerFile
	}
	return layer
}

// relabelSources restamps each source's layer through layerName, so the JSON
// provenance names layers the way the text comment does.
func relabelSources(file bool, sources map[string]config.Source) map[string]config.Source {
	if !file {
		return sources
	}
	out := make(map[string]config.Source, len(sources))
	for k, s := range sources {
		s.Layer = layerName(file, s.Layer)
		out[k] = s
	}
	return out
}

// markNote flags a row whose value carries the secret mark but still sits in
// plaintext: the mark's promise of encryption is not kept yet.
const markNote = "~ marked, not encrypted"

// Env writes the resolved env to w as `K=V`, masked unless opts.Unmasked is
// set: a marked or at-rest-encrypted value masks whatever its name looks like,
// and a marked row still in plaintext says so. A key whose ciphertext could not
// be read carries the reason in place of its value — masking or revealing it
// would both pretend to know what it holds. When provenance is present, each
// line is annotated with the defining profile and layer (`# from anth (global)`)
// so the chain header stays a summary and the per-key winner is debuggable.
// Unset keys interleave in the same sort as comment rows
// (`# KEY — unset by "anth"`), mirroring the dotenv export: the deliberately
// absent variables stay visible next to the live ones. A live key wins its row
// — Resolved keeps env and unsets disjoint, and the sorted union collapses any
// violation rather than rendering it. Every piece of data — a key, a value, a
// name in a comment — is shown with its control and format characters escaped,
// so a value written in a config file cannot drive the terminal; the styling
// wraps the escaped text, never the other way round. With opts.KeysOnly the
// listing is the names of the live keys alone, one per line, for a script that
// asks what a profile sets without reading a value.
func Env(w io.Writer, l EnvListing, opts EnvOptions) error {
	if opts.KeysOnly {
		for _, k := range slices.Sorted(maps.Keys(l.Env)) {
			Fprintln(w, k)
		}
		return nil
	}
	var dim, bold lipgloss.Style
	if opts.Color {
		dim, bold = dimStyle, boldStyle
	}
	if _, err := fmt.Fprintln(w, dim.Render("# profile: "+Text(strings.Join(l.Chain, " → ")))); err != nil {
		return err
	}
	if len(l.Requires) > 0 {
		if _, err := fmt.Fprintln(w, dim.Render(Text("# requires: "+strings.Join(RequirementNames(l.Requires), ", ")))); err != nil {
			return err
		}
	}
	for _, k := range envname.SortedUnion(l.Env, l.Unsets) {
		v, live := l.Env[k]
		if !live {
			if _, err := fmt.Fprintln(w, dim.Render(Text(fmt.Sprintf("# %s — unset by %q", k, l.Unsets[k].Profile)))); err != nil {
				return err
			}
			continue
		}
		marked, encrypted := l.Marked[k], l.Encrypted[k]
		if reason, ok := l.Undecryptable[k]; ok {
			v = "(cannot decrypt: " + reason + ")"
		} else if !opts.Unmasked {
			v = l.maskedValue(k)
		}
		comment := ""
		if s, ok := l.Sources[k]; ok {
			comment = fmt.Sprintf("# from %s (%s)", s.Profile, layerName(opts.File, s.Layer))
		}
		if marked && !encrypted {
			comment = strings.TrimSpace(comment + " " + markNote)
		}
		line := bold.Render(Text(k)) + "=" + Text(v)
		if comment != "" {
			line += "  " + dim.Render(Text(comment))
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// showJSON is the machine-readable shape of the JSON listing of a composition.
type showJSON struct {
	Profile string                   `json:"profile"`
	Chain   []string                 `json:"chain"`
	Env     map[string]string        `json:"env"`
	Sources map[string]config.Source `json:"sources,omitempty"`
	Unsets  map[string]config.Source `json:"unsets,omitempty"`
	// Undecryptable names the keys whose ciphertext stayed unread, with the
	// reason. Those keys are absent from Env, so no consumer acts on ciphertext;
	// the map is omitted when every value was readable.
	Undecryptable map[string]string `json:"undecryptable,omitempty"`
	// Requires lists the required variables with their secret mark, omitted
	// when the composition requires nothing.
	Requires []string `json:"requires,omitempty"`
}

// EnvJSON writes the resolved env as JSON. A value the text listing masks —
// marked, encrypted, derived from either, or carrying URL credentials — is printed
// with the same mask unless opts.Unmasked is set (--no-mask), so the machine
// payload does not hand out a secret the text would hide. Provenance rides
// along per key, as do the unset tombstones — omitted entirely when there are
// none, so profiles without unsets keep their previous shape. A key whose
// ciphertext stayed unread is reported instead of rendered: handing out
// ciphertext where a value belongs is the trap the report exists to avoid.
func EnvJSON(w io.Writer, l EnvListing, opts EnvOptions) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(showJSON{
		Profile:       l.Profile,
		Chain:         l.Chain,
		Env:           jsonEnv(l, opts.Unmasked),
		Sources:       relabelSources(opts.File, l.Sources),
		Unsets:        relabelSources(opts.File, l.Unsets),
		Undecryptable: l.Undecryptable,
		Requires:      RequirementNames(l.Requires),
	})
}

func (l EnvListing) maskedValue(k string) string {
	v := l.Env[k]
	// Even a four-byte prefix could reveal an entire substituted secret.
	if l.Derived[k] && v != "" {
		return fmt.Sprintf("(len=%d)", len(v))
	}
	return config.MaskValue(v, config.ShouldMask(v, l.Marked[k], l.Encrypted[k]))
}

// jsonEnv is the env of the JSON payload: unreadable keys dropped and, unless
// unmasked, every value the text listing masks replaced by its mask.
func jsonEnv(l EnvListing, unmasked bool) map[string]string {
	env := readableOnly(l.Env, l.Undecryptable)
	if unmasked || len(env) == 0 {
		return env
	}
	out := make(map[string]string, len(env))
	for k := range env {
		out[k] = l.maskedValue(k)
	}
	return out
}

// readableOnly drops the keys reported unreadable from a machine payload: the
// report says why they are absent, and nothing downstream mistakes ciphertext
// for a value.
func readableOnly(env map[string]string, undecryptable map[string]string) map[string]string {
	if len(undecryptable) == 0 {
		return env
	}
	out := make(map[string]string, len(env))
	for k, v := range env {
		if _, unread := undecryptable[k]; !unread {
			out[k] = v
		}
	}
	return out
}

// maxListedKeys caps the "available:" list an unknown key carries in its next
// step; a longer list is noise.
const maxListedKeys = 10

// Select narrows a listing to the keys asked for, in the spelling the profile
// gives them; an empty only keeps the listing as it was. A key the profile
// neither sets nor unsets is refused before anything is printed, with the
// next step a mistyped name gets: the nearest key, or the keys there are. The
// label and the chain stay the ones of the whole composition — the keys were
// chosen from it, not resolved from something smaller.
func Select(l EnvListing, only []string) (EnvListing, error) {
	if len(only) == 0 {
		return l, nil
	}
	keys := envname.SortedUnion(l.Env, l.Unsets)
	keep := make(map[string]bool, len(only))
	for _, want := range only {
		found := false
		for _, k := range keys {
			if envname.Equal(k, want) {
				keep[k], found = true, true
			}
		}
		if !found {
			return EnvListing{}, missingKey(l.Profile, want, keys)
		}
	}
	env := make(map[string]string, len(keep))
	for k := range keep {
		if v, ok := l.Env[k]; ok {
			env[k] = v
		}
	}
	return EnvListing{
		Profile:       l.Profile,
		Chain:         l.Chain,
		Env:           env,
		Sources:       subset(l.Sources, keep),
		Unsets:        subset(l.Unsets, keep),
		Marked:        subset(l.Marked, keep),
		Encrypted:     subset(l.Encrypted, keep),
		Derived:       subset(l.Derived, keep),
		Undecryptable: subset(l.Undecryptable, keep),
		Requires:      l.Requires,
	}, nil
}

// missingKey refuses a key no copy of the composition sets or unsets: a name
// that is not there is a problem in the configuration, so the error carries
// that exit class.
func missingKey(profile, name string, keys []string) error {
	fact := fmt.Sprintf("key %q not found in profile %q", name, profile)
	if guess := config.ClosestName(name, keys); guess != "" {
		return apperr.New(apperr.Config, fact).WithHint(apperr.Hint{Text: fmt.Sprintf("did you mean %q?", guess)})
	}
	if len(keys) > 0 && len(keys) <= maxListedKeys {
		return apperr.New(apperr.Config, fact).WithHint(apperr.Hint{Text: "available: " + strings.Join(keys, ", ")})
	}
	return apperr.New(apperr.Config, fact)
}

// subset keeps the entries of m whose key is in keep, nil when none is, so an
// omitted part of a machine payload stays omitted.
func subset[V any](m map[string]V, keep map[string]bool) map[string]V {
	var out map[string]V
	for k, v := range m {
		if keep[k] {
			if out == nil {
				out = make(map[string]V, len(m))
			}
			out[k] = v
		}
	}
	return out
}
