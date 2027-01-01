// Package model holds the domain types of one enver config document — profiles,
// remote records, the default — and decodes them from YAML. It knows nothing
// about files or layers: a document is data, and stacking documents is the
// resolver's job.
package model

import (
	"regexp"

	"github.com/neiromaster/enver/internal/envmap"
)

// ProfileName names a profile: one segment, or a record name and a segment
// joined by "/" for a profile a remote supplies.
type ProfileName string

// RecordName names a remote record.
type RecordName string

// Restriction belongs to the winning declaration. The original approval pair
// stays fixed during edits so renaming cannot grant access to a dangerous key.
type Restriction struct{ Source, ApprovedSource, ApprovedKey string }

// EnvEntry is one variable a profile sets: its value as written (still
// encrypted, not yet interpolated), whether the key carried the secret mark,
// and the comment above it.
type EnvEntry struct {
	Restriction Restriction
	Value       string
	Marked      bool
	Comment     string
}

// Requirement is a variable a profile needs the user to supply; Secret is set
// when the name carried the secret mark.
type Requirement struct {
	Name   string
	Secret bool
}

// Profile is one copy of a profile as one document spells it. Env shares its
// storage when a Profile is copied; clone it before changing a copy.
type Profile struct {
	Extends     []ProfileName
	Unset       []string
	Env         envmap.Map[EnvEntry]
	Description string
	Requires    []Requirement
}

// Record is a remote record: where the content comes from, which ref,
// whether its profiles keep their bare upstream names, and which dangerous
// keys its content may set.
type Record struct {
	URL       string
	Ref       string
	NoPrefix  bool
	AllowKeys []string
}

// Document is one decoded config file.
type Document struct {
	Sealed   bool
	Default  ProfileName
	Profiles map[ProfileName]Profile
	Remotes  map[RecordName]Record
	Publish  bool
}

var (
	profileNameRe          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(/[A-Za-z0-9][A-Za-z0-9_-]*)*$`)
	publishedProfileNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(/[A-Za-z0-9][A-Za-z0-9_-]*)?$`)
	recordNameRe           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
)

// ValidProfileName reports whether name is a legal profile name in the user's
// own files: '/'-separated segments of letters, digits, '-' and '_', each
// starting with a letter or digit. Any depth is allowed, since a patch of a
// profile from a nested remote carries every record name on its path.
func ValidProfileName(name string) bool { return profileNameRe.MatchString(name) }

// ValidPublishedProfileName is the stricter rule for a document others pull —
// remote content and a file marked for publishing: at most one '/', splitting
// a record the document declares from the profile.
func ValidPublishedProfileName(name string) bool { return publishedProfileNameRe.MatchString(name) }

// ValidRecordName reports whether name is a legal remote record name: one
// segment, since the name becomes a profile prefix and a file name.
func ValidRecordName(name string) bool { return recordNameRe.MatchString(name) }
