// Package tui holds the interactive screens of enver and the working copy of a
// profile they edit. The rules of editing come from the core, the write from
// the profile package, and what is left here is the screen: the menu, its
// pickers, the card and the notes the user reads.
package tui

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/ui"
	"github.com/neiromaster/enver/internal/workspace"
)

const (
	actionAdd           = "action:add"
	actionExtends       = "action:extends"
	actionDefault       = "action:default"
	actionSecrets       = "action:secrets"
	actionEncryptNow    = "action:encrypt-now"
	actionDeleteVar     = "action:delete-var"
	actionDeleteProfile = "action:delete-profile"
	actionManageUnsets  = "action:manage-unsets"
	actionDone          = "action:done"
	actionCancel        = "action:cancel"
)

// editState is the session of the editor: the working copy of the profile
// being edited and the rule its operations are judged by, plus the screen's
// own flags (a pending delete, the default toggle, the encrypt request after
// the save). Nothing is written until Done.
type editState struct {
	version config.Version
	name    string
	draft   change.Draft
	ctx     *change.Context

	isDefault     bool
	deleteProfile bool
	// encryptNow is the Secrets menu's request to run the encrypt step once after
	// a successful Done commit. It changes no entry, so it never reads as dirty.
	encryptNow bool

	// orig and origIsDefault snapshot the opened profile for unsaved-change
	// detection on the Done row. The snapshot shares nothing with the working
	// copy, so edits to one never reach the other.
	orig          change.Draft
	origIsDefault bool

	// bootstrap is true while the target holds no copy of the name yet: the save
	// is what creates it, so the session has nothing to delete and nothing of
	// its own to edit from.
	bootstrap bool

	// base is the remote content under the name — a bootstrap's whole base, or
	// the base an existing patch copy overrides; nil for a plain session. The
	// rows are display-only: nothing here is written.
	base *patchBase
}

// patchBase is the resolved remote content a session bases on — the remote
// itself under a bootstrap, or the base an existing patch copy overrides. The
// env is what the menu lists as inherited, with the secret marks its winning
// entries carry.
type patchBase struct {
	env    map[string]string
	marked map[string]bool
}

// Session is one edit run: the profile as it was opened for the screen, the
// stack it sits in, and what the command around the screen decided — the
// profiles the extends picker offers, the remote the copy patches, where a
// refusal goes and whether the profile may be removed.
type Session struct {
	// WS is the workspace scoped to the file the save writes.
	WS     *workspace.Workspace
	View   config.StackView
	Opened profiles.Opened
	// Extends are the profiles the extends picker offers beside the ones the
	// profile already extends.
	Extends []ui.Option
	// Remote names the remote whose content the copy patches, "" for a plain
	// profile. The session opens on the remote's content and prints the patch
	// line with the closing report.
	Remote string
	// Refuse shows a refusal the user met in the editor; the editor stays open.
	// nil writes the reason to the standard error, set off by empty lines.
	Refuse func(error)
	// Removable answers why the profile cannot be deleted, nil when it can; nil
	// function guards nothing.
	Removable func() error
}

// Result reports what the session did: whether it removed the profile, and
// whether its Secrets menu asked for the encrypt step after the save.
type Result struct {
	Removed    bool
	EncryptNow bool
}

// stateOf builds the session of a profile Open handed over: the working copy
// as the file holds it and a snapshot of it from before the first change.
func stateOf(opened profiles.Opened) editState {
	d := opened.Draft
	return editState{
		version:       opened.Version,
		name:          string(d.Name),
		draft:         d,
		ctx:           &opened.Context,
		isDefault:     opened.Default,
		orig:          cloneDraft(d),
		origIsDefault: opened.Default,
	}
}

func cloneDraft(d change.Draft) change.Draft {
	return change.Draft{
		Name:        d.Name,
		Description: d.Description,
		Extends:     slices.Clone(d.Extends),
		Unset:       slices.Clone(d.Unset),
		Env:         d.Env.Clone(),
	}
}

// menuErrorAction classifies a failed menu Select. A cancel — ErrCanceled,
// however wrapped — is a normal exit: with pending edits the caller asks
// before discarding (ask=true), otherwise the session just ends cleanly.
// Any other error is a real failure and propagates instead of exiting 0.
func menuErrorAction(err error, dirty bool) (exitErr error, ask bool) {
	if !errors.Is(err, ui.ErrCanceled) {
		return err, false
	}
	if !dirty {
		return nil, false
	}
	return nil, true
}

// cannotDecryptNote explains why an encrypted value's card stays shut: with no
// key the card could only show ciphertext, and submitting that text would
// overwrite the secret with it.
const cannotDecryptNote = "cannot decrypt: no key"

// editCardBlocked reports whether an entry's card must stay shut. What the copy
// holds decides, not the sealed flag: a resolved crypter can open a sealed
// value for the card, and a typed replacement of an inherited sealed row is
// sealed only when written, so only ciphertext with no key to open it blocks.
// A degraded note blocks too: it is display text standing in for a value nobody
// can read, and no key makes the note itself worth submitting.
func editCardBlocked(e ui.EnvEntry, crypter *valueCrypter) bool {
	return IsDegradedValue(e.Value) || (crypto.IsEncrypted(e.Value) && crypter == nil)
}

// cardEntry is the entry the card edits. The working copy holds a sealed value
// as the file holds it — ciphertext — so the plaintext the card shows is
// derived here, under the session's key, and the flag stays: a submitted card
// hands the plaintext back flagged, and the save seals it again.
func cardEntry(e ui.EnvEntry, crypter *valueCrypter) (ui.EnvEntry, error) {
	if !crypto.IsEncrypted(e.Value) || crypter == nil {
		return e, nil
	}
	plain, err := crypto.DecryptValue(e.Value, e.Key, crypter.Key)
	if err != nil {
		return ui.EnvEntry{}, fmt.Errorf("decrypt %s: %w", e.Key, err)
	}
	e.Value = plain
	return e, nil
}

// entries lists the working copy's own entries in the order the file holds
// them. The value is what the working copy keeps: plaintext while a key could
// open it, the ciphertext as the file holds it otherwise.
func (s editState) entries() []ui.EnvEntry {
	out := make([]ui.EnvEntry, 0, s.draft.Env.Len())
	for key, v := range s.draft.Env.All() {
		out = append(out, ui.EnvEntry{Restriction: v.Restriction, Key: key, Value: v.Value, Comment: v.Comment, Secret: v.Marked, Encrypted: v.Sealed})
	}
	return out
}

// extends is the working copy's parents as the screen lists them; nil when it
// has none, so a cleared list and an empty one read alike.
func (s editState) extends() config.Extends {
	if len(s.draft.Extends) == 0 {
		return nil
	}
	out := make(config.Extends, 0, len(s.draft.Extends))
	for _, p := range s.draft.Extends {
		out = append(out, string(p))
	}
	return out
}

// unset is the working copy's fence list, in the order the file would hold it.
func (s editState) unset() config.Unsets {
	if len(s.draft.Unset) == 0 {
		return nil
	}
	return slices.Clone(s.draft.Unset)
}

// find returns the working copy's entry for key, matched by envname.Equal: on
// Windows a case variant is the same variable, exactly as the loader sees it.
func (s *editState) find(key string) (ui.EnvEntry, bool) {
	for _, e := range s.entries() {
		if envname.Equal(e.Key, key) {
			return e, true
		}
	}
	return ui.EnvEntry{}, false
}

// upsert replaces the entry key denotes, by envname.Equal — a byte-exact match
// on Windows would leave both spellings of one variable in the working copy,
// and the save would then write a file the decoder rejects as a duplicate.
//
// The mark and the sealed flag are written as the entry carries them, and an
// empty comment clears the one the copy held: a card submitted with an empty
// comment field took the comment away, and the set operation cannot say so.
func (s *editState) upsert(e ui.EnvEntry) {
	e.Key = strings.TrimSpace(e.Key)
	ops := []change.Change{change.SetVar{Restriction: e.Restriction,
		Key:     e.Key,
		Value:   e.Value,
		Comment: e.Comment,
		Marked:  &e.Secret,
		Sealed:  &e.Encrypted,
	}}
	if e.Comment == "" {
		if cur, ok := s.find(e.Key); ok && cur.Comment != "" {
			ops = append(ops, change.ClearComment{Key: e.Key})
		}
	}
	notes, _ := s.draft.Apply(s.ctx, ops...)
	printNotes(notes)
}

// deleteKey drops the entry key denotes, by envname.Equal, so a case-variant
// rename or delete does not leave the old spelling behind to be written as a
// second entry of the same variable.
func (s *editState) deleteKey(key string) {
	if !s.draft.Env.Has(key) {
		return
	}
	_, _ = s.draft.Apply(s.ctx, change.DeleteVar{Key: key})
}

func (s editState) envMap() map[string]string {
	m := make(map[string]string, s.draft.Env.Len())
	for key, v := range s.draft.Env.All() {
		envname.Set(m, key, v.Value)
	}
	return m
}

// plaintextSecrets lists the keys that would be written sealed but now hold
// plaintext — the values a commit has to seal again to keep them secret at rest.
func (s editState) plaintextSecrets() []string {
	var keys []string
	for key, v := range s.draft.Env.All() {
		if v.Sealed && !crypto.IsEncrypted(v.Value) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (s editState) commentsMap() map[string]string {
	m := map[string]string{}
	for key, v := range s.draft.Env.All() {
		if v.Comment != "" {
			m[key] = v.Comment
		}
	}
	return m
}

// markMap is the working copy's secret-mark set, authoritative for every key it
// writes. It is non-nil even when empty: nil would tell the writer to fall back
// to the file, and the working copy has already decided.
func (s editState) markMap() map[string]bool {
	m := make(map[string]bool, s.draft.Env.Len())
	for key, v := range s.draft.Env.All() {
		if v.Marked {
			envname.Set(m, key, true)
		}
	}
	return m
}

// canCommit reports whether the working copy is a profile a load accepts: it
// holds something, and no key is both set and unset.
func (s editState) canCommit() error {
	return s.draft.Validate(s.ctx)
}

// dirty reports whether the working copy differs from the opened profile: an
// added, removed, or modified entry, a changed extends, a toggled default, or a
// pending profile deletion. Unset fences compare order-insensitively, since
// order inside one layer's list is semantically inert.
func (s editState) dirty() bool {
	if !sameDraft(s.draft, s.orig) || s.isDefault != s.origIsDefault || s.deleteProfile {
		return true
	}
	return false
}

// sameDraft reports whether two working copies say the same profile: parents in
// order, fences as a set, and every entry key by key.
func sameDraft(a, b change.Draft) bool {
	if !slices.Equal(a.Extends, b.Extends) || !nameSetsEqual(a.Unset, b.Unset) {
		return false
	}
	if a.Env.Len() != b.Env.Len() {
		return false
	}
	for key, v := range a.Env.All() {
		old, ok := b.Env.Get(key)
		if !ok || old != v || v.Restriction.Source != "" && !slices.Contains(b.Env.Keys(), key) {
			return false
		}
	}
	return true
}

// nameSetsEqual compares two name lists regardless of order.
func nameSetsEqual(a, b []string) bool {
	x := slices.Clone(a)
	y := slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// overrideKeySet returns the own keys that shadow a key a remote base or the
// extends chain (parents only) contributes, so menuOptions and deleteVarOptions
// can mark actual overrides. With a remote base, an own entry counts when it
// hits a base key or a chain key. Nothing overridden yields nil.
func overrideKeySet(st stage, s editState) map[string]bool {
	out := chainOverrideKeys(st, s)
	if s.base == nil {
		return out
	}
	for _, e := range s.entries() {
		if envname.Has(s.base.env, e.Key) {
			if out == nil {
				out = map[string]bool{}
			}
			out[e.Key] = true
		}
	}
	return out
}

// chainOverrideKeys is the stack half of overrideKeySet: the own keys that a
// parent or a copy of the profile below the target contributes. The parents
// resolve as a composition of their own, and the copies below count by the
// values they set, so no unset — the working copy's or a lower copy's — hides a
// contributor: who contributes a key says nothing about whether it is currently
// suppressed, so a shadowed key still appears here, unlike inheritedForState,
// which excludes own keys and honors unsets. A pending extends that would cycle
// yields nil.
func chainOverrideKeys(st stage, s editState) map[string]bool {
	probe := st.view.Probe(st.target, s.name, config.Profile{Extends: s.extends()})
	contributed := st.under(s.name).OwnKeys(s.name)
	if parents := probe.Parents(s.name); len(parents) > 0 {
		pr, err := probe.Resolve(parents)
		if err != nil {
			return nil
		}
		for k := range pr.Env {
			contributed = append(contributed, k)
		}
	}
	out := make(map[string]bool)
	for _, e := range s.entries() {
		if envname.MatchesAny(contributed, e.Key) {
			out[e.Key] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// overrideSeed builds the EnvEntry used to seed EnvCard when overriding an
// inherited variable: the inherited value (drawn from the menu's inherited set)
// plus its resolved comment, so the user sees what they are deviating from, and
// its secret mark and sealed flag, so deviating neither silently declassifies the
// variable nor writes its replacement in the clear. A degraded row seeds neither
// value nor flags — its note is not a value, and no mark belongs on one — so no
// caller can carry the note into the working copy.
func overrideSeed(inherited []ui.EnvEntry, comments map[string]string, key string) ui.EnvEntry {
	seed := ui.EnvEntry{Key: key}
	for _, e := range inherited {
		if e.Key == key {
			if !IsDegradedValue(e.Value) {
				seed.Restriction = e.Restriction
				seed.Value = e.Value
				seed.Secret = e.Secret
				seed.Encrypted = e.Encrypted
			}
			break
		}
	}
	if c, ok := comments[key]; ok {
		seed.Comment = c
	}
	return seed
}

func (s *editState) editInherited(seed ui.EnvEntry, confirm func(string, bool) (bool, error), card func(ui.EnvEntry) (ui.EnvEntry, error)) {
	if seed.Restriction.Source != "" {
		fresh, err := confirm("Start blank for a local override? No keeps the restricted template.", false)
		if err != nil {
			return
		}
		if fresh {
			seed.Value = ""
			seed.Restriction = model.Restriction{}
		}
	}
	edited, err := card(seed)
	edited.Restriction = seed.Restriction
	if err != nil || strings.TrimSpace(edited.Key) == "" {
		return
	}
	s.upsert(edited)
}

// degradedInherited reports whether the inherited row for key carries a note in
// place of a value.
func degradedInherited(inherited []ui.EnvEntry, key string) bool {
	for _, e := range inherited {
		if e.Key == key {
			return IsDegradedValue(e.Value)
		}
	}
	return false
}

// addEntry commits one collected Add entry into the working copy, carrying the
// secret mark the copy already holds for that key. An entry that arrives marked
// keeps its mark: the value card cannot express the mark, so a true here is an
// explicit decision (the Secrets menu's inherited pick) while a false carries no
// information. The working copy's mark map is authoritative at write time, so an
// unmarked Add would declassify the key rather than let the writer fall back to
// the file or an ancestor.
func (s *editState) addEntry(entry ui.EnvEntry, inherited []ui.EnvEntry) {
	if !entry.Secret {
		entry.Secret = s.carriedMark(entry.Key, inherited)
	}
	if !entry.Encrypted {
		entry.Encrypted = s.carriedEncryption(entry.Key)
	}
	s.upsert(entry)
}

// carriedEncryption reports whether the copy already holds key as an encrypted
// entry. A collected Add entry cannot express the encryption state, so replacing
// an encrypted value must not write the typed text to the file in the clear. Only
// the working copy is consulted, and it is enough: an inherited sealed row does
// carry the state, which overrideSeed puts on the seed the card edits.
func (s *editState) carriedEncryption(key string) bool {
	for _, e := range s.entries() {
		if envname.Equal(e.Key, key) {
			return e.Encrypted
		}
	}
	return false
}

// carriedMark is the mark already in play for key: the own entry's, which is the
// closer authority, or else the inherited variable's. Same precedence the write
// answers with, so adding a key never flips its mark.
func (s *editState) carriedMark(key string, inherited []ui.EnvEntry) bool {
	for _, e := range s.entries() {
		if envname.Equal(e.Key, key) {
			return e.Secret
		}
	}
	for _, e := range inherited {
		if envname.Equal(e.Key, key) {
			return e.Secret
		}
	}
	return false
}

// maskedLabel renders one variable row: the key spelled with the mark it
// carries, and the value masked exactly as the menu listing masks it, so no
// picker reveals a value another surface hides. The mask decision reads the
// value and the flags, never the name; the mark is display syntax only.
func maskedLabel(e ui.EnvEntry) string {
	return fmt.Sprintf("%s = %s", envname.JoinMarked(e.Key, e.Secret), config.MaskValue(e.Value, config.ShouldMask(e.Value, e.Secret, e.Encrypted)))
}

// rowKeys returns the row hotkeys and the help hint of a variable row: every
// row is edited, marked and fenced straight from the keyboard, and only an own
// row can be deleted. The labels follow the row's state, so a marked row offers
// to unmark and a fenced one to unfence.
func rowKeys(own, marked, fenced bool) ([]ui.Hotkey, string) {
	keys := []ui.Hotkey{{Key: "e", Label: "edit"}}
	parts := []string{"enter/e edit"}
	if own {
		keys = append(keys, ui.Hotkey{Key: "d", Label: "delete"})
		parts = append(parts, "d delete")
	}
	markLabel := "mark"
	if marked {
		markLabel = "unmark"
	}
	fenceLabel := "fence"
	if fenced {
		fenceLabel = "unfence"
	}
	keys = append(keys,
		ui.Hotkey{Key: "~", Label: markLabel},
		ui.Hotkey{Key: "u", Label: fenceLabel},
	)
	parts = append(parts, "~ "+markLabel, "u "+fenceLabel)
	return keys, strings.Join(parts, " · ")
}

func (s editState) menuOptions(inherited []ui.EnvEntry, overrideKeys map[string]bool) []ui.Option {
	var opts []ui.Option
	for _, e := range s.entries() {
		fenced := envname.MatchesAny(s.unset(), e.Key)
		keys, hint := rowKeys(true, e.Secret, fenced)
		opt := ui.Option{Value: e.Key, Label: maskedLabel(e), Hotkeys: keys, Hint: hint}
		// Fence state outranks the override mark and reads as a faded row: the
		// variable stays listed so its suppression is visible where it happens.
		switch {
		case fenced:
			opt.Dim = true
		case overrideKeys[e.Key]:
			opt.Icon = ui.IconOverride
		}
		opts = append(opts, opt)
	}
	for _, e := range inherited {
		fenced := envname.MatchesAny(s.unset(), e.Key)
		keys, hint := rowKeys(false, e.Secret, fenced)
		opt := ui.Option{Value: "inherited:" + e.Key, Icon: ui.IconInherited, Label: maskedLabel(e), Hotkeys: keys, Hint: hint}
		if fenced {
			opt.Dim = true
		}
		opts = append(opts, opt)
	}
	opts = append(opts, ui.Separator())
	opts = append(opts,
		ui.Option{Value: actionAdd, Icon: ui.IconAdd, Label: "Add variable"},
		ui.Option{Value: actionExtends, Icon: ui.IconExtends, Label: extendsLabel(s.extends())},
		ui.Option{Value: actionDefault, Icon: ui.IconDefault, Label: defaultLabel(s.isDefault)},
		ui.Option{Value: actionSecrets, Icon: ui.IconSecret, Label: "Secrets…"},
		ui.Option{Value: actionDeleteVar, Icon: ui.IconDeleteVar, Label: "Delete variable…"},
		ui.Option{Value: actionManageUnsets, Icon: ui.IconUnset, Label: manageUnsetsLabel(len(s.unset()))},
	)
	// A bootstrap session has no copy here, so there is nothing for a delete to
	// remove: offering it would report a removal that never happened.
	if !s.bootstrap {
		opts = append(opts, ui.Option{Value: actionDeleteProfile, Icon: ui.IconDeleteProf, Label: "Delete profile…"})
	}
	opts = append(opts, ui.Option{Value: actionDone, Icon: ui.IconDone, Label: doneLabel(s.dirty())})
	return opts
}

func manageUnsetsLabel(n int) string {
	if n == 0 {
		return "Manage unsets…"
	}
	return fmt.Sprintf("Manage unsets… (%d)", n)
}

func pickerTail() []ui.Option {
	return []ui.Option{
		ui.Separator(),
		{Value: actionCancel, Icon: ui.IconBack, Label: "Back", Action: true},
	}
}

// manageUnsetOptions builds the Manage-unsets picker: declared fences first
// (file order — including fences whose target resolves nowhere), then unset
// own entries, then unset inherited ones, plus the Back tail. Values are bare
// keys and unique across groups; MultiSelectChecked pre-marks the declared
// ones via the state's unset list. Declared rows hold fence spellings, so only
// variable rows spell the mark.
func manageUnsetOptions(s editState, inherited []ui.EnvEntry) []ui.Option {
	opts := make([]ui.Option, 0, len(s.unset())+len(s.entries())+len(inherited)+2)
	for _, k := range s.unset() {
		opts = append(opts, ui.Option{Value: k, Icon: ui.IconUnset, Label: k + " (declared here)"})
	}
	for _, e := range s.entries() {
		if envname.MatchesAny(s.unset(), e.Key) {
			continue
		}
		opts = append(opts, ui.Option{Value: e.Key, Label: envname.JoinMarked(e.Key, e.Secret) + " (own)"})
	}
	for _, e := range inherited {
		if envname.MatchesAny(s.unset(), e.Key) {
			continue
		}
		opts = append(opts, ui.Option{Value: e.Key, Label: envname.JoinMarked(e.Key, e.Secret) + " (inherited)"})
	}
	return append(opts, pickerTail()...)
}

// definesKey reports whether key is among the profile's own entries by
// envname.Equal semantics, so conflict detection folds case where resolution does.
func (s *editState) definesKey(key string) bool {
	for _, e := range s.entries() {
		if envname.Equal(e.Key, key) {
			return true
		}
	}
	return false
}

// dropUnsetKey strips every fence matching key (envname.Equal semantics) and
// preserves the order of the survivors.
func dropUnsetKey(unsets config.Unsets, key string) config.Unsets {
	out := make(config.Unsets, 0, len(unsets))
	for _, u := range unsets {
		if !envname.Equal(u, key) {
			out = append(out, u)
		}
	}
	return out
}

// planUnsets computes the next unset list from confirmed picker values without
// touching state: fences surviving this pass keep their file order, newly
// picked keys append in pick order with envname.Equal-aware dedupe. Additions
// whose key is also an own env entry here are reported as conflicts — one copy
// cannot both set and unset a key, so the caller drops either the definitions
// or the additions.
func planUnsets(cur config.Unsets, picked []string, own func(string) bool) (config.Unsets, []string) {
	var next config.Unsets
	for _, k := range cur {
		if envname.MatchesAny(picked, k) {
			next = append(next, k)
		}
	}
	var conflicts []string
	for _, k := range picked {
		if envname.MatchesAny(cur, k) || envname.MatchesAny(next, k) {
			continue
		}
		next = append(next, k)
		if own(k) {
			conflicts = append(conflicts, k)
		}
	}
	return next, conflicts
}

// applyUnsets makes the working copy's fences the list the picker confirmed:
// the kept fences stay, the ones turned off are unfenced, and the new keys are
// fenced in pick order.
func applyUnsets(s *editState, next config.Unsets) {
	cur := s.unset()
	var ops []change.Change
	for _, u := range cur {
		if !envname.MatchesAny(next, u) {
			ops = append(ops, change.Unfence{Key: u})
		}
	}
	for _, n := range next {
		if !envname.MatchesAny(cur, n) {
			ops = append(ops, change.Fence{Key: n})
		}
	}
	_, _ = s.draft.Apply(s.ctx, ops...)
}

// manageUnsets runs the unsets picker loop: an abort with pending toggles
// reopens the session instead of losing it silently, a full wipe confirms,
// and an unset of a key the copy defines asks which one goes: confirming drops
// the definitions, declining strips only the disputed additions — the rest of
// the batch survives.
func manageUnsets(s *editState, name string, inherited []ui.EnvEntry) {
	seed := s.unset()
	for {
		picked, confirmed, err := ui.MultiSelectChecked(fmt.Sprintf("Manage unsets (%s)", name),
			manageUnsetOptions(*s, inherited), seed)
		if err != nil {
			return // sub-abort → back to menu
		}
		if !confirmed {
			if nameSetsEqual(picked, seed) {
				return // nothing pending to lose
			}
			stay, cerr := ui.Confirm("Unset toggles pending — keep editing them?", false)
			if cerr != nil || !stay {
				return
			}
			seed = picked // resume exactly where the checkboxes stood
			continue
		}

		if len(seed) > 0 && len(picked) == 0 {
			q := fmt.Sprintf("Remove all %d declared unset fences?", len(seed))
			ans, cerr := ui.Confirm(q, false)
			if cerr != nil || !ans {
				continue // back into the picker rather than wiping silently
			}
		}
		next, conflicts := planUnsets(s.unset(), picked, s.definesKey)
		if len(conflicts) > 0 {
			q := fmt.Sprintf("Profile also defines %s, and a profile cannot both set and unset a key. Delete the variable to keep the unset?",
				strings.Join(conflicts, ", "))
			ans, cerr := ui.Confirm(q, false)
			for _, k := range conflicts {
				if cerr == nil && ans {
					s.deleteKey(k)
				} else {
					next = dropUnsetKey(next, k)
				}
			}
		}
		applyUnsets(s, next)
		return
	}
}

// secretsOptions builds the Secrets picker: own entries in working order, then
// the inherited keys the copy does not own, sorted, then the Encrypt-now row and
// the Back tail. Values are runtime names, so the mark never enters a key. A
// fenced key stays listed and fades, carrying the state the menu shows: marking
// a value resolution suppresses must not look like marking a live one.
func secretsOptions(s editState, inherited []ui.EnvEntry) []ui.Option {
	opts := make([]ui.Option, 0, len(s.entries())+len(inherited)+4)
	for _, e := range s.entries() {
		opts = append(opts, ui.Option{
			Value: e.Key,
			Icon:  secretIcon(e.Secret),
			Label: maskedLabel(e),
			Dim:   envname.MatchesAny(s.unset(), e.Key),
		})
	}
	own := s.envMap()
	rest := make([]ui.EnvEntry, 0, len(inherited))
	for _, e := range inherited {
		if !envname.Has(own, e.Key) {
			rest = append(rest, e)
		}
	}
	slices.SortFunc(rest, func(a, b ui.EnvEntry) int { return cmp.Compare(a.Key, b.Key) })
	for _, e := range rest {
		icon := secretIcon(e.Secret)
		if icon == "" {
			icon = ui.IconInherited
		}
		opts = append(opts, ui.Option{
			Value: e.Key,
			Icon:  icon,
			Label: maskedLabel(e) + " (inherited)",
			Dim:   envname.MatchesAny(s.unset(), e.Key),
		})
	}
	opts = append(opts,
		ui.Separator(),
		ui.Option{Value: actionEncryptNow, Label: "Encrypt now"},
	)
	return append(opts, pickerTail()...)
}

// secretIcon is the mark's glyph: the picker shows the state it is about to
// change, and only a marked key earns the mark.
func secretIcon(secret bool) string {
	if secret {
		return ui.IconSecret
	}
	return ""
}

// secretsChecked seeds the picker from the working copy: the marks in play, plus
// the Encrypt-now row when that step is already scheduled, so a reopened menu
// shows the truth and confirming it keeps the request.
func secretsChecked(s editState) []string {
	checked := slices.Sorted(maps.Keys(s.markMap()))
	if s.encryptNow {
		checked = append(checked, actionEncryptNow)
	}
	return checked
}

// applySecretsPick folds a confirmed selection into the working copy. Own entries
// take the picked mark set — the mark operation keeps the value, the comment
// and the sealed flag of the entry as they stand. A picked inherited key becomes
// an own marked entry seeded with the value and comment the picker showed. A
// degraded inherited row is skipped: its note is display text, so staging it
// would write the note into the file as the value.
// The Encrypt-now row only schedules the post-commit step: nothing is written here.
func applySecretsPick(s *editState, picked []string, inherited []ui.EnvEntry, comments map[string]string) {
	on := make(map[string]bool, len(picked))
	for _, v := range picked {
		on[v] = true
	}
	s.encryptNow = on[actionEncryptNow]
	for _, e := range s.entries() {
		notes, _ := s.draft.Apply(s.ctx, change.Mark{Key: e.Key, Marked: on[e.Key]})
		printNotes(notes)
	}
	for _, e := range inherited {
		if !on[e.Key] || s.definesKey(e.Key) || IsDegradedValue(e.Value) {
			continue
		}
		seed := overrideSeed(inherited, comments, e.Key)
		seed.Secret = true
		s.addEntry(seed, inherited)
	}
}

// secrets runs the Secrets picker. A cancel or a Back row abandons the session
// without touching the working copy; only a confirmed selection stages marks,
// and the Done commit is what writes them.
func secrets(s *editState, inherited []ui.EnvEntry, st stage) {
	picked, confirmed, err := ui.MultiSelectChecked("Secrets", secretsOptions(*s, inherited), secretsChecked(*s))
	if err != nil || !confirmed {
		return
	}
	applySecretsPick(s, picked, inherited, resolvedComments(st, *s))
}

// resolvedComments returns the comments the working copy would resolve to, so a
// value taken from an inherited row keeps the comment that explains it.
func resolvedComments(st stage, s editState) map[string]string {
	pr, err := st.resolveAs(s.name, workingCopy(s))
	if err != nil {
		return nil
	}
	return pr.Comments
}

// printNotes says what an operation did beyond what was asked of it: a fence the
// profile no longer keeps, since a profile cannot both set and unset a key. The
// user once decided the unset, so the lift is printed rather than silent.
func printNotes(notes []change.Note) {
	for _, n := range notes {
		if n.Kind == change.FenceLifted {
			fmt.Printf("  unset %s lifted: a profile cannot both set and unset a key\n", n.Key)
		}
	}
}

// deleteVarOptions builds the delete picker: every own entry, with fences
// marked above overrides — deleting a fenced key leaves its fence standing, so
// that must be visible where the deletion happens — and overrides (keys that
// also exist in the inherited set) marked so deleting them is clearly a revert
// to the inherited value rather than a removal, plus the Back tail.
func deleteVarOptions(s editState, overrideKeys map[string]bool) []ui.Option {
	own := make([]ui.Option, 0, len(s.entries())+2)
	for _, e := range s.entries() {
		label := envname.JoinMarked(e.Key, e.Secret)
		opt := ui.Option{Value: e.Key, Label: label}
		switch {
		case envname.MatchesAny(s.unset(), e.Key):
			opt.Icon = ui.IconUnset
			opt.Label = label + " · unset"
		case overrideKeys[e.Key]:
			opt.Icon = ui.IconOverride
			opt.Label = label + " (→ inherited)"
		}
		own = append(own, opt)
	}
	return append(own, pickerTail()...)
}

func extendsLabel(extends config.Extends) string {
	if len(extends) == 0 {
		return "Change extends… (none)"
	}
	return fmt.Sprintf("Change extends… (%s)", strings.Join(extends, ", "))
}

func defaultLabel(isDefault bool) string {
	if isDefault {
		return "Clear default (current)"
	}
	return "Set as default"
}

// doneLabel flags the Done row when the working copy has unsaved changes, so
// the user can tell a commit would actually write (or that cancelling drops
// edits) without re-entering the editor.
func doneLabel(dirty bool) string {
	if dirty {
		return "Done • unsaved changes"
	}
	return "Done"
}

// rowAct is what a row hotkey needs from the screen around it: where a refusal
// goes, and the question a fence over an own definition asks before it drops
// the definition.
type rowAct struct {
	refuse  func(error)
	confirm func(string, bool) (bool, error)
}

// applyRowHotkey runs the hotkey pressed on the cursor row straight from the
// menu. It reports whether the key was consumed as a row action: e reports
// false so it falls through to the ordinary dispatch that opens the card.
func applyRowHotkey(s *editState, st stage, hotkey, kind, key string, inherited []ui.EnvEntry, act rowAct) bool {
	switch hotkey {
	case "e":
		return false
	case "d":
		if kind != "own" {
			return true
		}
		s.deleteKey(key)
		if envname.MatchesAny(s.unset(), key) {
			fmt.Printf("  %s deleted but its unset fence stands — lift it under Manage unsets\n", key)
		}
	case "~":
		toggleRowMark(s, st, kind, key, inherited, act)
	case "u":
		toggleRowFence(s, kind, key, act)
	}
	return true
}

// toggleRowMark flips the mark of the row in one stroke. An own entry keeps its
// value and takes the opposite mark; an inherited row becomes an own entry that
// carries its value, comment and sealed flag with the mark flipped — the same
// takeover the Secrets menu makes, so marking never opens an inherited secret
// and unmarking never drops the value it shadowed. A degraded row carries a
// note in place of a value, so it stays a note.
func toggleRowMark(s *editState, st stage, kind, key string, inherited []ui.EnvEntry, act rowAct) {
	if kind == "own" {
		cur, ok := s.find(key)
		if !ok {
			return
		}
		notes, err := s.draft.Apply(s.ctx, change.Mark{Key: cur.Key, Marked: !cur.Secret})
		if err != nil {
			act.refuse(err)
			return
		}
		printNotes(notes)
		return
	}
	if degradedInherited(inherited, key) {
		fmt.Println("  " + cannotDecryptNote)
		return
	}
	seed := overrideSeed(inherited, resolvedComments(st, *s), key)
	seed.Secret = !seed.Secret
	s.upsert(seed)
}

// toggleRowFence lifts the row's fence when it has one and declares one when it
// has none. Fencing a key the profile defines asks first, exactly as Manage
// unsets does: a profile cannot both set and unset a key, so keeping the unset
// means deleting the definition. An inherited row has nothing of its own to
// drop, so declaring its fence takes one key and no question.
func toggleRowFence(s *editState, kind, key string, act rowAct) {
	if envname.MatchesAny(s.unset(), key) {
		notes, err := s.draft.Apply(s.ctx, change.Unfence{Key: key})
		if err != nil {
			act.refuse(err)
			return
		}
		printNotes(notes)
		return
	}
	if kind == "own" {
		q := fmt.Sprintf("Profile also defines %s, and a profile cannot both set and unset a key. Delete the variable to keep the unset?", key)
		ans, err := act.confirm(q, false)
		if err != nil || !ans {
			return
		}
		s.deleteKey(key)
	}
	notes, err := s.draft.Apply(s.ctx, change.Fence{Key: key})
	if err != nil {
		act.refuse(err)
		return
	}
	printNotes(notes)
}

// parseMenuChoice classifies a selection from menuOptions into a kind and key.
func parseMenuChoice(choice string, s editState) (kind, key string) {
	if strings.HasPrefix(choice, "inherited:") {
		return "inherited", strings.TrimPrefix(choice, "inherited:")
	}
	if _, ok := s.find(choice); ok {
		return "own", choice
	}
	return "action", choice
}

func editTitle(s editState) string {
	if len(s.draft.Extends) == 0 {
		return fmt.Sprintf("Edit profile: %s", s.name)
	}
	parents := make([]string, len(s.draft.Extends))
	for i, p := range s.draft.Extends {
		parents[i] = string(p)
	}
	return fmt.Sprintf("Edit profile: %s (extends %s)", s.name, strings.Join(parents, ", "))
}

// Edit runs the profile editor: the menu, its pickers and the Done commit. It
// returns when the user finishes or cancels; a refusal met on the way is shown
// and the editor stays open.
func Edit(sess Session) (Result, error) {
	ws := sess.WS
	st := stageFor(ws, sess.View)
	name := string(sess.Opened.Draft.Name)
	bootstrap := sess.Opened.Created
	wasDefault := sess.Opened.Default
	s := stateOf(sess.Opened)
	s.bootstrap = bootstrap
	refuse := sess.Refuse
	if refuse == nil {
		refuse = func(err error) {
			fmt.Fprintln(os.Stderr, "")
			fmt.Fprintln(os.Stderr, err.Error())
			fmt.Fprintln(os.Stderr, "")
		}
	}
	if sess.Remote != "" {
		env, marked, warns := RemoteBackdrop(ws, underView(st, name, bootstrap), name)
		s.base = &patchBase{env: env, marked: marked}
		if bootstrap {
			fmt.Printf("  profile %q comes from remote %q; saving writes a patch copy here that overrides it per key\n", name, sess.Remote)
		} else {
			fmt.Printf("  profile %q is a patch over remote %q: its keys are inherited, the entries here override them per key\n", name, sess.Remote)
		}
		for _, w := range warns {
			fmt.Println("  " + w)
		}
	}
	onDemand := newEditCrypter(ws, sess.Opened.Path)
	crypter, err := onDemand.own(config.Profile{Env: s.envMap()})
	if err != nil {
		return Result{}, err
	}
	for {
		inherited := listedInheritedForState(st, s)
		picked, err := ui.SelectWithHotkeys(editTitle(s), s.menuOptions(inherited, overrideKeySet(st, s)))
		if err != nil {
			exitErr, ask := menuErrorAction(err, s.dirty())
			if exitErr != nil {
				return Result{}, exitErr
			}
			if !ask {
				return Result{}, nil
			}
			discard, cerr := ui.Confirm("Discard unsaved changes and exit?", false)
			if cerr != nil || !discard {
				continue
			}
			return Result{}, nil
		}
		kind, key := parseMenuChoice(picked.Value, s)
		if picked.Hotkey != "" && applyRowHotkey(&s, st, picked.Hotkey, kind, key, inherited, rowAct{refuse: refuse, confirm: ui.Confirm}) {
			continue
		}
		switch kind {
		case "action":
			switch key {
			case actionDone:
				commitCrypter, cerr := onDemand.sealing(s.plaintextSecrets())
				if cerr != nil {
					refuse(cerr)
					continue
				}
				if err := commitEdit(ws, st, s, wasDefault, commitCrypter); err != nil {
					refuse(err)
					continue
				}
				return Result{Removed: s.deleteProfile, EncryptNow: s.encryptNow}, nil
			case actionAdd:
				entry, err := ui.EnvCard(ui.EnvEntry{})
				if err != nil {
					continue // sub-abort → back to menu
				}
				if entry.Key = strings.TrimSpace(entry.Key); entry.Key == "" {
					continue
				}
				s.addEntry(entry, inherited)
			case actionExtends:
				opts := append(seedOptions(s.extends(), sess.Extends), pickerTail()...)
				picked, confirmed, err := ui.MultiSelectOrdered("Edit extends for "+name, opts, s.extends())
				if err != nil || !confirmed {
					continue
				}
				if err := applyExtendsPick(st, name, &s, picked); err != nil {
					refuse(err)
				}
			case actionDefault:
				s.isDefault = !s.isDefault
			case actionSecrets:
				secrets(&s, inherited, st)
			case actionDeleteVar:
				if len(s.entries()) == 0 {
					fmt.Println("  no variables to delete")
					continue
				}
				seed := []string{}
				for {
					picked, confirmed, err := ui.MultiSelectChecked("Variables to delete",
						deleteVarOptions(s, overrideKeySet(st, s)), seed)
					if err != nil {
						break // sub-abort → back to menu
					}
					if !confirmed {
						if slices.Equal(picked, seed) {
							break
						}
						stay, cerr := ui.Confirm("Deletions pending — keep selection?", false)
						if cerr != nil || !stay {
							break
						}
						seed = picked
						continue
					}
					var deleted []string
					for _, key := range picked {
						if _, ok := s.find(key); ok {
							deleted = append(deleted, key)
						}
						s.deleteKey(key)
					}
					var stillFenced []string
					for _, k := range deleted {
						if envname.MatchesAny(s.unset(), k) {
							stillFenced = append(stillFenced, k)
						}
					}
					slices.Sort(stillFenced)
					if len(stillFenced) > 0 {
						fmt.Printf("  %s deleted but its unset fence stands — lift it under Manage unsets\n",
							strings.Join(stillFenced, ", "))
					}
					break
				}
			case actionManageUnsets:
				manageUnsets(&s, name, inherited)
			case actionDeleteProfile:
				if sess.Removable != nil {
					if err := sess.Removable(); err != nil {
						fmt.Println(" ", err)
						continue
					}
				}
				ans, err := ui.Confirm(fmt.Sprintf("Delete profile %q?", name), false)
				if err != nil || !ans {
					continue
				}
				s.deleteProfile = true
				continue
			}
		case "own":
			cur, _ := s.find(key)
			if editCardBlocked(cur, crypter) {
				fmt.Println("  " + cannotDecryptNote)
				continue
			}
			card, cerr := cardEntry(cur, crypter)
			if cerr != nil {
				refuse(cerr)
				continue
			}
			edited, err := ui.EnvCard(card)
			if err != nil {
				continue
			}
			if edited.Key = strings.TrimSpace(edited.Key); edited.Key == "" {
				continue // blank name cancels the edit of this var
			}
			edited.Restriction = card.Restriction
			if edited.Key != key {
				s.deleteKey(key)
			}
			s.upsert(edited)
		case "inherited":
			// The seed of a degraded row holds no value, so editCardBlocked has
			// nothing to see; the row itself is what says the card must stay shut.
			if degradedInherited(inherited, key) {
				fmt.Println("  " + cannotDecryptNote)
				continue
			}
			seed := overrideSeed(inherited, resolvedComments(st, s), key)
			s.editInherited(seed, ui.Confirm, ui.EnvCard)
		}
	}
}

// inheritedEntries returns resolved env keys that the profile does not define
// itself, for read-only display, sorted, each with the secret mark its winning
// entry carried and flagged when the value is sealed at rest. Resolution never
// decrypts, so an inherited value arriving as ciphertext keeps that flag: the
// menu masks the row instead of printing ciphertext, and a value taken from
// such a row carries the flag, so the commit seals the typed replacement under
// the session's key instead of writing what nobody could read in the clear — and
// refuses to write at all when no key can seal it.
func inheritedEntries(resolved map[string]string, marked map[string]bool, own map[string]string) []ui.EnvEntry {
	var out []ui.EnvEntry
	for k, v := range resolved {
		if !envname.Has(own, k) {
			secret, _ := envname.Get(marked, k)
			out = append(out, ui.EnvEntry{Key: k, Value: v, Secret: secret, Encrypted: crypto.IsEncrypted(v)})
		}
	}
	slices.SortFunc(out, func(a, b ui.EnvEntry) int { return cmp.Compare(a.Key, b.Key) })
	return out
}

// workingCopy is the copy the session would write — the working extends, own
// env with its marks and comments, and unsets — so resolution reflects
// uncommitted edits. Used by the inherited rows (values) and the override path
// (comments) so both track the same working extends. Inherited rows take their
// marks from the ancestors and own keys are dropped from that set, so the marks
// carried here answer only a consumer reading own-key marks.
func workingCopy(s editState) config.Profile {
	var restrictions map[string]model.Restriction
	for key, v := range s.draft.Env.All() {
		if v.Restriction.Source != "" {
			if restrictions == nil {
				restrictions = map[string]model.Restriction{}
			}
			restrictions[key] = v.Restriction
		}
	}
	return config.Profile{Restrictions: restrictions, Extends: s.extends(), Unset: s.unset(), Env: s.envMap(), Comments: s.commentsMap(), Marked: s.markMap()}
}

// inheritedForState resolves the profile as it would exist if the working copy
// were committed — the working extends plus the working own env — and returns
// the inherited env entries it resolves to: the remote base's rows, behind
// them the extends chain's rows the base lacks. It is recomputed on every menu
// redraw so a freshly picked extends (or deleting a variable that shadows an
// inherited one) shows up immediately, without committing and re-entering the
// editor. A pending extends that would form a cycle yields no inherited
// entries; commitValidate reports the cycle at commit time.
func inheritedForState(st stage, s editState) []ui.EnvEntry {
	return inheritedViaProbe(st, s, true)
}

// listedInheritedForState is the menu-listing variant: standing fences do not
// remove entries here, so a suppressed key stays visible and selectable next to
// its live siblings, with dimming carrying what used to be an omission. The
// resolved view proper remains inheritedForState's business.
func listedInheritedForState(st stage, s editState) []ui.EnvEntry {
	return inheritedViaProbe(st, s, false)
}

// inheritedViaProbe resolves the working-copy profile and returns its
// parent-contributed keys minus own ones; honorFences decides whether declared
// unsets strip them from that set first. A session with a remote base lists the
// base first and the working chain's keys the base lacks behind it, so a patch
// copy that also extends a chain sees both.
func inheritedViaProbe(st stage, s editState, honorFences bool) []ui.EnvEntry {
	chain := inheritedFromChain(st, s, honorFences)
	if s.base == nil {
		return chain
	}
	return unionInherited(inheritedFromBase(s, honorFences), chain)
}

// inheritedFromChain resolves the working-copy profile against the config's
// chains and returns its parent-contributed keys minus own ones; honorFences
// decides whether declared unsets strip them from that set first. A failed
// resolution yields nil.
func inheritedFromChain(st stage, s editState, honorFences bool) []ui.EnvEntry {
	p := workingCopy(s)
	if !honorFences {
		p.Unset = nil
	}
	r, err := st.resolveAs(s.name, p)
	if err != nil {
		return nil
	}
	entries := inheritedEntries(r.Env, r.Marked, s.envMap())
	for i, e := range entries {
		src, _ := envname.Get(r.Sources, e.Key)
		entries[i].Restriction = src.Restriction
	}
	return entries
}

// unionInherited appends the chain rows whose keys the base rows do not carry,
// so a key both provide keeps the base's row and a chain-only key still shows.
// The carry test goes through envname like every other set here: a base key
// and its chain twin list once on a case-insensitive platform, base row first.
func unionInherited(base, chain []ui.EnvEntry) []ui.EnvEntry {
	carried := make(map[string]struct{}, len(base))
	for _, e := range base {
		envname.Set(carried, e.Key, struct{}{})
	}
	out := base
	for _, e := range chain {
		if !envname.Has(carried, e.Key) {
			out = append(out, e)
		}
	}
	return out
}

// inheritedFromBase lists the rows the session inherits from its remote base:
// that base is what any patch copy overrides, so the menu shows it exactly as
// the resolution does. The values arrive already degraded — an unreadable remote
// value carries the note in place of its secret — so a row a reader cannot
// resolve still shows what the save leaves in place. A declared fence drops a
// live row here only when the caller honors fences; the listing keeps it and
// dims it, as it does for a probed chain.
func inheritedFromBase(s editState, honorFences bool) []ui.EnvEntry {
	env := s.base.env
	if honorFences {
		env = maps.Clone(env)
		for k := range env {
			if envname.MatchesAny(s.unset(), k) {
				delete(env, k)
			}
		}
	}
	return inheritedEntries(env, s.base.marked, s.envMap())
}
