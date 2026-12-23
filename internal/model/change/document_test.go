package change

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/envmap"
	"github.com/neiromaster/enver/internal/model"
)

// The document behind the rules: three profiles of their own, one of them the
// default, and one that extends another.
func document() model.Document {
	return model.Document{
		Default: "app",
		Profiles: map[model.ProfileName]model.Profile{
			"base": {Env: envmap.FromMap(map[string]model.EnvEntry{"BASE": {Value: "b"}})},
			"app":  {Extends: []model.ProfileName{"base"}, Env: envmap.FromMap(map[string]model.EnvEntry{"K": {Value: "v"}})},
			"web":  {Extends: []model.ProfileName{"app"}, Env: envmap.FromMap(map[string]model.EnvEntry{"W": {Value: "w"}})},
		},
	}
}

func has(t *testing.T, doc model.Document, name model.ProfileName) {
	t.Helper()
	if _, ok := doc.Profiles[name]; !ok {
		t.Fatalf("profile %q is not in the document; it holds %v", name, profileNames(doc))
	}
}

func hasNot(t *testing.T, doc model.Document, name model.ProfileName) {
	t.Helper()
	if _, ok := doc.Profiles[name]; ok {
		t.Fatalf("profile %q is still in the document", name)
	}
}

func profileNames(doc model.Document) []model.ProfileName {
	names := make([]model.ProfileName, 0, len(doc.Profiles))
	for name := range doc.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func extendsOf(t *testing.T, doc model.Document, name model.ProfileName) []model.ProfileName {
	t.Helper()
	p, ok := doc.Profiles[name]
	if !ok {
		t.Fatalf("profile %q is not in the document", name)
	}
	return p.Extends
}

func TestRenameMovesTheProfileAndRewritesWhatTheFileRefersTo(t *testing.T) {
	doc := document()
	edits, err := Rename(doc, "app", "server", nil)
	if err != nil {
		t.Fatal(err)
	}
	hasNot(t, edits.Document, "app")
	has(t, edits.Document, "server")
	if got := extendsOf(t, edits.Document, "web"); !reflect.DeepEqual(got, []model.ProfileName{"server"}) {
		t.Fatalf("the child of the renamed profile still extends the old name: %v", got)
	}
	if edits.Document.Default != "server" {
		t.Fatalf("the default still names the old name: %q", edits.Document.Default)
	}
	// The document handed in is a value: the caller still holds what it read.
	has(t, doc, "app")
	hasNot(t, doc, "server")
	if doc.Default != "app" {
		t.Fatalf("the document handed in was changed: default %q", doc.Default)
	}
}

func TestRenameLeavesADefaultThatNamesAnotherProfile(t *testing.T) {
	doc := document()
	edits, err := Rename(doc, "base", "root", nil)
	if err != nil {
		t.Fatal(err)
	}
	if edits.Document.Default != "app" {
		t.Fatalf("a default that names another profile was rewritten: %q", edits.Document.Default)
	}
	if edits.Empty() {
		t.Fatal("a rename changes the document and asked for no write")
	}
}

func TestRenameOfAProfileNothingRefersToChangesOnlyItsName(t *testing.T) {
	doc := document()
	edits, err := Rename(doc, "web", "site", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(extendsOf(t, edits.Document, "site"), []model.ProfileName{"app"}) {
		t.Fatalf("the renamed profile lost its own parents: %v", edits.Document.Profiles["site"].Extends)
	}
	if edits.Document.Default != "app" {
		t.Fatalf("a rename of a leaf rewrote the default: %q", edits.Document.Default)
	}
}

func TestRenameToTheSameNameHasNothingToWrite(t *testing.T) {
	edits, err := Rename(document(), "app", "app", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !edits.Empty() {
		t.Fatalf("a profile renamed to its own name asked for a write: %+v", edits)
	}
}

func TestRenameRefusesANameThatIsTaken(t *testing.T) {
	_, err := Rename(document(), "app", "web", nil)
	if err == nil || !strings.Contains(err.Error(), `profile "web" already exists`) {
		t.Fatalf("a taken name was accepted: %v", err)
	}
}

func TestRenameRefusesAProfileTheDocumentDoesNotHold(t *testing.T) {
	_, err := Rename(document(), "ghost", "app", nil)
	if err == nil || !strings.Contains(err.Error(), `profile "ghost" not found`) {
		t.Fatalf("a profile that is not there was renamed: %v", err)
	}
}

func TestRenameRefusesANameThatIsNotAName(t *testing.T) {
	_, err := Rename(document(), "app", "not a name", nil)
	if err == nil || !strings.Contains(err.Error(), "invalid profile name") {
		t.Fatalf("an invalid name was accepted: %v", err)
	}
}

func TestRenameRefusesAProfileAnotherOneExtends(t *testing.T) {
	_, err := Rename(document(), "app", "server", []string{"web"})
	if err == nil {
		t.Fatal("a profile another one extends was renamed")
	}
	var extended *Extended
	if !errors.As(err, &extended) {
		t.Fatalf("the refusal does not say that another profile extends it: %v", err)
	}
	if extended.Name != "app" || !reflect.DeepEqual(extended.By, []string{"web"}) {
		t.Fatalf("the refusal names the wrong profile or the wrong children: %+v", extended)
	}
}

// When more than one thing is wrong, the answers come in one order, the order
// the command always had: a name that is not a name, a profile the document
// does not hold, the same name, a profile another one extends, a name that is
// taken.
func TestRenameAnswersInTheSameOrderWhateverIsWrong(t *testing.T) {
	cases := []struct {
		what       string
		from, to   model.ProfileName
		extendedBy []string
		want       string
	}{
		{"a missing profile and a name that is not a name", "ghost", "not a name", nil, `invalid profile name "not a name"`},
		{"a missing profile and a taken name", "ghost", "web", nil, `profile "ghost" not found`},
		{"a missing profile and its own name", "ghost", "ghost", nil, `profile "ghost" not found`},
		{"an extended profile and a name that is not a name", "app", "not a name", []string{"web"}, `invalid profile name "not a name"`},
		{"an extended profile and its own name", "app", "app", []string{"web"}, ""},
		{"an extended profile and a taken name", "app", "web", []string{"web"}, `profile "app" is extended by [web]`},
	}
	for _, c := range cases {
		_, err := Rename(document(), c.from, c.to, c.extendedBy)
		if c.want == "" {
			if err != nil {
				t.Fatalf("%s: refused with %v, want nothing to do", c.what, err)
			}
			continue
		}
		if err == nil || err.Error() != c.want {
			t.Fatalf("%s: got %v, want %s", c.what, err, c.want)
		}
	}
}

func TestDeleteRemovesTheProfileAndTheDefaultThatNamedIt(t *testing.T) {
	doc := document()
	edits, err := DeleteProfile(doc, "app", nil)
	if err != nil {
		t.Fatal(err)
	}
	hasNot(t, edits.Document, "app")
	if edits.Document.Default != "" {
		t.Fatalf("the default named the deleted profile and was left as it was: %q", edits.Document.Default)
	}
	has(t, doc, "app")
}

func TestDeleteLeavesADefaultThatNamesAnotherProfile(t *testing.T) {
	edits, err := DeleteProfile(document(), "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	if edits.Document.Default != "app" {
		t.Fatalf("the default named another profile and was touched: %q", edits.Document.Default)
	}
}

func TestDeleteOfAProfileTheDocumentDoesNotHoldHasNothingToWrite(t *testing.T) {
	edits, err := DeleteProfile(document(), "ghost", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !edits.Empty() {
		t.Fatalf("a profile that is not there asked for a write: %+v", edits)
	}
}

func TestDeleteRefusesAProfileAnotherOneExtends(t *testing.T) {
	_, err := DeleteProfile(document(), "app", []string{"web"})
	if err == nil {
		t.Fatal("a profile another one extends was deleted")
	}
	var extended *Extended
	if !errors.As(err, &extended) || extended.Name != "app" {
		t.Fatalf("the refusal does not name the profile and its children: %v", err)
	}
}

func TestDuplicateCopiesTheProfileUnderANewName(t *testing.T) {
	doc := document()
	edits, err := Duplicate(doc, "app", "app-copy")
	if err != nil {
		t.Fatal(err)
	}
	has(t, edits.Document, "app-copy")
	if !reflect.DeepEqual(edits.Document.Profiles["app-copy"], doc.Profiles["app"]) {
		t.Fatalf("the copy differs from its source:\n%+v\n%+v", edits.Document.Profiles["app-copy"], doc.Profiles["app"])
	}
	has(t, edits.Document, "app")
}

func TestDuplicateLeavesTheDefaultAlone(t *testing.T) {
	edits, err := Duplicate(document(), "app", "app-copy")
	if err != nil {
		t.Fatal(err)
	}
	if edits.Document.Default != "app" {
		t.Fatalf("a copy made its source or itself the default: %q", edits.Document.Default)
	}
}

func TestDuplicateRefusesANameThatIsTaken(t *testing.T) {
	_, err := Duplicate(document(), "app", "web")
	if err == nil || !strings.Contains(err.Error(), `profile "web" already exists`) {
		t.Fatalf("a taken name was accepted: %v", err)
	}
}

func TestDuplicateRefusesASourceTheDocumentDoesNotHold(t *testing.T) {
	_, err := Duplicate(document(), "ghost", "g")
	if err == nil || !strings.Contains(err.Error(), `profile "ghost" not found`) {
		t.Fatalf("a source that is not there was copied: %v", err)
	}
}

// The new name is asked first: a name that is taken is refused as taken even
// when the source is not there to copy.
func TestDuplicateRefusesATakenNameBeforeAMissingSource(t *testing.T) {
	_, err := Duplicate(document(), "ghost", "web")
	if err == nil || !strings.Contains(err.Error(), `profile "web" already exists`) {
		t.Fatalf("a taken name was not refused first: %v", err)
	}
}

// A profile the document does not hold is reported as such, so a caller that
// knows the other layers can answer with their hint instead.
func TestAMissingProfileIsToldApart(t *testing.T) {
	calls := map[string]func() error{
		"Rename":     func() error { _, err := Rename(document(), "ghost", "g", nil); return err },
		"Duplicate":  func() error { _, err := Duplicate(document(), "ghost", "g"); return err },
		"SetDefault": func() error { _, err := SetDefault(document(), "ghost"); return err },
	}
	for name, call := range calls {
		err := call()
		var missing *Missing
		if !errors.As(err, &missing) {
			t.Fatalf("%s: a missing profile is not told apart: %v", name, err)
		}
		if missing.Name != "ghost" || err.Error() != `profile "ghost" not found` {
			t.Fatalf("%s: the refusal names the wrong profile or changed its text: %+v, %q", name, missing, err.Error())
		}
	}
}

func TestDuplicateRefusesANameThatIsNotAName(t *testing.T) {
	_, err := Duplicate(document(), "app", "not a name")
	if err == nil || !strings.Contains(err.Error(), "invalid profile name") {
		t.Fatalf("an invalid name was accepted: %v", err)
	}
}

func TestSetDefaultNamesAProfileTheDocumentHolds(t *testing.T) {
	edits, err := SetDefault(document(), "web")
	if err != nil {
		t.Fatal(err)
	}
	if edits.Document.Default != "web" {
		t.Fatalf("the document after the write does not name the profile: %q", edits.Document.Default)
	}
}

func TestSetDefaultRefusesAProfileTheDocumentDoesNotHold(t *testing.T) {
	_, err := SetDefault(document(), "ghost")
	if err == nil || !strings.Contains(err.Error(), `profile "ghost" not found`) {
		t.Fatalf("a profile that is not there became the default: %v", err)
	}
}

func TestSetDefaultToTheDefaultThatIsAlreadySetHasNothingToWrite(t *testing.T) {
	edits, err := SetDefault(document(), "app")
	if err != nil {
		t.Fatal(err)
	}
	if !edits.Empty() {
		t.Fatalf("the default was already this profile and a write was asked: %+v", edits)
	}
}

func TestClearDefaultRemovesTheDefault(t *testing.T) {
	edits, err := ClearDefault(document())
	if err != nil {
		t.Fatal(err)
	}
	if edits.Document.Default != "" {
		t.Fatalf("the document after the write still names a default: %q", edits.Document.Default)
	}
	has(t, edits.Document, "app")
}

func TestClearDefaultOfADocumentWithoutOneHasNothingToWrite(t *testing.T) {
	doc := document()
	doc.Default = ""
	edits, err := ClearDefault(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !edits.Empty() {
		t.Fatalf("there was no default and a write was asked: %+v", edits)
	}
}

// fullDocument is a document whose profiles hold every field a profile has,
// so a result that shares any of them with the document handed in is seen.
func fullDocument() model.Document {
	doc := document()
	app := doc.Profiles["app"]
	app.Unset = []string{"LEGACY"}
	app.Requires = []model.Requirement{{Name: "TOKEN", Secret: true}}
	app.Description = "the application"
	doc.Profiles["app"] = app
	return doc
}

// changeEverything changes on the result every slice and map a profile holds.
// A result that shares one of them with the document handed in changes it too.
func changeEverything(doc model.Document) {
	for _, name := range profileNames(doc) {
		profile := doc.Profiles[name]
		if len(profile.Extends) > 0 {
			profile.Extends[0] = "changed"
		}
		if len(profile.Unset) > 0 {
			profile.Unset[0] = "CHANGED"
		}
		if len(profile.Requires) > 0 {
			profile.Requires[0].Secret = !profile.Requires[0].Secret
		}
		if k := profile.Env.Keys(); len(k) > 0 {
			entry, _ := profile.Env.Get(k[0])
			entry.Value = "changed"
			profile.Env.Set(k[0], entry)
		}
		doc.Profiles[name] = profile
	}
}

// untouched fails when doc no longer holds what the document it was built
// from holds.
func untouched(t *testing.T, doc model.Document) {
	t.Helper()
	want := fullDocument()
	if !reflect.DeepEqual(doc, want) {
		t.Fatalf("the document handed in was changed by a change to the result:\ngot  %+v\nwant %+v", doc, want)
	}
}

func TestRenameSharesNothingWithTheDocumentHandedIn(t *testing.T) {
	doc := fullDocument()
	edits, err := Rename(doc, "base", "origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	changeEverything(edits.Document)
	untouched(t, doc)
}

func TestDeleteSharesNothingWithTheDocumentHandedIn(t *testing.T) {
	doc := fullDocument()
	edits, err := DeleteProfile(doc, "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	changeEverything(edits.Document)
	untouched(t, doc)
}

func TestDuplicateSharesNothingWithTheDocumentHandedIn(t *testing.T) {
	doc := fullDocument()
	edits, err := Duplicate(doc, "app", "app-copy")
	if err != nil {
		t.Fatal(err)
	}
	changeEverything(edits.Document)
	untouched(t, doc)
}

func TestSetDefaultSharesNothingWithTheDocumentHandedIn(t *testing.T) {
	doc := fullDocument()
	edits, err := SetDefault(doc, "web")
	if err != nil {
		t.Fatal(err)
	}
	changeEverything(edits.Document)
	untouched(t, doc)
}

func TestClearDefaultSharesNothingWithTheDocumentHandedIn(t *testing.T) {
	doc := fullDocument()
	edits, err := ClearDefault(doc)
	if err != nil {
		t.Fatal(err)
	}
	changeEverything(edits.Document)
	untouched(t, doc)
}
