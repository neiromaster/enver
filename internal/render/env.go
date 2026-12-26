package render

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"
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
	// Undecryptable maps a key to why its ciphertext stayed unread; nil unless
	// no key source resolved.
	Undecryptable map[string]string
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
// wraps the escaped text, never the other way round.
func Env(w io.Writer, l EnvListing, opts EnvOptions) error {
	var dim, bold lipgloss.Style
	if opts.Color {
		dim, bold = dimStyle, boldStyle
	}
	if _, err := fmt.Fprintln(w, dim.Render("# profile: "+Text(strings.Join(l.Chain, " → ")))); err != nil {
		return err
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
			v = config.MaskValue(v, config.ShouldMask(v, marked, encrypted))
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
}

// EnvJSON writes the resolved env as JSON, always unmasked: JSON is a machine
// contract (export, piping to tools), so masking would corrupt the values a
// consumer reads back. Provenance rides along per key, as do the unset
// tombstones — omitted entirely when there are none, so profiles without unsets
// keep their previous shape. A key whose ciphertext stayed unread is reported
// instead of rendered: handing out ciphertext where a value belongs is the trap
// the report exists to avoid.
func EnvJSON(w io.Writer, l EnvListing, opts EnvOptions) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(showJSON{
		Profile:       l.Profile,
		Chain:         l.Chain,
		Env:           readableOnly(l.Env, l.Undecryptable),
		Sources:       relabelSources(opts.File, l.Sources),
		Unsets:        relabelSources(opts.File, l.Unsets),
		Undecryptable: l.Undecryptable,
	})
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
