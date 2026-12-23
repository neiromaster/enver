package change

import (
	"fmt"
	"maps"
	"slices"

	"github.com/neiromaster/enver/internal/model"
)

// Edits is what one operation over a document decided: the document as it
// will read after the write, and whether anything changes at all. The document
// handed to an operation is left as it was.
type Edits struct {
	// Document is the document after the write.
	Document model.Document
	// Changed is false when the document asked for is the document handed in:
	// nothing is written then, and the file keeps its bytes and its time.
	Changed bool
}

// Empty reports whether the operation changes nothing, so nothing is written.
func (e Edits) Empty() bool {
	return !e.Changed
}

// Extended reports that other profiles extend the one the caller asked to
// rename or to delete: the caller decides whether to repoint them first.
type Extended struct {
	Name model.ProfileName
	By   []string
}

func (e *Extended) Error() string {
	return fmt.Sprintf("profile %q is extended by %v", e.Name, e.By)
}

// Missing reports that the document holds no profile of the name asked for.
// The caller may know a layer that holds it and answer with a hint instead.
type Missing struct {
	Name model.ProfileName
}

func (e *Missing) Error() string {
	return fmt.Sprintf("profile %q not found", e.Name)
}

// Rename renames a profile of the document to a name nothing holds, and
// rewrites what the document refers to: every extends that names the profile,
// and the default when it names it. extendedBy lists the profiles of the stack
// that extend it, outside this document too: a profile another one extends is
// not renamed. A profile renamed to its own name is left alone.
//
// When more than one thing is wrong, the answers come in one order: a name
// that is not a name, a profile the document does not hold, the same name, a
// profile another one extends, a name that is taken.
func Rename(doc model.Document, from, to model.ProfileName, extendedBy []string) (Edits, error) {
	if !model.ValidProfileName(string(to)) {
		return Edits{}, invalidName(to)
	}
	if _, ok := doc.Profiles[from]; !ok {
		return Edits{}, notFound(from)
	}
	if from == to {
		return Edits{Document: doc}, nil
	}
	if len(extendedBy) > 0 {
		return Edits{}, &Extended{Name: from, By: slices.Clone(extendedBy)}
	}
	if _, taken := doc.Profiles[to]; taken {
		return Edits{}, alreadyExists(to)
	}
	next := cloneDocument(doc)
	renamed := next.Profiles[from]
	delete(next.Profiles, from)
	next.Profiles[to] = renamed
	for name, profile := range next.Profiles {
		if !slices.Contains(profile.Extends, from) {
			continue
		}
		parents := slices.Clone(profile.Extends)
		for i, parent := range parents {
			if parent == from {
				parents[i] = to
			}
		}
		profile.Extends = parents
		next.Profiles[name] = profile
	}
	if doc.Default == from {
		next.Default = to
	}
	return Edits{Document: next, Changed: true}, nil
}

// DeleteProfile removes a profile of the document, and the default when it
// names the profile. extendedBy is as for Rename. A profile the document does
// not hold is left alone: nothing is written.
func DeleteProfile(doc model.Document, name model.ProfileName, extendedBy []string) (Edits, error) {
	if _, ok := doc.Profiles[name]; !ok {
		return Edits{Document: doc}, nil
	}
	if len(extendedBy) > 0 {
		return Edits{}, &Extended{Name: name, By: slices.Clone(extendedBy)}
	}
	next := cloneDocument(doc)
	delete(next.Profiles, name)
	if doc.Default == name {
		next.Default = ""
	}
	return Edits{Document: next, Changed: true}, nil
}

// Duplicate copies a profile of the document under a name nothing holds. The
// copy keeps the extends, the variables and their comments of its source. A
// copy does not become the default, whatever its source is. The new name is
// asked before the source, so a taken name is refused as taken even when the
// source is not there to copy.
func Duplicate(doc model.Document, src, as model.ProfileName) (Edits, error) {
	if !model.ValidProfileName(string(as)) {
		return Edits{}, invalidName(as)
	}
	if _, taken := doc.Profiles[as]; taken {
		return Edits{}, alreadyExists(as)
	}
	profile, ok := doc.Profiles[src]
	if !ok {
		return Edits{}, notFound(src)
	}
	next := cloneDocument(doc)
	next.Profiles[as] = cloneProfile(profile)
	return Edits{Document: next, Changed: true}, nil
}

// SetDefault makes a profile of the document the default. A default that
// already names the profile is left alone: nothing is written.
func SetDefault(doc model.Document, name model.ProfileName) (Edits, error) {
	if _, ok := doc.Profiles[name]; !ok {
		return Edits{}, notFound(name)
	}
	if doc.Default == name {
		return Edits{Document: doc}, nil
	}
	next := cloneDocument(doc)
	next.Default = name
	return Edits{Document: next, Changed: true}, nil
}

// ClearDefault removes the default of the document. A document that names no
// default is left alone: nothing is written.
func ClearDefault(doc model.Document) (Edits, error) {
	if doc.Default == "" {
		return Edits{Document: doc}, nil
	}
	next := cloneDocument(doc)
	next.Default = ""
	return Edits{Document: next, Changed: true}, nil
}

// cloneDocument returns a document of its own: its maps are new, and the
// profiles in them share nothing with the ones handed in.
func cloneDocument(doc model.Document) model.Document {
	out := doc
	out.Profiles = make(map[model.ProfileName]model.Profile, len(doc.Profiles))
	for name, profile := range doc.Profiles {
		out.Profiles[name] = cloneProfile(profile)
	}
	out.Remotes = maps.Clone(doc.Remotes)
	return out
}

func cloneProfile(p model.Profile) model.Profile {
	out := p
	out.Extends = slices.Clone(p.Extends)
	out.Unset = slices.Clone(p.Unset)
	out.Env = p.Env.Clone()
	out.Requires = slices.Clone(p.Requires)
	return out
}

func notFound(name model.ProfileName) error {
	return &Missing{Name: name}
}

func alreadyExists(name model.ProfileName) error {
	return fmt.Errorf("profile %q already exists", name)
}

func invalidName(name model.ProfileName) error {
	return fmt.Errorf("invalid profile name %q", name)
}
