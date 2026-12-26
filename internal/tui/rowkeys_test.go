package tui

import (
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/ui"
)

// rowActOf builds the screen seams a row hotkey asks: a confirm that answers
// answer (and records the question) and a refusal sink that fails the test.
func rowActOf(t *testing.T, answer bool, asked *string) rowAct {
	t.Helper()
	return rowAct{
		confirm: func(q string, _ bool) (bool, error) {
			if asked != nil {
				*asked = q
			}
			return answer, nil
		},
		refuse: func(err error) { t.Fatalf("no refusal expected, got %v", err) },
	}
}

func TestRowHotkeyDeleteDropsTheOwnVar(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1", "B": "2"}}, nil, false)
	if handled := applyRowHotkey(&s, stageOf(config.Config{}), "d", "own", "A", nil, rowActOf(t, false, nil)); !handled {
		t.Fatal("d must be handled as a row action")
	}
	if _, ok := s.find("A"); ok {
		t.Fatalf("A survived the delete: %+v", s.entries())
	}
	if _, ok := s.find("B"); !ok {
		t.Fatal("d must delete only the cursor row")
	}
}

func TestRowHotkeyDeleteLeavesTheFenceAndSaysSo(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}, Unset: config.Unsets{"A"}}, nil, false)
	out := captureStdout(t, func() {
		applyRowHotkey(&s, stageOf(config.Config{}), "d", "own", "A", nil, rowActOf(t, false, nil))
	})
	if want := "  A deleted but its unset fence stands — lift it under Manage unsets\n"; out != want {
		t.Fatalf("printed = %q, want %q", out, want)
	}
	if _, ok := s.find("A"); ok {
		t.Fatal("the variable must be gone")
	}
	if !envname.MatchesAny(s.unset(), "A") {
		t.Fatalf("the fence must stand: %v", s.unset())
	}
}

func TestRowHotkeyDeleteIgnoresAnInheritedRow(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	act := rowAct{
		confirm: func(string, bool) (bool, error) { t.Fatal("an inherited row asks nothing"); return false, nil },
		refuse:  func(err error) { t.Fatalf("no refusal expected, got %v", err) },
	}
	if handled := applyRowHotkey(&s, stageOf(config.Config{}), "d", "inherited", "GH", []ui.EnvEntry{{Key: "GH", Value: "v"}}, act); !handled {
		t.Fatal("d on an inherited row is still a row action")
	}
	if len(s.entries()) != 1 {
		t.Fatalf("an inherited row must not touch the own entries: %+v", s.entries())
	}
}

func TestRowHotkeyMarkTogglesAnOwnEntry(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	act := rowActOf(t, false, nil)
	applyRowHotkey(&s, stageOf(config.Config{}), "~", "own", "A", nil, act)
	if e, _ := s.find("A"); !e.Secret || e.Value != "1" {
		t.Fatalf("first ~ = %+v, want the mark on with the value kept", e)
	}
	applyRowHotkey(&s, stageOf(config.Config{}), "~", "own", "A", nil, act)
	if e, _ := s.find("A"); e.Secret {
		t.Fatalf("second ~ = %+v, want the mark off", e)
	}
}

func TestRowHotkeyMarkTakesOverAnInheritedRow(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	inherited := []ui.EnvEntry{{Key: "GH_TOKEN", Value: "from-base"}}
	act := rowActOf(t, false, nil)
	applyRowHotkey(&s, stageOf(config.Config{}), "~", "inherited", "GH_TOKEN", inherited, act)
	e, ok := s.find("GH_TOKEN")
	if !ok || !e.Secret || e.Value != "from-base" {
		t.Fatalf("~ on an unmarked inherited row = %+v, want an own marked entry carrying the inherited value", e)
	}
	// The row is the profile's own now, so the next ~ is the own toggle.
	applyRowHotkey(&s, stageOf(config.Config{}), "~", "own", "GH_TOKEN", nil, act)
	if e, _ := s.find("GH_TOKEN"); e.Secret || e.Value != "from-base" {
		t.Fatalf("~ on the own entry = %+v, want the mark off and the value kept", e)
	}

	// A parent's mark is taken over plain: the own entry shadows the inherited
	// mark instead of carrying it.
	marked := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	inheritedMarked := []ui.EnvEntry{{Key: "GH_TOKEN", Value: "from-base", Secret: true}}
	applyRowHotkey(&marked, stageOf(config.Config{}), "~", "inherited", "GH_TOKEN", inheritedMarked, act)
	if e, ok := marked.find("GH_TOKEN"); !ok || e.Secret || e.Value != "from-base" {
		t.Fatalf("~ on a marked inherited row = %+v, want an own unmarked entry carrying the inherited value", e)
	}
}

func TestRowHotkeyMarkSkipsADegradedInheritedRow(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	inherited := []ui.EnvEntry{{Key: "REMOTE_SECRET", Value: DegradedValue("wrong key (remote)"), Secret: true}}
	out := captureStdout(t, func() {
		applyRowHotkey(&s, stageOf(config.Config{}), "~", "inherited", "REMOTE_SECRET", inherited, rowActOf(t, false, nil))
	})
	if want := "  " + cannotDecryptNote + "\n"; out != want {
		t.Fatalf("printed = %q, want %q", out, want)
	}
	if _, ok := s.find("REMOTE_SECRET"); ok {
		t.Fatalf("a degraded note must not become a value: %+v", s.entries())
	}
}

func TestRowHotkeyFenceTogglesAnInheritedRow(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"OWN": "x"}}, nil, false)
	inherited := []ui.EnvEntry{{Key: "GH", Value: "v"}}
	act := rowAct{
		confirm: func(string, bool) (bool, error) { t.Fatal("an inherited fence asks nothing"); return false, nil },
		refuse:  func(err error) { t.Fatalf("no refusal expected, got %v", err) },
	}
	applyRowHotkey(&s, stageOf(config.Config{}), "u", "inherited", "GH", inherited, act)
	if !envname.MatchesAny(s.unset(), "GH") {
		t.Fatalf("u must fence the inherited key: %v", s.unset())
	}
	applyRowHotkey(&s, stageOf(config.Config{}), "u", "inherited", "GH", inherited, act)
	if envname.MatchesAny(s.unset(), "GH") {
		t.Fatalf("a second u must lift the fence: %v", s.unset())
	}
}

func TestRowHotkeyFenceOnAnOwnVarAsksBeforeDroppingIt(t *testing.T) {
	const question = "Profile also defines A, and a profile cannot both set and unset a key. Delete the variable to keep the unset?"
	for _, tc := range []struct {
		name      string
		answer    bool
		wantFence bool
		wantOwn   bool
	}{
		{"yes drops the var and keeps the fence", true, true, false},
		{"no leaves both alone", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
			var asked string
			applyRowHotkey(&s, stageOf(config.Config{}), "u", "own", "A", nil, rowActOf(t, tc.answer, &asked))
			if asked != question {
				t.Fatalf("question = %q, want %q", asked, question)
			}
			if got := envname.MatchesAny(s.unset(), "A"); got != tc.wantFence {
				t.Fatalf("fenced = %v, want %v (unset %v)", got, tc.wantFence, s.unset())
			}
			if _, ok := s.find("A"); ok != tc.wantOwn {
				t.Fatalf("own entry present = %v, want %v (%+v)", ok, tc.wantOwn, s.entries())
			}
		})
	}
}

func TestRowHotkeyFenceOwnStandsDownWhenTheQuestionIsAbandoned(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	act := rowAct{
		confirm: func(string, bool) (bool, error) { return false, ui.ErrCanceled },
		refuse:  func(err error) { t.Fatalf("no refusal expected, got %v", err) },
	}
	applyRowHotkey(&s, stageOf(config.Config{}), "u", "own", "A", nil, act)
	if envname.MatchesAny(s.unset(), "A") {
		t.Fatalf("a cancelled question must not fence: %v", s.unset())
	}
	if _, ok := s.find("A"); !ok {
		t.Fatal("a cancelled question must not delete the variable")
	}
}

func TestRowHotkeyEditFallsThroughToTheCard(t *testing.T) {
	s := plainState(t, "p", config.Profile{Env: map[string]string{"A": "1"}}, nil, false)
	if handled := applyRowHotkey(&s, stageOf(config.Config{}), "e", "own", "A", nil, rowActOf(t, false, nil)); handled {
		t.Fatal("e must fall through to the ordinary edit dispatch")
	}
}

func TestMenuOptionsOfferRowKeys(t *testing.T) {
	s := plainState(t, "p", config.Profile{
		Env:    map[string]string{"PLAIN": "v", "MARKED": "s"},
		Marked: map[string]bool{"MARKED": true},
		Unset:  config.Unsets{"INHERITED_FENCED"},
	}, nil, false)
	inherited := []ui.EnvEntry{
		{Key: "INHERITED_PLAIN", Value: "v"},
		{Key: "INHERITED_FENCED", Value: "v"},
	}
	opts := s.menuOptions(inherited, nil)

	for _, tc := range []struct {
		value string
		keys  string
		hint  string
	}{
		{"PLAIN", "e,d,~,u", "enter/e edit · d delete · ~ mark · u fence"},
		{"MARKED", "e,d,~,u", "enter/e edit · d delete · ~ unmark · u fence"},
		{"inherited:INHERITED_PLAIN", "e,~,u", "enter/e edit · ~ mark · u fence"},
		{"inherited:INHERITED_FENCED", "e,~,u", "enter/e edit · ~ mark · u unfence"},
	} {
		row := findOption(t, opts, tc.value)
		if got := hotkeyKeys(row); got != tc.keys {
			t.Fatalf("%s hotkeys = %q, want %q", tc.value, got, tc.keys)
		}
		if row.Hint != tc.hint {
			t.Fatalf("%s hint = %q, want %q", tc.value, row.Hint, tc.hint)
		}
	}
	for _, action := range []string{actionAdd, actionExtends, actionSecrets, actionDone} {
		row := findOption(t, opts, action)
		if len(row.Hotkeys) != 0 || row.Hint != "" {
			t.Fatalf("action row %s carries row keys: %+v", action, row)
		}
	}
}

func hotkeyKeys(o ui.Option) string {
	parts := make([]string, 0, len(o.Hotkeys))
	for _, h := range o.Hotkeys {
		parts = append(parts, h.Key)
	}
	return strings.Join(parts, ",")
}
