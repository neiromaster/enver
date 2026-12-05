package app

import (
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/remote/project"
	"github.com/neiromaster/enver/internal/resolve"
)

// stackOf builds the view a write into the local layer reads: one record's
// content projected under "llm", then the global file, then the local file.
func stackOf(t *testing.T, remote string, global, local config.Config) config.StackView {
	t.Helper()
	doc, err := model.DecodeRemote([]byte(remote), "remote")
	if err != nil {
		t.Fatal(err)
	}
	projected, err := project.Document(doc, "llm")
	if err != nil {
		t.Fatal(err)
	}
	return config.StackView{Stack: resolve.Stack{
		{Kind: resolve.Remote, Record: "llm", Doc: projected},
		{Kind: resolve.Global, Doc: global.Model()},
		{Kind: resolve.Local, Doc: local.Model()},
	}}
}

// TestWriteMarksRemoteUnderStack pins the write-side mark rule across three
// layers: a mark a remote's content supplies reaches a patch written into the
// user layer, the same-name copy of a remote profile keeps it, and a nearer
// unmarked mention still clears it — nearest mention wins, not "remote always
// loses" and not "any mention marks".
func TestWriteMarksRemoteUnderStack(t *testing.T) {
	const remote = "profiles:\n  base:\n    env:\n      ~GH_TOKEN: remote-secret\n      PLAIN: remote\n"
	keys := []string{"GH_TOKEN", "PLAIN"}

	query := WriteQuery{
		View:    stackOf(t, remote, config.Config{}, config.Config{}),
		Target:  resolve.Local,
		Name:    "work",
		Extends: config.Extends{"llm/base"},
		Keys:    keys,
	}
	marks := WriteMarks(query)
	if !marks["GH_TOKEN"] {
		t.Fatalf("a mark inherited from remote content must reach the write: %#v", marks)
	}
	if marks["PLAIN"] {
		t.Fatalf("a key nothing marks must stay plain: %#v", marks)
	}

	// The patch bootstrap case: the user's copy of a remote profile declares the
	// key, and the remote's own copy is what marks it.
	query.Name = "llm/base"
	query.Extends = nil
	if marks := WriteMarks(query); !marks["GH_TOKEN"] {
		t.Fatalf("a patch over a marked remote profile must keep the mark: %#v", marks)
	}

	// A global copy of the same profile sits over the remote one, so its plain
	// entry is the nearer mention and clears the mark the remote set.
	query.View = stackOf(t, remote, config.Config{Profiles: map[string]config.Profile{
		"llm/base": {Env: map[string]string{"GH_TOKEN": "user"}},
	}}, config.Config{})
	if marks := WriteMarks(query); marks["GH_TOKEN"] {
		t.Fatalf("a nearer unmarked mention must clear the remote's mark: %#v", marks)
	}

	// The target's own plain entry outranks every mark beneath it.
	query.Copy = config.Profile{Env: map[string]string{"GH_TOKEN": "mine"}}
	if marks := WriteMarks(query); marks["GH_TOKEN"] {
		t.Fatalf("the target copy's own plain entry must decide: %#v", marks)
	}

	// No view means no answer: the writer keeps its own in-file fallback rather
	// than treating an unknown chain as unmarked.
	if marks := WriteMarks(WriteQuery{Name: "work", Keys: keys}); marks != nil {
		t.Fatalf("an empty view must answer nil, got %#v", marks)
	}
}

// TestWriteMarksRemoteFence pins how a remote's unset meets a mark: copies are
// read from the top down and the first mention decides, so a remote copy's
// unset strips a key its parent marks, while a user copy above it that defines
// the key decides first.
func TestWriteMarksRemoteFence(t *testing.T) {
	const remote = "profiles:\n  seed:\n    env:\n      ~GH_TOKEN: remote-secret\n  base:\n    extends: seed\n    unset: [GH_TOKEN]\n"
	query := WriteQuery{
		View:    stackOf(t, remote, config.Config{}, config.Config{}),
		Target:  resolve.Local,
		Name:    "work",
		Extends: config.Extends{"llm/base"},
		Keys:    []string{"GH_TOKEN"},
	}
	if marks := WriteMarks(query); marks["GH_TOKEN"] {
		t.Fatalf("a remote unset must strip the key it names: %#v", marks)
	}

	query.View = stackOf(t, remote, config.Config{Profiles: map[string]config.Profile{
		"llm/base": {Env: map[string]string{"GH_TOKEN": "user"}, Marked: map[string]bool{"GH_TOKEN": true}},
	}}, config.Config{})
	if marks := WriteMarks(query); !marks["GH_TOKEN"] {
		t.Fatalf("a user copy above the remote one must decide first: %#v", marks)
	}
}
