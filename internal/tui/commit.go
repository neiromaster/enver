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

// commitEdit writes the working copy: a pending delete is honored first;
// otherwise it validates (extends cycle, non-empty invariant), saves through
// the profile writer — secret marks as the working copy decided them, values
// that must be sealed sealed again — and sets or clears the default exactly as
// the toggle asks.
//
// The save refuses before the file is touched when a value that must be sealed
// cannot be: no key at all, or a key without a salt. The session stays open on
// the refusal.
func commitEdit(ws *workspace.Workspace, st stage, s editState, wasDefault bool, crypter *valueCrypter) error {
	if s.deleteProfile {
		return config.DeleteProfileAt(ws.WriteTarget(), s.name, s.version)
	}
	if err := commitValidate(st, s); err != nil {
		return err
	}
	var sealer profiles.Sealer
	if crypter != nil {
		sealer = crypter
	}
	if _, err := profiles.Save(ws, s.name, profiles.Options{Sealer: sealer, Version: s.version}, s.draft); err != nil {
		return err
	}
	return saveDefault(ws, s.name, s.isDefault, wasDefault)
}

// saveDefault folds the default toggle into the file after the save: the
// profile is in the file by now, so setting it, clearing what named it before,
// and leaving it alone when the toggle did not move are three answers of the
// document.
func saveDefault(ws *workspace.Workspace, name string, isDefault, wasDefault bool) error {
	if isDefault == wasDefault {
		return nil
	}
	path := ws.WriteTarget()
	doc, err := config.LoadTarget(path, ws.File != "")
	if err != nil {
		return err
	}
	if isDefault {
		edits, err := change.SetDefault(doc.Model(), model.ProfileName(name))
		if err != nil || edits.Empty() {
			return err
		}
		return config.SetDefault(path, name)
	}
	edits, err := change.ClearDefault(doc.Model())
	if err != nil || edits.Empty() {
		return err
	}
	return config.ClearDefault(path)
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
