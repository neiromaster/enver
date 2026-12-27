package gate

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/source"
)

// ValidateRemotes rejects a record set the pull and load paths could not use,
// with every message naming the record it refuses. It is the write-side twin
// of the load checks, run before anything is written so a bad set leaves the
// config untouched; the gate applies the same rule to the records a fetched
// file declares.
func ValidateRemotes(remotes map[model.RecordName]model.Record) error {
	seen := make(map[string]string, len(remotes))
	for _, name := range slices.Sorted(maps.Keys(remotes)) {
		if !model.ValidRecordName(string(name)) {
			return fmt.Errorf("remote name %q is not a valid record name (want [A-Za-z0-9][A-Za-z0-9_-]*)", name)
		}
		if reservedDeviceName(string(name)) {
			return fmt.Errorf("remote name %q is a reserved Windows device name; a remote name becomes a file name", name)
		}
		folded := strings.ToLower(string(name))
		if other, ok := seen[folded]; ok {
			return fmt.Errorf("remote names %q and %q differ only in case; a remote name becomes a file name, and the filesystem may not tell them apart", other, name)
		}
		seen[folded] = string(name)
		rec := remotes[name]
		if rec.URL == "" {
			return fmt.Errorf("remote %q: url is required", name)
		}
		if _, _, err := source.ResolveRecord(rec.URL, rec.Ref); err != nil {
			return fmt.Errorf("remote %q: %w", name, err)
		}
	}
	return nil
}

// validateNestedRemotes rejects the records a fetched file declares: the
// usability rule of a user's own remotes: section, and no file: source — a
// local file is read with the disk and permissions of whoever pulls, so a
// file: source is allowed only as the top-level record a user registers.
func validateNestedRemotes(remotes map[model.RecordName]model.Record) error {
	if err := ValidateRemotes(remotes); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(remotes)) {
		if source.IsFile(remotes[name].URL) {
			return fmt.Errorf("remote %q: a file: source reads a local file and may only be the top-level record", name)
		}
	}
	return nil
}

// reservedDeviceName reports a name Windows reserves for a device whatever
// directory it sits in, so a content file of that name cannot be created. The
// record-name rule forbids a dot, so the extension forms cannot occur.
func reservedDeviceName(name string) bool {
	switch strings.ToLower(name) {
	case "con", "prn", "aux", "nul":
		return true
	}
	for _, prefix := range []string{"com", "lpt"} {
		rest, ok := strings.CutPrefix(strings.ToLower(name), prefix)
		if ok && len(rest) == 1 && rest[0] >= '1' && rest[0] <= '9' {
			return true
		}
	}
	return false
}
