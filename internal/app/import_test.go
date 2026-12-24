package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/dotenv"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/model/change"
	"github.com/neiromaster/enver/internal/resolve"
)

// TestImportEnvMergeAndReplaceSummary pins the app-level import seam: merge
// overrides same-named keys and reports the mode, replace wipes the profile's
// own env first and reports the removals.
func TestImportEnvMergeAndReplaceSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := "profiles:\n  a:\n    env:\n      A: old\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r := strings.NewReader("A=new\nB=2\n")
	summary, err := ImportEnv(r, path, "a", "", ImportOptions{})
	if err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	if !strings.Contains(summary, `imported 2 vars into "a" — merge`) {
		t.Fatalf("summary = %q", summary)
	}
	got, err := config.LoadFile(path)
	if err != nil || got.Profiles["a"].Env["A"] != "new" || got.Profiles["a"].Env["B"] != "2" {
		t.Fatalf("post-merge env = %v, %v", got.Profiles["a"].Env, err)
	}

	r = strings.NewReader("C=3\n")
	summary, err = ImportEnv(r, path, "a", "", ImportOptions{Replace: true, Force: true})
	if err != nil {
		t.Fatalf("ImportEnv replace: %v", err)
	}
	if !strings.Contains(summary, "replaced") {
		t.Fatalf("summary = %q", summary)
	}
}

// globalParentOnly marks GH_TOKEN in a parent no target profile extends.
const globalParentOnly = "profiles:\n  base:\n    env:\n      ~GH_TOKEN: parent\n"

// TestImportSummaryPlaintextHint pins the summary's closing hint: an import
// never seals, so it must say the values landed as plaintext and name both
// ways to protect them — marking the keys, or sealing the whole profile. The
// commands are spelled by the shell, which alone knows the flags of the
// session; without it they are spelled bare, and never in quotes, so each is
// ready to copy.
func TestImportSummaryPlaintextHint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, "profiles:\n  p:\n    env:\n      A: old\n")
	summary, err := ImportEnv(strings.NewReader("A=1\n"), path, "p", "", ImportOptions{})
	if err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	for _, want := range []string{
		"Imported values are stored in plaintext",
		"(enver edit p Secrets menu, or `~KEY` in the config file), or seal the whole profile with enver encrypt p --all.",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary must mention %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "`enver ") {
		t.Fatalf("a command is printed ready to copy, with no quotes around it:\n%s", summary)
	}
	if strings.Contains(summary, "Run `enver encrypt p` to encrypt secrets.") {
		t.Fatalf("summary must not send the reader to a command that seals nothing:\n%s", summary)
	}
}

// TestImportSummarySpellsCommandsThroughTheShell: a run started with a flag
// that names the config suggests commands that see the same config; the
// shell's builder puts the flag in, once, right after the verb.
func TestImportSummarySpellsCommandsThroughTheShell(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, "profiles:\n  p:\n    env:\n      A: old\n")
	var calls [][]string
	summary, err := ImportEnv(strings.NewReader("A=1\n"), path, "p", "", ImportOptions{
		Command: func(verb string, args ...string) string {
			calls = append(calls, append([]string{verb}, args...))
			return "enver " + verb + " --config c.yaml " + strings.Join(args, " ")
		},
	})
	if err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	want := "(enver edit --config c.yaml p Secrets menu, or `~KEY` in the config file), or seal the whole profile with enver encrypt --config c.yaml p --all."
	if !strings.Contains(summary, want) {
		t.Fatalf("summary misses %q:\n%s", want, summary)
	}
	if len(calls) != 2 || strings.Join(calls[0], " ") != "edit p" || strings.Join(calls[1], " ") != "encrypt p --all" {
		t.Fatalf("the commands handed to the shell = %q, want edit p and encrypt p --all", calls)
	}
}

// globalWithParent also gives work the extends only the merged view can see, so
// the target file on its own knows nothing of the marking parent.
const globalWithParent = globalParentOnly + "  work:\n    extends: base\n"

// TestImportEnvKeepsInheritedMark pins the cross-layer case: the parent that
// marks GH_TOKEN lives in the other layer, so the writer rewriting this file
// cannot see it. The merged view decides the mark — inherited where the profile
// defines no entry of its own, defeated by an own unmarked entry, and still
// inherited by --replace when the profile keeps the extends.
func TestImportEnvKeepsInheritedMark(t *testing.T) {
	tests := []struct {
		name       string
		global     string
		target     string
		replace    bool
		wantMarked bool
	}{
		{
			name:       "inherited mark",
			global:     globalWithParent,
			target:     "profiles:\n  work:\n    env:\n      OTHER: x\n",
			wantMarked: true,
		},
		{
			name:       "own unmarked entry wins",
			global:     globalWithParent,
			target:     "profiles:\n  work:\n    env:\n      GH_TOKEN: old\n",
			wantMarked: false,
		},
		{
			name:       "replace keeps an extends the target declares",
			global:     globalParentOnly,
			target:     "profiles:\n  work:\n    extends: base\n    env:\n      OTHER: x\n",
			replace:    true,
			wantMarked: true,
		},
		{
			// The target file declares no extends of its own, so nothing in it
			// would keep the parent alive: the mark survives only because the
			// other layer still declares that parent after the rewrite.
			name:       "replace keeps the extends only the other layer declares",
			global:     globalWithParent,
			target:     "profiles:\n  work:\n    env:\n      OTHER: x\n",
			replace:    true,
			wantMarked: true,
		},
		{
			// The replace wipes the fence, so the key comes back into the
			// resolved env and with it the parent's mark.
			name:       "replace clears a fence over the inherited key",
			global:     globalWithParent,
			target:     "profiles:\n  work:\n    extends: base\n    unset: [GH_TOKEN]\n    env:\n      OTHER: x\n",
			replace:    true,
			wantMarked: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			globalPath := filepath.Join(dir, "global.yaml")
			targetPath := filepath.Join(dir, ".enver.yaml")
			writeFile(t, globalPath, tt.global)
			writeFile(t, targetPath, tt.target)

			if _, err := ImportEnv(strings.NewReader("GH_TOKEN=new\n"), targetPath, "work", "", ImportOptions{
				Replace: tt.replace,
				Force:   true,
				View:    viewOfFiles(t, resolve.Global, globalPath, resolve.Local, targetPath),
				Target:  resolve.Local,
			}); err != nil {
				t.Fatalf("ImportEnv: %v", err)
			}

			got, err := config.LoadFile(targetPath)
			if err != nil {
				t.Fatal(err)
			}
			if v := got.Profiles["work"].Env["GH_TOKEN"]; v != "new" {
				t.Fatalf("GH_TOKEN = %q, want new", v)
			}
			if marked := got.Profiles["work"].Marked["GH_TOKEN"]; marked != tt.wantMarked {
				t.Fatalf("GH_TOKEN marked = %t, want %t (%#v)", marked, tt.wantMarked, got.Profiles["work"].Marked)
			}
			data, err := os.ReadFile(targetPath)
			if err != nil {
				t.Fatal(err)
			}
			// The imported line carries the value new, so this pins the spelling
			// of the written entry rather than some parent's mark of its own.
			if wroteMarked := strings.Contains(string(data), "~GH_TOKEN: new"); wroteMarked != tt.wantMarked {
				t.Fatalf("file writes the mark = %t, want %t:\n%s", wroteMarked, tt.wantMarked, data)
			}
		})
	}
}

// TestImportEnvFoldsUnderStack pins the stack a write into the global layer is
// read against: the target's copies sit over the remote's, so a nearer copy
// wins a shared key's value and mark, and a remote unset strips the key it
// names from the parent below it.
func TestImportEnvFoldsUnderStack(t *testing.T) {
	tests := []struct {
		name       string
		target     string
		under      string
		wantMarked bool
	}{
		{
			name:       "a remote parent supplies the mark",
			target:     "profiles:\n  work:\n    extends: [marked]\n",
			under:      "profiles:\n  marked:\n    env:\n      ~GH_TOKEN: m\n",
			wantMarked: true,
		},
		{
			name:       "the target's own entry outranks the remote parent",
			target:     "profiles:\n  marked:\n    env:\n      GH_TOKEN: plain\n  work:\n    extends: [marked]\n",
			under:      "profiles:\n  marked:\n    env:\n      ~GH_TOKEN: m\n",
			wantMarked: false,
		},
		{
			name:       "a remote fence strips the key it fences",
			target:     "profiles:\n  work:\n    extends: [fenced]\n",
			under:      "profiles:\n  seed:\n    env:\n      ~GH_TOKEN: m\n  fenced:\n    extends: seed\n    unset: [GH_TOKEN]\n",
			wantMarked: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			targetPath := filepath.Join(dir, "global.yaml")
			underPath := filepath.Join(dir, "remote.yaml")
			writeFile(t, targetPath, tt.target)
			writeFile(t, underPath, tt.under)

			if _, err := ImportEnv(strings.NewReader("GH_TOKEN=new\n"), targetPath, "work", "", ImportOptions{
				Force:  true,
				View:   viewOfFiles(t, resolve.Remote, underPath, resolve.Global, targetPath),
				Target: resolve.Global,
			}); err != nil {
				t.Fatalf("ImportEnv: %v", err)
			}

			got, err := config.LoadFile(targetPath)
			if err != nil {
				t.Fatal(err)
			}
			if v := got.Profiles["work"].Env["GH_TOKEN"]; v != "new" {
				t.Fatalf("GH_TOKEN = %q, want new", v)
			}
			if marked := got.Profiles["work"].Marked["GH_TOKEN"]; marked != tt.wantMarked {
				t.Fatalf("GH_TOKEN marked = %t, want %t (%#v)", marked, tt.wantMarked, got.Profiles["work"].Marked)
			}
			data, err := os.ReadFile(targetPath)
			if err != nil {
				t.Fatal(err)
			}
			// The imported line carries the value new, so this pins the spelling
			// of the written entry rather than some parent's mark of its own.
			if wroteMarked := strings.Contains(string(data), "~GH_TOKEN: new"); wroteMarked != tt.wantMarked {
				t.Fatalf("file writes the mark = %t, want %t:\n%s", wroteMarked, tt.wantMarked, data)
			}
		})
	}
}

// TestImportEnvNilConfigKeepsWriterFallback pins the nil-Config contract: a
// caller without a merged view hands the writer no marks at all, so the
// writer's own in-file chain still supplies an inherited mark — unchanged
// behavior for every caller that has no view to offer.
func TestImportEnvNilConfigKeepsWriterFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, "profiles:\n  base:\n    env:\n      ~GH_TOKEN: parent\n  work:\n    extends: base\n")
	if _, err := ImportEnv(strings.NewReader("GH_TOKEN=new\n"), path, "work", "", ImportOptions{}); err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}
	got, err := config.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Profiles["work"].Marked["GH_TOKEN"] {
		t.Fatalf("the writer's in-file chain must still mark the key: %#v", got.Profiles["work"])
	}
}

// writeFile seeds a config file a test reads back.
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSkippedLineNote pins the import appendix: the singular noun at one
// skip, the full line list at two, and the cap-at-3 fold with a remaining
// count beyond that.
func TestSkippedLineNote(t *testing.T) {
	skips := func(n int) []dotenv.Skip {
		out := make([]dotenv.Skip, n)
		for i := range out {
			out[i] = dotenv.Skip{Line: i + 1, Reason: "test"}
		}
		return out
	}
	tests := []struct {
		name string
		n    int
		want string // exact note; empty when only the fold is pinned
		fold string // remaining-count marker; "" when nothing may fold
	}{
		{name: "one skip is singular", n: 1, want: "\nskipped 1 line: line 1 (test)\n"},
		{name: "two skips list both", n: 2, want: "\nskipped 2 lines: line 1 (test), line 2 (test)\n"},
		{name: "four skips fold one", n: 4, fold: "… 1 more"},
		{name: "five skips fold two", n: 5, fold: "… 2 more"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := skippedLineNote(skips(tt.n))
			if tt.want != "" && got != tt.want {
				t.Fatalf("skippedLineNote(%d skips) = %q, want %q", tt.n, got, tt.want)
			}
			prefix := fmt.Sprintf("\nskipped %d line", tt.n)
			if tt.n != 1 {
				prefix += "s"
			}
			if !strings.HasPrefix(got, prefix+": ") {
				t.Fatalf("skippedLineNote(%d skips) = %q, want prefix %q", tt.n, got, prefix+": ")
			}
			if hasFold := strings.Contains(got, "… "); hasFold != (tt.fold != "") {
				t.Fatalf("skippedLineNote(%d skips) = %q, fold marker present = %t", tt.n, got, hasFold)
			}
			if tt.fold != "" {
				if !strings.Contains(got, tt.fold) {
					t.Fatalf("skippedLineNote(%d skips) = %q, want fold marker %q", tt.n, got, tt.fold)
				}
				if strings.Contains(got, fmt.Sprintf("line %d (test)", tt.n)) {
					t.Fatalf("skippedLineNote(%d skips) = %q, want the last line folded away", tt.n, got)
				}
			}
		})
	}
}

// TestImportSummaryNamesTheRemoteBase pins the note a remote-provided name
// gets: the import writes a patch copy whose other keys keep flowing from the
// record, which the diff lines alone do not say.
func TestImportSummaryNamesTheRemoteBase(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	summary, err := ImportEnv(strings.NewReader("A=1\n"), cfgPath, "llm/base", "", ImportOptions{RemoteBase: "llm"})
	if err != nil {
		t.Fatal(err)
	}
	const want = `→ patches remote "llm": its content stays the base, these keys override it`
	if !strings.Contains(summary, want) {
		t.Errorf("summary lacks the remote note:\n%s", summary)
	}
	if i, j := strings.Index(summary, "imported"), strings.Index(summary, want); j < i {
		t.Errorf("the note must follow the import line:\n%s", summary)
	}
	summary, err = ImportEnv(strings.NewReader("A=1\n"), cfgPath, "plain", "", ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(summary, "patches remote") {
		t.Errorf("a local profile must not get the note:\n%s", summary)
	}
}

// TestImportAsksThePlanWithWhatItIsAboutToWrite pins the seam to the change
// set: the import hands the plan the changes it is about to make, in order —
// the parents first when --extends sets them, then a variable per imported
// key, with the comment its line carries — and asks once, before the file
// changes.
func TestImportAsksThePlanWithWhatItIsAboutToWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, "profiles:\n  a:\n    env:\n      A: old\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var asked [][]change.Change
	plan := func(changes []change.Change) ([]string, error) {
		asked = append(asked, changes)
		onDisk, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(onDisk) != string(before) {
			t.Errorf("the plan is asked after the file changed:\n%s", onDisk)
		}
		return nil, nil
	}

	if _, err := ImportEnv(strings.NewReader("# the port\nPORT=8080\nA=new\n"), path, "a", "base,other", ImportOptions{Plan: plan}); err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}

	if len(asked) != 1 {
		t.Fatalf("the plan is asked %d times, want once", len(asked))
	}
	got := asked[0]
	if len(got) != 3 {
		t.Fatalf("the plan is handed %d changes, want 3: %#v", len(got), got)
	}
	parents, ok := got[0].(change.SetExtends)
	if !ok || len(parents.Parents) != 2 || parents.Parents[0] != "base" || parents.Parents[1] != "other" {
		t.Fatalf("the first change = %#v, want the parents base, other", got[0])
	}
	if port, ok := got[1].(change.SetVar); !ok || port != (change.SetVar{Key: "PORT", Value: "8080", Comment: "the port"}) {
		t.Fatalf("the second change = %#v, want PORT with its comment", got[1])
	}
	if a, ok := got[2].(change.SetVar); !ok || a != (change.SetVar{Key: "A", Value: "new"}) {
		t.Fatalf("the third change = %#v, want A", got[2])
	}
}

// TestImportHandsThePlanTheFencesARelaceLifts: a --replace drops the unset
// list like the profile's own env. The plan is told so, ahead of the keys,
// because whether a key is new is judged on the profile as the write leaves
// it — and only a fence that stands could be lifted by a key.
func TestImportHandsThePlanTheFencesARelaceLifts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, "profiles:\n  a:\n    unset: [Y, X]\n    env:\n      A: old\n")
	var asked []change.Change
	plan := func(changes []change.Change) ([]string, error) {
		asked = changes
		return []string{"Y"}, nil
	}

	if _, err := ImportEnv(strings.NewReader("X=1\n"), path, "a", "", ImportOptions{Replace: true, Force: true, Plan: plan}); err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}

	if len(asked) != 3 {
		t.Fatalf("the plan is handed %d changes, want the two fences and the key: %#v", len(asked), asked)
	}
	if u, ok := asked[0].(change.Unfence); !ok || u != (change.Unfence{Key: "Y"}) {
		t.Fatalf("the first change = %#v, want the fence Y lifted", asked[0])
	}
	if u, ok := asked[1].(change.Unfence); !ok || u != (change.Unfence{Key: "X"}) {
		t.Fatalf("the second change = %#v, want the fence X lifted", asked[1])
	}
	if v, ok := asked[2].(change.SetVar); !ok || v != (change.SetVar{Key: "X", Value: "1"}) {
		t.Fatalf("the third change = %#v, want X", asked[2])
	}
}

// TestImportHandsThePlanNoFenceOnAMerge: a merge keeps the unset list, so the
// plan is told about no fence. A key that is imported lifts the fence of that
// key by itself; a fence of a key the import leaves out stands, and is not
// the plan's to lift.
func TestImportHandsThePlanNoFenceOnAMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, "profiles:\n  a:\n    unset: [Y, X]\n    env:\n      A: old\n")
	var asked []change.Change
	plan := func(changes []change.Change) ([]string, error) {
		asked = changes
		return []string{"X"}, nil
	}

	if _, err := ImportEnv(strings.NewReader("X=1\n"), path, "a", "", ImportOptions{Plan: plan}); err != nil {
		t.Fatalf("ImportEnv: %v", err)
	}

	if len(asked) != 1 {
		t.Fatalf("the plan is handed %d changes, want the imported key alone: %#v", len(asked), asked)
	}
	if v, ok := asked[0].(change.SetVar); !ok || v != (change.SetVar{Key: "X", Value: "1"}) {
		t.Fatalf("the change = %#v, want X", asked[0])
	}
}

// TestImportStopsAtThePlansRefusal: a refusal of the plan is the import's
// own. Nothing is written and nothing is asked: not the --replace
// confirmation, which would be about a write that cannot happen.
func TestImportStopsAtThePlansRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, "profiles:\n  a:\n    env:\n      A: old\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	refusal := errors.New("cannot set B in a")
	plan := func([]change.Change) ([]string, error) { return nil, refusal }
	confirm := func(string, bool) (bool, error) {
		t.Error("the confirmation is asked although the plan refused")
		return true, nil
	}

	summary, err := ImportEnv(strings.NewReader("B=2\n"), path, "a", "", ImportOptions{Replace: true, Plan: plan, Confirm: confirm})

	if !errors.Is(err, refusal) {
		t.Fatalf("err = %v, want the plan's refusal", err)
	}
	if summary != "" {
		t.Fatalf("a refused import returns a summary: %q", summary)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(before) {
		t.Fatalf("the refused import changed the file:\n%s (%v)", got, err)
	}
}

// TestImportNotesTheFencesThePlanNames pins that the lifted-fence notes come
// from the plan, in its order, and only on a merge: a --replace clears the
// unset list on purpose, and its confirmation already named what goes.
func TestImportNotesTheFencesThePlanNames(t *testing.T) {
	tests := []struct {
		name    string
		replace bool
		want    string
	}{
		{name: "a merge", want: "  unset Z lifted: a profile cannot both set and unset a key\n  unset X lifted: a profile cannot both set and unset a key\n"},
		{name: "a replace", replace: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			writeFile(t, path, "profiles:\n  a:\n    env:\n      A: old\n")
			plan := func([]change.Change) ([]string, error) { return []string{"Z", "X"}, nil }

			summary, err := ImportEnv(strings.NewReader("B=2\n"), path, "a", "", ImportOptions{Replace: tt.replace, Force: true, Plan: plan})
			if err != nil {
				t.Fatalf("ImportEnv: %v", err)
			}

			const notice = "or seal the whole profile with enver encrypt a --all.\n"
			at := strings.Index(summary, notice)
			if at < 0 {
				t.Fatalf("the summary must carry the plaintext notice, got: %q", summary)
			}
			if rest := summary[at+len(notice):]; rest != tt.want {
				t.Fatalf("after the notice = %q, want %q", rest, tt.want)
			}
		})
	}
}

// viewOfFiles stacks the files of a two-layer view, the lower first, each as
// a layer of the kind it is paired with.
func viewOfFiles(t *testing.T, lowerKind resolve.LayerKind, lower string, upperKind resolve.LayerKind, upper string) config.StackView {
	t.Helper()
	var stack resolve.Stack
	for _, l := range []struct {
		kind resolve.LayerKind
		path string
	}{{lowerKind, lower}, {upperKind, upper}} {
		data, err := os.ReadFile(l.path)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := model.Decode(data, l.path)
		if err != nil {
			t.Fatal(err)
		}
		stack = append(stack, resolve.Layer{Kind: l.kind, Doc: doc, Path: l.path})
	}
	return config.StackView{Stack: stack}
}
