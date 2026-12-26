package config

import (
	"errors"
	"fmt"
	"os"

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

// isLocalFile reports whether path is the local file of the working
// directory.
func isLocalFile(path string) bool {
	a, errA := store.TrustKey(path)
	b, errB := store.TrustKey(store.LocalPath())
	return errA == nil && errB == nil && a == b
}

// CheckWritable refuses a write to path when it is the local file and
// exists untrusted: enver never signs off content it did not review. Every
// write of a config file goes through this rule; a command that edits a copy
// of the file checks it before opening the copy, so the refusal comes before
// the work.
func CheckWritable(path string) error {
	if !isLocalFile(path) {
		return nil
	}
	current, err := os.ReadFile(path)
	switch {
	case err == nil:
		state, err := store.DefaultTrust().Check(path, current)
		if err != nil {
			return err
		}
		if state != store.Trusted {
			return &UntrustedError{Path: path}
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	return nil
}

// writeConfigFile writes a config file through the common writer. A write to
// the local file is refused while the file exists and is not trusted, and
// records the new bytes as trusted once it lands.
func writeConfigFile(path string, data []byte, kind store.Kind) error {
	local := isLocalFile(path)
	if err := CheckWritable(path); err != nil {
		return err
	}
	if err := store.Write(path, data, kind); err != nil {
		return err
	}
	if local {
		return store.DefaultTrust().Allow(path, data)
	}
	return nil
}
