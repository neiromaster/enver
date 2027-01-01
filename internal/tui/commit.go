package tui

import (
	"github.com/neiromaster/enver/internal/app/profiles"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/workspace"
)

// applyExtendsPick sets the working copy's extends from a confirmed picker
// result, rejecting a chain that would cycle before any state changes — the
// same verdict the save would give, surfaced while the menu is still open
// instead of at Done.
func applyExtendsPick(st stage, name string, s *editState, picked []string) error {
	if err := extendsCycleError(st, name, picked); err != nil {
		return err
	}
	parents := make([]model.ProfileName, 0, len(picked))
	for _, p := range picked {
		parents = append(parents, model.ProfileName(p))
	}
	if len(parents) == 0 {
		parents = nil
	}
	_, err := s.draft.Apply(s.ctx, change.SetExtends{Parents: parents})
	return err
}

type Outcome uint8

const (
	Cancelled Outcome = iota
	Unchanged
	Saved
	Removed
)

// commitEdit writes the working copy: a pending delete is honored first;
// otherwise it validates (extends cycle, non-empty invariant), saves through
// the profile writer — secret marks as the working copy decided them, values
// that must be sealed sealed again — and sets or clears the default exactly as
// the toggle asks.
//
// The save refuses before the file is touched when a value that must be sealed
// cannot be: no key at all, or a key without a salt. The session stays open on
// the refusal.
func commitEdit(ws *workspace.Workspace, st stage, s editState, wasDefault bool, crypter *valueCrypter) (Outcome, error) {
	return commitEditWith(ws, st, s, wasDefault, crypter, nil)
}

func commitEditWith(ws *workspace.Workspace, st stage, s editState, wasDefault bool, crypter *valueCrypter, replace config.Replace) (Outcome, error) {
	if s.deleteProfile {
		if err := config.DeleteProfileAt(ws.WriteTarget(), s.name, s.version); err != nil {
			return Cancelled, err
		}
		return Removed, nil
	}
	if err := commitValidate(st, s); err != nil {
		return Cancelled, err
	}
	var sealer profiles.Sealer
	if crypter != nil {
		sealer = crypter
	}
	opts := profiles.Options{Sealer: sealer, Version: s.version, Replace: replace, Default: defaultChange(s.isDefault, wasDefault)}
	return saveOutcome(profiles.Save(ws, s.name, opts, s.draft))
}

func saveOutcome(result profiles.Result, err error) (Outcome, error) {
	if err != nil {
		return Cancelled, err
	}
	if !result.Changed {
		return Unchanged, nil
	}
	return Saved, nil
}

func defaultChange(isDefault, wasDefault bool) profiles.DefaultChange {
	if isDefault == wasDefault {
		return profiles.KeepDefault
	}
	if isDefault {
		return profiles.SetDefault
	}
	return profiles.ClearDefault
}

// commitValidate checks that the working copy can be committed: it holds
// something and no key is both set and unset, and (when extends is set) that it
// would not form a cycle. It does not touch the filesystem.
func commitValidate(st stage, s editState) error {
	if err := s.canCommit(); err != nil {
		return err
	}
	return extendsCycleError(st, s.name, s.extends())
}
