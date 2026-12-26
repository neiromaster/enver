package ui

import (
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestEnvCardBlankNameFinishes(t *testing.T) {
	m := newEnvCardModel(EnvEntry{})
	mm, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	em := mm.(*envCardModel)
	if em.cursor != 0 {
		t.Fatalf("blank name should not advance cursor, got %d", em.cursor)
	}
	if em.result().Key != "" {
		t.Fatalf("blank name should yield empty key, got %q", em.result().Key)
	}
}

func updCard(m *envCardModel, msg tea.Msg) *envCardModel {
	mm, _ := m.Update(msg)
	return mm.(*envCardModel)
}

func TestEnvCardAdvancesAndSubmits(t *testing.T) {
	m := newEnvCardModel(EnvEntry{})
	m = updCard(m, tea.KeyPressMsg{Text: "K"})          // type into name
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})   // name -> value
	m = updCard(m, tea.KeyPressMsg{Text: "V"})          // type into value
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})   // value -> comment
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // submit on last
	if !m.submitted {
		t.Fatal("enter on last field should submit")
	}
	r := m.result()
	if r.Key != "K" || r.Value != "V" {
		t.Fatalf("result = %+v, want Key=K Value=V", r)
	}
}

func TestEnvCardCancel(t *testing.T) {
	m := newEnvCardModel(EnvEntry{})
	mm, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !mm.(*envCardModel).canceled {
		t.Fatal("esc did not cancel")
	}
}

func TestEnvCardShiftTabNavigatesBack(t *testing.T) {
	m := newEnvCardModel(EnvEntry{})
	m = updCard(m, tea.KeyPressMsg{Text: "K"})        // type into name
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab}) // name -> value
	if m.cursor != 1 {
		t.Fatalf("cursor should be at value (1), got %d", m.cursor)
	}
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}) // value -> name (back)
	if m.cursor != 0 {
		t.Fatalf("shift+tab should move cursor back to 0, got %d", m.cursor)
	}
}

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripAnsi(s string) string { return ansiRe.ReplaceAllString(s, "") }

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("abc", 5); got != "abc" {
		t.Fatalf("short string should be unchanged: %q", got)
	}
	if got := truncateRunes("abcde", 5); got != "abcde" {
		t.Fatalf("exact-length string should be unchanged: %q", got)
	}
	if got := truncateRunes("abcdef", 5); got != "abcd…" {
		t.Fatalf("over-length string should truncate with ellipsis: %q", got)
	}
}

func TestNewCollectingEnvCardModelStoresPrior(t *testing.T) {
	prior := []SummaryEntry{
		{Key: "A", Value: "1", Kind: EntryAdded},
		{Key: "B", Value: "2", Kind: EntryInherited},
	}
	m := newCollectingEnvCardModel(EnvEntry{}, prior)
	if len(m.prior) != 2 {
		t.Fatalf("prior length = %d, want 2", len(m.prior))
	}
	if m.prior[1].Kind != EntryInherited {
		t.Fatalf("prior[1].Kind = %v, want EntryInherited", m.prior[1].Kind)
	}
}

func TestTermWidthPositive(t *testing.T) {
	if w := termWidth(); w < 1 {
		t.Fatalf("termWidth = %d, want >= 1", w)
	}
}

func TestRenderSummaryEmpty(t *testing.T) {
	if got := renderSummary(defaultTheme(), nil, 80); got != "" {
		t.Fatalf("nil entries should render empty, got %q", got)
	}
}

func TestRenderSummaryKindsAndHeader(t *testing.T) {
	entries := []SummaryEntry{
		{Key: "PORT", Value: "5432", Kind: EntryAdded},
		{Key: "DATABASE_URL", Value: "postgres://staging", Kind: EntryOverride},
		{Key: "API_KEY", Value: "sk-a…(len=40)", Kind: EntryInherited},
		{Key: "LOG_LEVEL", Value: "info", Kind: EntryInherited},
	}
	got := stripAnsi(renderSummary(defaultTheme(), entries, 100))
	lines := strings.Split(got, "\n")
	if lines[0] != "Variables (2 own · 2 inherited)" {
		t.Fatalf("header = %q, want %q", lines[0], "Variables (2 own · 2 inherited)")
	}
	want := []string{
		"  + PORT = 5432",
		"  ↻ DATABASE_URL = postgres://staging",
		"  ↳ API_KEY = sk-a…(len=40)",
		"  ↳ LOG_LEVEL = info",
	}
	if len(lines) != 1+len(want) {
		t.Fatalf("got %d lines, want %d: %v", len(lines), 1+len(want), lines)
	}
	for i, w := range want {
		if lines[1+i] != w {
			t.Errorf("line %d = %q, want %q", 1+i, lines[1+i], w)
		}
	}
}

func TestRenderSummaryAddedHeaderWhenNoInherited(t *testing.T) {
	entries := []SummaryEntry{{Key: "PORT", Value: "5432", Kind: EntryAdded}}
	got := stripAnsi(renderSummary(defaultTheme(), entries, 80))
	if !strings.HasPrefix(got, "Added (1)\n  + PORT = 5432") {
		t.Fatalf("expected Added (1) header + line, got %q", got)
	}
}

func TestRenderSummaryTruncatesValue(t *testing.T) {
	entries := []SummaryEntry{{Key: "K", Value: "abcdefghijklmnop", Kind: EntryAdded}}
	got := stripAnsi(renderSummary(defaultTheme(), entries, 20))
	if !strings.Contains(got, "abcdefghijk…") {
		t.Fatalf("expected truncated value, got %q", got)
	}
}

func typeChars(m *envCardModel, s string) *envCardModel {
	for _, c := range s {
		m = updCard(m, tea.KeyPressMsg{Text: string(c)})
	}
	return m
}

func fillCard(key string) *envCardModel {
	m := typeChars(newEnvCardModel(EnvEntry{}), key)
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Text: "V"})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	return m
}

func TestEnvCardSubmitRejectsInvalidKey(t *testing.T) {
	for _, key := range []string{"FOO;", "A B", "1BAD", "  "} {
		m := updCard(fillCard(key), tea.KeyPressMsg{Code: tea.KeyEnter})
		if m.submitted {
			t.Fatalf("key %q must not submit", key)
		}
		if m.cursor != 0 {
			t.Fatalf("key %q: cursor = %d, want 0 back on the name field", key, m.cursor)
		}
		view := stripAnsi(m.View().Content)
		for _, want := range []string{"[A-Za-z_][A-Za-z0-9_]*", "~NAME"} {
			if !strings.Contains(view, want) {
				t.Fatalf("key %q: view must state %q, got:\n%s", key, want, view)
			}
		}
	}
}

func TestEnvCardSubmitAcceptsAfterFix(t *testing.T) {
	m := fillCard("FOO;")
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // refused
	if m.submitted {
		t.Fatal("setup: invalid key must not submit")
	}
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyBackspace}) // remove ';'
	m = updCard(m, tea.KeyPressMsg{Text: "X"})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.submitted {
		t.Fatal("fixed key must submit")
	}
	if r := m.result(); r.Key != "FOOX" || r.Value != "V" {
		t.Fatalf("result = %+v, want Key=FOOX Value=V", r)
	}
}

func TestEnvCardSubmitTrimsName(t *testing.T) {
	m := fillCard(" FOO ")
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.submitted {
		t.Fatal("padded-but-valid name must submit")
	}
	if r := m.result(); r.Key != "FOO" {
		t.Fatalf("key = %q, want trimmed FOO", r.Key)
	}
}

// TestEnvCardCarriesSecretFlag pins the carry: the three text fields cannot
// express the secret mark, so it has to ride on the model and come back out of
// result — otherwise every pass through the card strips it from the entry.
func TestEnvCardCarriesSecretFlag(t *testing.T) {
	m := newEnvCardModel(EnvEntry{Key: "K", Value: "v", Secret: true})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.submitted {
		t.Fatal("setup: card should submit")
	}
	if r := m.result(); !r.Secret || r.Key != "K" || r.Value != "v" {
		t.Fatalf("result = %+v, want the seeded entry with Secret kept", r)
	}
}

// TestEnvCardAcceptsMarkedName pins the name field's mark: one leading ~ submits
// the runtime name and turns the entry secret, so the mark is typable.
func TestEnvCardAcceptsMarkedName(t *testing.T) {
	m := fillCard("~PROJECT_PATH")
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.submitted {
		t.Fatalf("a marked name must submit, keyErr=%v", m.keyErr)
	}
	r := m.result()
	if r.Key != "PROJECT_PATH" || !r.Secret {
		t.Fatalf("result = %+v, want Key=PROJECT_PATH Secret=true", r)
	}
}

// TestEnvCardRejectsBareMark pins that the mark alone is not a name, so a stray
// ~ cannot reach the write boundary as an empty key.
func TestEnvCardRejectsBareMark(t *testing.T) {
	for _, key := range []string{"~", "~~K", "~ "} {
		m := updCard(fillCard(key), tea.KeyPressMsg{Code: tea.KeyEnter})
		if m.submitted {
			t.Fatalf("key %q must not submit", key)
		}
		if !m.keyErr || m.cursor != 0 {
			t.Fatalf("key %q: keyErr=%v cursor=%d, want the name field flagged", key, m.keyErr, m.cursor)
		}
	}
}

// TestEnvCardSeedsMarkedName pins the card's half of the display rule: a carried
// mark is spelled in the name field, so the state the OR rule preserves is
// visible where it is preserved.
func TestEnvCardSeedsMarkedName(t *testing.T) {
	m := newEnvCardModel(EnvEntry{Key: "K", Value: "v", Secret: true})
	if got := m.fields[0].Value(); got != "~K" {
		t.Fatalf("seeded name = %q, want ~K", got)
	}
	plain := newEnvCardModel(EnvEntry{Key: "K", Value: "v"})
	if got := plain.fields[0].Value(); got != "K" {
		t.Fatalf("seeded name = %q, want K", got)
	}
}

// TestEnvCardTypedPlainNameKeepsCarriedMark pins the OR rule: retyping a plain
// name over a marked entry keeps the mark, so a card pass can never unmark.
func TestEnvCardTypedPlainNameKeepsCarriedMark(t *testing.T) {
	m := newEnvCardModel(EnvEntry{Key: "K", Value: "v", Secret: true})
	for range "~K" {
		m = updCard(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	m = typeChars(m, "KEY")
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.submitted {
		t.Fatal("setup: card should submit")
	}
	if r := m.result(); !r.Secret {
		t.Fatalf("result = %+v, typing a plain name must keep the carried mark", r)
	}
}

func TestEnvCardCollectingSharesTheRule(t *testing.T) {
	m := newCollectingEnvCardModel(EnvEntry{}, nil)
	m = typeChars(m, "A;B")
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = updCard(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.submitted {
		t.Fatal("collecting variant must refuse an invalid key too")
	}
}

func viewText(m *envCardModel) string { return m.View().Content }

// TestEnvCardMasksSecretValue pins that a secret's value is never on screen
// by default: a marked entry, or a name typed with the ~ mark, masks the
// Value field, ctrl+r reveals it and hides it again, and the stored value is
// untouched either way.
func TestEnvCardMasksSecretValue(t *testing.T) {
	m := newEnvCardModel(EnvEntry{Key: "TOKEN", Value: "sk-visible-123", Secret: true})
	if strings.Contains(viewText(m), "sk-visible-123") {
		t.Fatal("a marked entry's value is on screen")
	}
	m = updCard(m, tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if !strings.Contains(viewText(m), "sk-visible-123") {
		t.Fatal("ctrl+r must reveal the value")
	}
	m = updCard(m, tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if strings.Contains(viewText(m), "sk-visible-123") {
		t.Fatal("a second ctrl+r must hide the value again")
	}
	if m.result().Value != "sk-visible-123" {
		t.Fatalf("masking changed the value: %q", m.result().Value)
	}

	plain := newEnvCardModel(EnvEntry{Key: "HOST", Value: "example.com"})
	if !strings.Contains(viewText(plain), "example.com") {
		t.Fatal("an unmarked value must stay visible")
	}
	plain = updCard(plain, tea.KeyPressMsg{Code: tea.KeyHome})
	plain = updCard(plain, tea.KeyPressMsg{Text: "~"})
	if strings.Contains(viewText(plain), "example.com") {
		t.Fatal("typing the ~ mark into the name must mask the value")
	}
	plain = updCard(plain, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if !strings.Contains(viewText(plain), "example.com") {
		t.Fatal("removing the typed mark must unmask the value")
	}
}

// TestEnvCardSingleHintSaysBlankChangesNothing pins the contextual wording of
// a card edited outside the add collection: a blank name leaves the session
// where it was, so the hint says so instead of claiming the collection moved on.
func TestEnvCardSingleHintSaysBlankChangesNothing(t *testing.T) {
	got := stripAnsi(viewText(newEnvCardModel(EnvEntry{Key: "A", Value: "1"})))
	want := "tab next · shift+tab prev · enter submit · blank name finishes without changes · esc cancel"
	if !strings.Contains(got, want) {
		t.Fatalf("single card hint = %q, want %q", got, want)
	}
}

func TestEnvCardCollectingHintUnchanged(t *testing.T) {
	got := stripAnsi(viewText(newCollectingEnvCardModel(EnvEntry{}, nil)))
	want := "tab next · shift+tab prev · enter submit · blank name finishes · esc cancel"
	if !strings.Contains(got, want) {
		t.Fatalf("collecting card hint = %q, want %q", got, want)
	}
	if strings.Contains(got, "without changes") {
		t.Fatalf("the collecting hint must not say the session changes nothing, got:\n%s", got)
	}
}

func TestEnvCardInvalidNameHintFollowsMode(t *testing.T) {
	single := updCard(fillCard("BAD;"), tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := stripAnsi(viewText(single)); !strings.Contains(got, "~NAME (blank finishes without changes)") {
		t.Fatalf("single card refusal hint = %q, want the blank-name rule spelled for a single edit", got)
	}
	collecting := typeChars(newCollectingEnvCardModel(EnvEntry{}, nil), "BAD;")
	collecting = updCard(collecting, tea.KeyPressMsg{Code: tea.KeyTab})
	collecting = updCard(collecting, tea.KeyPressMsg{Text: "V"})
	collecting = updCard(collecting, tea.KeyPressMsg{Code: tea.KeyTab})
	collecting = updCard(collecting, tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := stripAnsi(viewText(collecting)); !strings.Contains(got, "~NAME (blank finishes)") {
		t.Fatalf("collecting card refusal hint = %q, want the collecting wording", got)
	}
}
