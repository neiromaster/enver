package render

import (
	"encoding/json"
	"fmt"
	"io"

	"charm.land/lipgloss/v2"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/envname"
)

// diffValue is what a diff shows in place of one key's value: the reason when
// the ciphertext stayed unread — as a listing shows it — and, unless unmasked,
// the same mask the listing prints. The comparison itself is on the values,
// never on what this returns: two secrets can mask to the same text and still
// differ.
func diffValue(l EnvListing, k string, unmasked bool) string {
	if reason, ok := l.Undecryptable[k]; ok {
		return "(cannot decrypt: " + reason + ")"
	}
	v := l.Env[k]
	if !unmasked {
		v = config.MaskValue(v, config.ShouldMask(v, l.Marked[k], l.Encrypted[k]))
	}
	return v
}

// Diff writes the differences between two resolved compositions as text:
// one block per key in sorted order, `-K=V` for a value the first composition
// has and `+K=V` for the second's. A key only one side sets shows that one
// line, a key both set to different values shows both, and a key they agree
// on prints nothing, so identical compositions print nothing at all. Values
// mask as in a listing unless opts.Unmasked is set, and every key and value is
// shown with its control and format characters escaped.
func Diff(w io.Writer, a, b EnvListing, opts EnvOptions) error {
	var bold lipgloss.Style
	if opts.Color {
		bold = boldStyle
	}
	for _, k := range envname.SortedUnion(a.Env, b.Env) {
		va, inA := a.Env[k]
		vb, inB := b.Env[k]
		if inA && inB && va == vb {
			continue
		}
		if inA {
			if _, err := fmt.Fprintln(w, "-"+bold.Render(Text(k))+"="+Text(diffValue(a, k, opts.Unmasked))); err != nil {
				return err
			}
		}
		if inB {
			if _, err := fmt.Fprintln(w, "+"+bold.Render(Text(k))+"="+Text(diffValue(b, k, opts.Unmasked))); err != nil {
				return err
			}
		}
	}
	return nil
}

// diffPair is the two sides of a key a diff reports changed.
type diffPair struct {
	A string `json:"a"`
	B string `json:"b"`
}

// diffJSON is the machine-readable shape of a diff: the two labels, the keys
// only one side sets, and the keys both sides set to different values with
// each side's value. The three difference maps are omitted when empty, so
// identical compositions carry their labels alone.
type diffJSON struct {
	A       string              `json:"a"`
	B       string              `json:"b"`
	OnlyInA map[string]string   `json:"only_in_a,omitempty"`
	OnlyInB map[string]string   `json:"only_in_b,omitempty"`
	Changed map[string]diffPair `json:"changed,omitempty"`
}

// DiffJSON writes the differences between two resolved compositions as JSON,
// with the values masked the way the text diff masks them unless
// opts.Unmasked is set.
func DiffJSON(w io.Writer, a, b EnvListing, opts EnvOptions) error {
	payload := diffJSON{A: a.Profile, B: b.Profile}
	for _, k := range envname.SortedUnion(a.Env, b.Env) {
		va, inA := a.Env[k]
		vb, inB := b.Env[k]
		switch {
		case inA && inB && va == vb:
			continue
		case inA && inB:
			if payload.Changed == nil {
				payload.Changed = make(map[string]diffPair)
			}
			payload.Changed[k] = diffPair{A: diffValue(a, k, opts.Unmasked), B: diffValue(b, k, opts.Unmasked)}
		case inA:
			if payload.OnlyInA == nil {
				payload.OnlyInA = make(map[string]string)
			}
			payload.OnlyInA[k] = diffValue(a, k, opts.Unmasked)
		default:
			if payload.OnlyInB == nil {
				payload.OnlyInB = make(map[string]string)
			}
			payload.OnlyInB[k] = diffValue(b, k, opts.Unmasked)
		}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}
