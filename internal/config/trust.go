package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/store"
)

// A ./.enver.yaml loads on its own in every directory enver runs in, and a
// cloned repository can carry one that sends a credential's requests
// elsewhere. So the local file loads only while its bytes are the ones the
// user allowed (store.Trust): on a terminal the user is asked, otherwise the
// file is skipped with a notice. A file named with --file is trusted, since
// the user named it. enver's own writes to the local file keep it trusted,
// and a write to a file that is not trusted is refused, so enver never
// signs off content it did not review.

// TrustAsk asks whether to trust the local file at path whose bytes are
// data; changed tells a file allowed before and edited since from one never
// allowed. A yes records the file.
type TrustAsk func(path string, data []byte, changed bool) (bool, error)

// trustHint is the next step of every message about an untrusted local file.
var trustHint = apperr.Hint{Run: &apperr.Command{Verb: "allow"}}

// UntrustedError refuses a write to a local config file the user has not
// allowed; it leaves as a configuration error. It states the fact alone; the
// next step is review first and then the command that lets the file load, so
// it is a sentence, not a command to run.
type UntrustedError struct{ Path string }

func (e *UntrustedError) ExitCode() int { return int(apperr.Config) }

func (e *UntrustedError) Error() string {
	return fmt.Sprintf("./%s is not trusted, so enver will not write to it", store.LocalFilename)
}

// NextStep is what to do about the refusal.
func (e *UntrustedError) NextStep() apperr.Hint {
	return apperr.Hint{Text: "review it, then run enver allow"}
}

// untrustedNotice is what a load says of a local file it skips: the fact, and
// the command that lets the file load. They are printed as two lines, so they
// are kept apart: the one who prints puts the prefix of each.
func untrustedNotice(state store.TrustState) (fact string, next apperr.Hint) {
	why := "never allowed"
	if state == store.TrustChanged {
		why = "changed since last allow"
	}
	return fmt.Sprintf("ignoring untrusted ./%s (%s)", store.LocalFilename, why), trustHint
}

// trustLocal decides whether the local file at path, whose bytes are data,
// loads: a trusted file does; an untrusted one is asked about when ask is
// set, and skipped with the notice otherwise. The notice is the fact and the
// next step, apart.
func trustLocal(path string, data []byte, ask TrustAsk) (ok bool, notice string, next apperr.Hint, err error) {
	t := store.DefaultTrust()
	state, err := t.Check(path, data)
	if err != nil || state == store.Trusted {
		return err == nil, "", apperr.Hint{}, err
	}
	if ask == nil {
		notice, next = untrustedNotice(state)
		return false, notice, next, nil
	}
	yes, err := ask(path, data, state == store.TrustChanged)
	if err != nil || !yes {
		return false, "", apperr.Hint{}, err
	}
	return true, "", apperr.Hint{}, t.Allow(path, data)
}

// CheckWritable refuses a write to path when it is the local file and
// exists untrusted: enver never signs off content it did not review. Every
// write of a config file goes through this rule; a command that edits a copy
// of the file checks it before opening the copy, so the refusal comes before
// the work.
func CheckWritable(path string) error {
	target, err := canonicalTarget(path)
	if err != nil {
		return err
	}
	_, err = checkWritableTarget(target)
	return err
}

// checkWritableTarget reports whether a successful write must renew local trust.
func checkWritableTarget(target string) (bool, error) {
	local, err := canonicalTarget(store.LocalPath())
	if err != nil || local != target {
		return false, err
	}
	current, err := os.ReadFile(target)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	state, err := store.DefaultTrust().Check(target, current)
	if err != nil {
		return false, err
	}
	if state != store.Trusted {
		return false, &UntrustedError{Path: target}
	}
	return true, nil
}

// writeConfigFile writes a config file through the common writer. A write to
// the local file is refused while the file exists and is not trusted, and
// records the new bytes as trusted once it lands.
func writeConfigFile(path string, data []byte, kind store.Kind) error {
	return writeConfigFileAt(path, data, kind, Version{})
}

// Replace writes a validated candidate under the target lock. Nil uses store.Write.
type Replace func(string, []byte, store.Kind) error

func writeConfigFileAt(path string, data []byte, kind store.Kind, expected Version) error {
	return writeConfigWith(path, data, kind, expected, store.Write)
}

func writeConfigWith(path string, data []byte, kind store.Kind, expected Version, replace Replace) error {
	if replace == nil {
		replace = store.Write
	}
	target, err := canonicalTarget(path)
	if err != nil {
		return err
	}
	if expected.target != "" && expected.target != target {
		return versionConflict(path)
	}
	dir := filepath.Dir(target)
	if err = store.EnsureDir(dir); err != nil {
		return err
	}
	return store.WithDirLock(dir, func() error {
		return writeConfigLocked(path, target, data, kind, expected, replace)
	})
}

func writeConfigLocked(path, target string, data []byte, kind store.Kind, expected Version, replace Replace) error {
	if expected.target != "" {
		if _, _, err := expected.read(path); err != nil {
			return err
		}
	}
	local, err := checkWritableTarget(target)
	if err != nil {
		return err
	}
	if err := replace(target, data, kind); err != nil {
		return err
	}
	if local {
		if err := store.DefaultTrust().Allow(target, data); err != nil {
			return fmt.Errorf("saved %s, but could not update trust: %w", path, err)
		}
	}
	return nil
}
