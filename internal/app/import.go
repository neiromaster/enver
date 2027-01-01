package app

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/dotenv"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/resolve"
)

// ImportOptions carries the import knobs the CLI layer binds flags to.
// Confirm gates destructive --replace removals; Resolve computes the
// post-write effective resolution for fence reporting (nil disables it,
// tests). View is the stack the target file sits in — the only place a secret
// mark inherited from another layer can come from: an empty view leaves
// Profile.Marked nil, so the writer keeps its own in-file fallback. Target is
// the kind of the target file's layer in that stack. RemoteBase is the record whose
// content provides the profile in the merged view: the import then patches
// that content, every unwritten key keeps flowing from it, and the summary says
// so. Empty for a profile the target owns outright.
type ImportOptions struct {
	Replace    bool
	Force      bool
	Confirm    func(msg string, def bool) (bool, error)
	Resolve    func(profile string) (config.Resolved, error)
	View       config.StackView
	Target     resolve.LayerKind
	RemoteBase string
	// FileLabel names the written file in the summary, as the CLI spells it;
	// empty leaves the file out.
	FileLabel string
	// Command spells the enver commands the summary suggests, with the flags
	// of the session, which only the shell knows; nil spells them with no
	// flags.
	Command func(verb string, args ...string) string
	// Plan is asked, before anything is written, with the changes the import
	// is about to make. Its error refuses the import; the names it returns are
	// the fences the changes lifted. The shell hands it the plan of the change
	// set: that package is built on this one, so this package cannot import
	// it. nil means nobody can answer, and a lifted fence is not noted.
	Plan func(changes []change.Change) ([]string, error)
}

// command is the builder the shell passed, or the one that spells a command
// bare.
func (o ImportOptions) command(verb string, args ...string) string {
	if o.Command != nil {
		return o.Command(verb, args...)
	}
	return strings.Join(append([]string{"enver", verb}, args...), " ")
}

// ImportEnv parses .env data from r into profile name at target. Imported
// keys override existing same-named keys (merge); Replace wipes the profile's
// own env and unset list first, so an imported key the old profile fenced
// survives the import. The extends value is preserved unless extendsFlag is
// non-empty, in which case it is set; parents and cycles are validated by the
// caller against the merged view. It returns a summary of the import.
func ImportEnv(r io.Reader, target, name, extendsFlag string, opts ImportOptions) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	entries, skips, err := dotenv.Parse(data)
	if err != nil {
		return "", err
	}
	imported := make(map[string]string, len(entries))
	comments := map[string]string{}
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		imported[e.Key] = e.Value
		keys = append(keys, e.Key)
		if e.Comment != "" {
			comments[e.Key] = e.Comment
		}
	}

	existing, err := config.LoadTarget(target, opts.Target == resolve.File)
	if err != nil {
		return "", err
	}
	existingProf, exists := existing.Profiles[name]

	extendsToWrite := config.Extends(nil)
	if extendsFlag != "" {
		extendsToWrite = SplitExtends(extendsFlag)
	} else if exists {
		extendsToWrite = existingProf.Extends
	}

	if len(imported) == 0 && len(extendsToWrite) == 0 {
		if len(skips) > 0 {
			return "", fmt.Errorf("no variables to import: skipped %d %s: %s", len(skips), skipNoun(len(skips)), strings.Join(skippedLineParts(skips), ", "))
		}
		return "", fmt.Errorf("no variables to import")
	}

	oldEnv := map[string]string{}
	oldExtends := config.Extends(nil)
	if exists {
		oldEnv = existingProf.Env
		oldExtends = existingProf.Extends
	}
	d := computeImportDiff(oldEnv, imported)

	// Unset stays nil: a --replace clears the unset list like the profile's own
	// env, because WriteProfile writes the field wholesale, while UpsertProfile
	// never clears it.
	marked := WriteMarks(WriteQuery{
		View:         opts.View,
		Target:       opts.Target,
		Copy:         existingProf,
		Name:         name,
		Extends:      extendsToWrite,
		ClearsFences: opts.Replace,
		Keys:         keys,
	})
	if existing.Sealed {
		for k := range imported {
			if old, ok := envname.Get(existingProf.Env, k); ok && crypto.IsEncrypted(old) {
				return "", fmt.Errorf("cannot import over encrypted key %s in a sealed snapshot; decrypt it first", k)
			}
		}
	}
	written := config.Profile{Extends: extendsToWrite, Unset: nil, Env: imported, Comments: comments, Marked: marked}

	var lifted []string
	if opts.Plan != nil {
		changes := importChanges(keys, imported, comments, extendsToWrite, oldExtends, existingProf.Unset, opts.Replace && exists)
		var err error
		if lifted, err = opts.Plan(changes); err != nil {
			return "", err
		}
	}

	var mode string
	if exists && opts.Replace {
		d.removed = removedKeys(oldEnv, imported)
		oldUnset := existingProf.Unset
		if !opts.Force && (len(d.removed) > 0 || len(oldUnset) > 0) {
			ok, cerr := opts.Confirm(replaceConfirmMsg(name, d.removed, oldUnset), false)
			if cerr != nil {
				return "", fmt.Errorf("--replace would remove %d key(s) and clear %d unset entries from %q; rerun with --force", len(d.removed), len(oldUnset), name)
			}
			if !ok {
				return "", nil
			}
		}
		if err := config.WriteProfile(target, name, written, false, false); err != nil {
			return "", err
		}
		mode = "replaced"
	} else {
		if err := config.UpsertProfile(target, name, written, false, false); err != nil {
			return "", err
		}
		mode = "created"
		if exists {
			mode = "merge"
		}
	}
	summary := formatImportSummary(name, opts.FileLabel, len(imported), mode, d, extendsToWrite, oldExtends, fencedImportedKeys(opts.Resolve, name, imported), opts.RemoteBase, opts.command)
	if mode == "merge" {
		summary += liftedUnsetNote(lifted)
	}
	return summary + skippedLineNote(skips), nil
}

// importChanges is what the import does to the profile, as the rules of the
// change set take it: the parents when they change, then the fences a
// --replace drops, then a variable per imported key in the order of the file
// it came from.
func importChanges(keys []string, imported, comments map[string]string, extendsToWrite, oldExtends config.Extends, unset []string, replace bool) []change.Change {
	var changes []change.Change
	if !slices.Equal(extendsToWrite, oldExtends) {
		parents := make([]model.ProfileName, len(extendsToWrite))
		for i, p := range extendsToWrite {
			parents[i] = model.ProfileName(p)
		}
		changes = append(changes, change.SetExtends{Parents: parents})
	}
	if replace {
		for _, u := range unset {
			changes = append(changes, change.Unfence{Key: u})
		}
	}
	for _, k := range keys {
		changes = append(changes, change.SetVar{Key: k, Value: imported[k], Comment: comments[k]})
	}
	return changes
}

// liftedUnsetNote names the fences the import lifted, in the order the plan
// listed them: the write drops an unset of a key it now sets, since one copy
// may not both set and unset a key.
func liftedUnsetNote(lifted []string) string {
	var b strings.Builder
	for _, u := range lifted {
		fmt.Fprintf(&b, "  unset %s lifted: a profile cannot both set and unset a key\n", u)
	}
	return b.String()
}

// SplitExtends parses a comma-separated --extends value, dropping empties.
func SplitExtends(raw string) config.Extends {
	var out config.Extends
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type diffEntry struct{ key, val string }

type importDiff struct{ added, overridden, removed []diffEntry }

// computeImportDiff classifies imported keys against the profile's existing env
// as added (absent) or overridden (present, different). Unchanged keys are
// omitted. Returned slices are sorted by key for stable output.
func computeImportDiff(oldEnv, imported map[string]string) importDiff {
	var d importDiff
	keys := make([]string, 0, len(imported))
	for k := range imported {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := imported[k]
		old, ok := oldEnv[k]
		if !ok {
			d.added = append(d.added, diffEntry{k, v})
		} else if old != v {
			d.overridden = append(d.overridden, diffEntry{k, v})
		}
	}
	return d
}

// removedKeys returns existing keys absent from imported, sorted by key, for the
// --replace path.
func removedKeys(oldEnv, imported map[string]string) []diffEntry {
	keys := make([]string, 0, len(oldEnv))
	for k := range oldEnv {
		if _, ok := imported[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	out := make([]diffEntry, 0, len(keys))
	for _, k := range keys {
		out = append(out, diffEntry{k, oldEnv[k]})
	}
	return out
}

// fencedImportedKeys reports which of the imported keys the effective
// resolution strips: written to the file, but hidden by an unset in a higher
// copy of the profile — dead on arrival at every consumption point. The
// write lifts the copy's own unset of a key it sets, and a parent's unset does
// not hide a value the profile sets itself, so only a higher copy can drop an
// imported key from the resolved env. A nil resolve (tests) or an
// unresolvable profile (validate reports it) disables the reporting. Matching
// follows envname.Equal, as resolution does.
func fencedImportedKeys(resolve func(string) (config.Resolved, error), name string, imported map[string]string) map[string]bool {
	if resolve == nil {
		return nil
	}
	r, err := resolve(name)
	if err != nil {
		return nil
	}
	var out map[string]bool
	for k := range imported {
		if !envname.Has(r.Env, k) {
			if out == nil {
				out = map[string]bool{}
			}
			out[k] = true
		}
	}
	return out
}

// replaceConfirmMsg builds the --replace confirmation prompt: the keys to
// remove (capped to the first five) and the unset entries the wipe clears —
// fenced keys come back, so the fence is part of what is destroyed.
func replaceConfirmMsg(name string, removed []diffEntry, unset []string) string {
	var b strings.Builder
	if len(removed) > 0 {
		keys := make([]string, len(removed))
		for i, e := range removed {
			keys[i] = e.key
		}
		shown := keys
		tail := ""
		if len(keys) > 5 {
			shown = keys[:5]
			tail = fmt.Sprintf(", ... and %d more", len(keys)-5)
		}
		noun := "keys"
		if len(keys) == 1 {
			noun = "key"
		}
		fmt.Fprintf(&b, "remove %d %s from %q: %s%s", len(keys), noun, name, strings.Join(shown, ", "), tail)
	}
	if len(unset) > 0 {
		if b.Len() > 0 {
			b.WriteString(" and ")
		}
		shown := unset
		tail := ""
		if len(unset) > 5 {
			shown = unset[:5]
			tail = fmt.Sprintf(", ... and %d more", len(unset)-5)
		}
		fmt.Fprintf(&b, "clear the unset list of %q: %s%s (fenced keys come back)", name, strings.Join(shown, ", "), tail)
	}
	return "Replace will " + b.String() + ". Continue?"
}

func extLabel(e config.Extends) string {
	if len(e) == 0 {
		return "(none)"
	}
	return strings.Join(e, ", ")
}

// formatImportSummary renders the import result: a header line, then per-key diff
// lines (added +, overridden ~, removed -) echoing the values verbatim, and an
// extends line when the value changed. The data came from the user's own .env,
// so masking would hide exactly what the diff is meant to confirm. A profile
// remote content provides is patched, and the line under the import says so:
// the diff alone reads as a whole new profile.
func formatImportSummary(name, file string, n int, mode string, d importDiff, extendsToWrite, oldExtends config.Extends, fenced map[string]bool, patchRemote string, command func(verb string, args ...string) string) string {
	var b strings.Builder
	vars := "1 var"
	if n != 1 {
		vars = fmt.Sprintf("%d vars", n)
	}
	where := ""
	if file != "" {
		where = " in " + file
	}
	fmt.Fprintf(&b, "\n✓ imported %s into %q%s — %s\n", vars, name, where, mode)
	if patchRemote != "" {
		fmt.Fprintf(&b, "→ patches remote %q: its content stays the base, these keys override it\n", patchRemote)
	}
	for _, e := range d.added {
		if fenced[e.key] {
			fmt.Fprintf(&b, "  ! %s = %s — fenced by unset; never reaches the resolved env\n", e.key, e.val)
			continue
		}
		fmt.Fprintf(&b, "  + %s = %s\n", e.key, e.val)
	}
	for _, e := range d.overridden {
		if fenced[e.key] {
			fmt.Fprintf(&b, "  ! %s = %s — fenced by unset; never reaches the resolved env\n", e.key, e.val)
			continue
		}
		fmt.Fprintf(&b, "  ~ %s = %s\n", e.key, e.val)
	}
	for _, e := range d.removed {
		fmt.Fprintf(&b, "  - %s = %s\n", e.key, e.val)
	}
	if !slices.Equal(extendsToWrite, oldExtends) {
		fmt.Fprintf(&b, "  extends: %s → %s\n", extLabel(oldExtends), extLabel(extendsToWrite))
	}
	fmt.Fprintf(&b, "Imported values are stored in plaintext: mark the keys to protect with ~ (%s Secrets menu, or `~KEY` in the config file), or seal the whole profile with %s.\n", command("edit", name), command("encrypt", name, "--all"))
	return b.String()
}

// skippedLineNote renders the skipped-line appendix for the import summary,
// listing at most 3 lines before folding the rest into a count.
func skippedLineNote(skips []dotenv.Skip) string {
	if len(skips) == 0 {
		return ""
	}
	return fmt.Sprintf("\nskipped %d %s: %s\n", len(skips), skipNoun(len(skips)), strings.Join(skippedLineParts(skips), ", "))
}

// skippedLineParts describes the skipped lines, at most 3 before folding the
// rest into a count.
func skippedLineParts(skips []dotenv.Skip) []string {
	var parts []string
	for i, s := range skips {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("… %d more", len(skips)-3))
			break
		}
		parts = append(parts, fmt.Sprintf("line %d (%s)", s.Line, s.Reason))
	}
	return parts
}

func skipNoun(n int) string {
	if n == 1 {
		return "line"
	}
	return "lines"
}
