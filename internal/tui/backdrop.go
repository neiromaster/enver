package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/workspace"
)

// DegradedValuePrefix opens the note that stands in for a value the resolver
// could not read. The note is display syntax, not a value: anything carrying a
// row into an editor asks IsDegradedValue first, so confirming that card can
// never write the note into a file.
const DegradedValuePrefix = "(cannot decrypt: "

// DegradedValue renders the note for an unreadable value.
func DegradedValue(reason string) string {
	return DegradedValuePrefix + reason + ")"
}

// IsDegradedValue reports whether v is a degraded note rather than a value.
func IsDegradedValue(v string) bool {
	return strings.HasPrefix(v, DegradedValuePrefix) && strings.HasSuffix(v, ")")
}

// RemoteBackdrop resolves the remote-provided name into the effective base a
// saved copy overrides: the full view while the copy does not exist yet — the
// copy lands in the top user layer — and the view under it once it does, so the
// remote keeps showing through the copy. The resolution composes the remote
// profile under any user copies of its parents.
// Resolution rides the display seam the show command uses: an undecryptable
// remote value degrades to a per-key note instead of failing, which is the only
// honest answer for ciphertext its author may have written under another key.
// The degraded keys come back with the note in place of their value (a marked
// value would mask the note, so the mark is dropped for display only) and one
// warning per key. A resolution failure is a note too: the collector still
// opens, just without a base, rather than refusing a patch the writer accepts.
func RemoteBackdrop(ws *workspace.Workspace, view config.StackView, name string) (map[string]string, map[string]bool, []string) {
	if _, ok := config.RemoteName(view.Layer(name)); !ok {
		return map[string]string{}, nil, nil
	}
	opts := ws.Opts
	opts.TolerateMissingKey = true
	opts.TolerateRemoteWrongKey = true
	r, err := app.ResolveView(view, []string{name}, opts)
	if err != nil {
		return map[string]string{}, nil, []string{fmt.Sprintf("note: remote base for %q is unresolvable (%v) — its inherited keys are hidden", name, err)}
	}
	env := maps.Clone(r.Env)
	marked := maps.Clone(r.Marked)
	var warns []string
	for _, k := range slices.Sorted(maps.Keys(r.Undecryptable)) {
		reason := r.Undecryptable[k]
		env[k] = DegradedValue(reason)
		delete(marked, k)
		warns = append(warns, fmt.Sprintf("note: %s cannot be decrypted from the remote (%s); its value stays hidden unless you override it", k, reason))
	}
	return env, marked, warns
}
