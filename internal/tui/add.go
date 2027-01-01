package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
)

// AddSession is one add run: the profile as the file holds it — or an empty
// copy for a new name — the stack it sits in, and what the command around the
// screen decided.
type AddSession struct {
	// WS is the workspace scoped to the file the save writes.
	WS     *workspace.Workspace
	View   config.StackView
	Opened profiles.Opened
	// Extends are the profiles the extends picker offers, and Pick says whether
	// the picker opens at all — it does whenever any profile is on offer.
	Extends []ui.Option
	Pick    bool
	// Remote names the remote whose content the copy patches, "" for a plain
	// profile. A bootstrap bases its backdrop on the remote content itself; a
	// plain profile bases it on the picked chain.
	Remote string
	// DefaultName is the profile the target file names as the default, "" when
	// it names none. The closing question names the default it would replace.
	DefaultName string
}

// AddResult reports what the collector did: Written is false when the user
// backed out before the save, and SetDefault whether the profile became the
// default.
type AddResult struct {
	Written    bool
	SetDefault bool
}

// Add runs the profile collector: it asks for the extends, shows the inherited
// backdrop over the collecting card, and writes what was typed into the
// profile as a working copy opened from the file. The write merges: the keys,
// comments and fences the file already holds stay, the picked extends replaces
// the old chain, and a typed key becomes the profile's own entry with the mark
// it carries or the one already in effect for it. A session that leaves the
// profile as the file holds it writes nothing.
func Add(sess AddSession) (AddResult, error) {
	ws := sess.WS
	st := stageFor(ws, sess.View)
	opened := sess.Opened
	name := string(opened.Draft.Name)

	base := cloneDraft(opened.Draft)
	if sess.Pick {
		seed := draftExtends(base)
		picked, confirmed, err := ui.MultiSelectOrdered("Extends", seedOptions(seed, sess.Extends), seed)
		if err != nil || !confirmed {
			return AddResult{}, nil
		}
		if err := applyAddExtends(st, name, &base, &opened.Context, picked); err != nil {
			return AddResult{}, err
		}
	}

	var parentEnv map[string]string
	var parentMarked map[string]bool
	var warns []string
	if sess.Remote != "" {
		parentEnv, parentMarked, warns = RemoteBackdrop(ws, sess.View, name)
	} else {
		parentEnv, parentMarked, warns = parentEnvFor(st, name, draftExtends(base))
	}
	for _, w := range warns {
		fmt.Println("  " + w)
	}

	var entries []ui.EnvEntry
	draft := base
	lifted := map[string]bool{}
	for {
		entry, err := ui.EnvCardCollecting(ui.EnvEntry{}, buildSummary(entries, parentEnv, parentMarked, draftMarks(draft, entries)))
		if err != nil {
			return AddResult{}, nil
		}
		entry.Key = strings.TrimSpace(entry.Key)
		if entry.Key == "" {
			break
		}
		entries = upsertEntry(entries, entry)
		next, notes, err := addDraft(base, &opened.Context, opened.Draft, entries)
		if err != nil {
			return AddResult{}, err
		}
		printLifted(notes, lifted)
		draft = next
	}
	if err := draft.Validate(&opened.Context); err != nil {
		return AddResult{}, err
	}
	if err := ciphertextClobberError(ws, opened.Path, name, entries); err != nil {
		return AddResult{}, err
	}

	setDefault, err := confirmAddDefault(sess.DefaultName, name)
	if err != nil {
		return AddResult{}, nil
	}
	if _, err := profiles.Save(ws, name, profiles.Options{Version: opened.Version}, draft); err != nil {
		return AddResult{}, err
	}
	if err := saveDefault(ws, name, setDefault, false); err != nil {
		return AddResult{}, err
	}
	return AddResult{Written: true, SetDefault: setDefault}, nil
}

// confirmAddDefault asks whether the collected profile becomes the default,
// naming the default the file holds when it holds one.
func confirmAddDefault(current, name string) (bool, error) {
	if current == "" {
		return ui.Confirm(fmt.Sprintf("Set %q as the default profile?", name), true)
	}
	return ui.Confirm(fmt.Sprintf("Set %q as the default? (current: %s)", name, current), false)
}

// draftExtends lists the working copy's parents in the form the extends
// helpers take; nil when it has none.
func draftExtends(d change.Draft) config.Extends {
	if len(d.Extends) == 0 {
		return nil
	}
	out := make(config.Extends, len(d.Extends))
	for i, p := range d.Extends {
		out[i] = string(p)
	}
	return out
}

// profileNames converts picked parents to the core's type.
func profileNames(picked []string) []model.ProfileName {
	out := make([]model.ProfileName, len(picked))
	for i, p := range picked {
		out[i] = model.ProfileName(p)
	}
	return out
}

// applyAddExtends settles the picked parents on the working copy, rejecting a
// chain that would cycle before anything changes. An empty pick clears the
// chain: the picker is the one place the parents of an add are decided.
func applyAddExtends(st stage, name string, d *change.Draft, ctx *change.Context, picked []string) error {
	if err := extendsCycleError(st, name, picked); err != nil {
		return err
	}
	notes, err := d.Apply(ctx, change.SetExtends{Parents: profileNames(picked)})
	if err != nil {
		return err
	}
	printNotes(notes)
	return nil
}

// addDraft is the working copy the collector writes: base — the profile as the
// file holds it, the extends settled — with one operation per collected entry
// applied on top. before is the profile as it was opened: it tells the
// profile's own key from a new one.
func addDraft(base change.Draft, ctx *change.Context, before change.Draft, entries []ui.EnvEntry) (change.Draft, []change.Note, error) {
	changes := make([]change.Change, 0, len(entries))
	for _, e := range entries {
		changes = append(changes, addEntryChanges(before, e)...)
	}
	d := cloneDraft(base)
	notes, err := d.Apply(ctx, changes...)
	if err != nil {
		return change.Draft{}, nil, err
	}
	return d, notes, nil
}

// addEntryChanges is what one collected entry asks of the working copy: the
// profile's own entry for the key, holding the typed value plain — the
// collector never seals, it writes what was typed — with the mark the entry
// carries when it carries one, and the comment it was given. A key the profile
// does not define yet takes no comment from the copy below: the entry is all
// the profile said about it, so an empty comment clears an inherited one.
func addEntryChanges(before change.Draft, e ui.EnvEntry) []change.Change {
	key, typed := envname.SplitMarked(e.Key)
	var marked *bool
	if typed || e.Secret {
		on := true
		marked = &on
	}
	plain := false
	ops := []change.Change{change.SetVar{
		Key:     key,
		Value:   e.Value,
		Comment: e.Comment,
		Marked:  marked,
		Sealed:  &plain,
	}}
	if e.Comment == "" && !before.Env.Has(key) {
		ops = append(ops, change.ClearComment{Key: key})
	}
	return ops
}

// draftMarks answers the secret marks the working copy holds for the collected
// keys, so the summary masks what the save it previews will write.
func draftMarks(d change.Draft, entries []ui.EnvEntry) map[string]bool {
	marks := make(map[string]bool, len(entries))
	for _, e := range entries {
		key, _ := envname.SplitMarked(e.Key)
		if v, ok := d.Env.Get(key); ok {
			marks[key] = v.Marked
		}
	}
	return marks
}

// printLifted says once per key what the working copy did beyond what was
// asked: the collector rebuilds its copy on every entry, so the same lift is
// reported again and again, and the note belongs to the profile.
func printLifted(notes []change.Note, printed map[string]bool) {
	var fresh []change.Note
	for _, n := range notes {
		if printed[n.Key] {
			continue
		}
		printed[n.Key] = true
		fresh = append(fresh, n)
	}
	printNotes(fresh)
}

// parentEnvFor resolves the picked extends chain as the inherited backdrop for
// the collecting summary: the target copy stands with the picked parents and
// neither env nor unsets of its own, so its own keys never read as inherited
// and a declared unset cannot hide a parent key from the summary. The copies of
// the profile below the target still contribute, since the copy overrides them
// as it overrides its parents. The marks come from the same resolution as the
// values, so the summary masks what a reader would mask. When the chain does
// not resolve, each parent's subtree resolves on its own — one broken ancestor
// must not blank every healthy parent — and the healthy ones still merge in
// pick order, a later parent's mark travelling with its value, while the broken
// ones come back as warnings for the caller to print.
func parentEnvFor(st stage, self string, extends config.Extends) (map[string]string, map[string]bool, []string) {
	if len(extends) == 0 {
		return map[string]string{}, nil, nil
	}
	if r, err := st.resolveAs(self, config.Profile{Extends: extends}); err == nil {
		return r.Env, r.Marked, nil
	}
	backdrop := map[string]string{}
	var marked map[string]bool
	var warns []string
	for _, parent := range extends {
		br, berr := st.resolveAs(self, config.Profile{Extends: config.Extends{parent}})
		if berr != nil {
			warns = append(warns, fmt.Sprintf("note: parent %q is unresolvable (%v) — its inherited keys are hidden", parent, berr))
			continue
		}
		for k, v := range br.Env {
			backdrop[k] = v
			if br.Marked[k] {
				if marked == nil {
					marked = map[string]bool{}
				}
				marked[k] = true
			} else {
				delete(marked, k)
			}
		}
	}
	return backdrop, marked, warns
}

// buildSummary builds the display summary for the collecting env-card: own entries
// (marked Override when they shadow an inherited key) in insertion order, then the
// inherited keys not defined as own (sorted). Values are masked via config.MaskValue
// under the mark in play for the key — the typed one for an own entry, else the
// one the save keeps (writeMarks) or, for an inherited row, the parent's — so the
// summary hides what the finished profile would hide. An own row's untyped half
// comes from writeMarks, the answer the save itself writes: the profile's stored
// mark for a key it already holds, the picked chain's for a new one.
// Reading it from the write rather than re-deriving it is what keeps the preview
// from disagreeing with the file, in either direction. entries is not mutated.
func buildSummary(entries []ui.EnvEntry, parentEnv map[string]string, parentMarked, writeMarks map[string]bool) []ui.SummaryEntry {
	out := make([]ui.SummaryEntry, 0, len(entries)+len(parentEnv))
	own := make(map[string]bool, len(entries))
	for _, e := range entries {
		own[e.Key] = true
		kind := ui.EntryAdded
		if _, ok := parentEnv[e.Key]; ok {
			kind = ui.EntryOverride
		}
		marked := e.Secret || writeMarks[e.Key]
		out = append(out, ui.SummaryEntry{
			Key:   envname.JoinMarked(e.Key, marked),
			Value: config.MaskValue(e.Value, config.ShouldMask(e.Value, marked, crypto.IsEncrypted(e.Value))),
			Kind:  kind,
		})
	}
	inherited := make([]string, 0, len(parentEnv))
	for k := range parentEnv {
		if !own[k] {
			inherited = append(inherited, k)
		}
	}
	slices.Sort(inherited)
	for _, k := range inherited {
		out = append(out, ui.SummaryEntry{
			Key:   envname.JoinMarked(k, parentMarked[k]),
			Value: config.MaskValue(parentEnv[k], config.ShouldMask(parentEnv[k], parentMarked[k], crypto.IsEncrypted(parentEnv[k]))),
			Kind:  ui.EntryInherited,
		})
	}
	return out
}

// ciphertextClobberError refuses an add that would write a typed value over one
// only a key can read: without a key the file cannot reproduce that secret, so
// the typed value would destroy it. With a key available the overwrite proceeds —
// the user typed the value on purpose. It reads the file as it stands at the
// gate, not as the command found it, since the collection can run for minutes.
func ciphertextClobberError(ws *workspace.Workspace, path, name string, entries []ui.EnvEntry) error {
	if app.KeyAvailable(ws.Opts) {
		return nil
	}
	prof, _, ok, err := config.ReadTargetProfile(path, name, ws.File != "")
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	var keys []string
	for _, e := range entries {
		key, _ := envname.SplitMarked(e.Key)
		if v, exists := envname.Get(prof.Env, key); exists && crypto.IsEncrypted(v) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	// The refusal states the fact alone: a key holder brings the key the way a
	// missing key is brought, so the next step is the one of a missing key.
	return apperr.New(apperr.Key, fmt.Sprintf("refusing to overwrite the encrypted value of %s: no key is available", strings.Join(keys, ", "))).
		WithHint(apperr.Hint{Text: app.NoKeyHint})
}

// upsertEntry appends entry, or replaces the existing entry with the same key.
func upsertEntry(entries []ui.EnvEntry, e ui.EnvEntry) []ui.EnvEntry {
	for i := range entries {
		if entries[i].Key == e.Key {
			entries[i] = e
			return entries
		}
	}
	return append(entries, e)
}
