package ui

import (
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"github.com/neiromaster/enver/internal/envname"
)

type envCardModel struct {
	fields     [3]textinput.Model
	cursor     int
	theme      *theme
	submitted  bool
	canceled   bool
	prior      []SummaryEntry
	collecting bool // the add collection: a blank name finishes the session
	keyErr     bool
	secret     bool // carries EnvEntry.Secret: no text field can express it
	encrypted  bool // carries EnvEntry.Encrypted, likewise
	revealed   bool // ctrl+r shows a secret's value instead of the mask
}

func newEnvCardModel(e EnvEntry) *envCardModel {
	m := &envCardModel{theme: defaultTheme(), secret: e.Secret, encrypted: e.Encrypted}
	seeds := []string{envname.JoinMarked(e.Key, e.Secret), e.Value, e.Comment}
	for i := 0; i < 3; i++ {
		ti := textinput.New()
		ti.Prompt = ""
		ti.SetValue(seeds[i])
		m.fields[i] = ti
	}
	m.fields[0].Focus()
	m.syncMask()
	return m
}

// syncMask masks the Value field while the entry is a secret — marked
// already, or named with the ~ mark as typed — unless ctrl+r revealed it, so
// a secret is not on screen just because it is being edited.
func (m *envCardModel) syncMask() {
	_, typedMark := envname.SplitMarked(strings.TrimSpace(m.fields[0].Value()))
	if (m.secret || typedMark) && !m.revealed {
		m.fields[1].EchoMode = textinput.EchoPassword
	} else {
		m.fields[1].EchoMode = textinput.EchoNormal
	}
}

// termWidth returns the usable terminal width, falling back to 80 when the
// width cannot be determined (e.g. non-terminal stdout).
func termWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
		return w
	}
	return 80
}

func newCollectingEnvCardModel(e EnvEntry, prior []SummaryEntry) *envCardModel {
	m := newEnvCardModel(e)
	m.prior = prior
	m.collecting = true
	return m
}

func (m *envCardModel) Init() tea.Cmd { return textinput.Blink }

func (m *envCardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case k.Code == tea.KeyEsc, k.Mod == tea.ModCtrl && k.Code == 'c':
			m.canceled = true
			return m, tea.Quit
		case k.Code == tea.KeyEnter:
			if m.cursor == 0 && m.fields[0].Value() == "" {
				return m, tea.Quit
			}
			if m.cursor == len(m.fields)-1 {
				// One rule, enforced where the key is collected: the card
				// never emits a key the write boundary would reject, so no
				// caller needs a post-hoc check and a doomed session cannot
				// accumulate. Blank still finishes via the name field above.
				// One leading mark is the field's own syntax: it names a secret
				// candidate, never part of the runtime name. What is left after
				// it must pass the identifier rule, so the mark alone and a
				// doubled mark both fail here.
				name, typedMark := envname.SplitMarked(strings.TrimSpace(m.fields[0].Value()))
				if !envname.Valid(name) {
					m.keyErr = true
					for i := range m.fields {
						m.fields[i].Blur()
					}
					m.cursor = 0
					m.fields[0].Focus()
					return m, nil
				}
				// OR, not assignment: a plain name carries no information about
				// the mark, so retyping a key must never silently unmark it.
				// Clearing the mark is the Secrets menu's job.
				m.secret = m.secret || typedMark
				m.fields[0].SetValue(name)
				m.submitted = true
				return m, tea.Quit
			}
			m.advance(1)
			return m, nil
		case k.Code == tea.KeyTab && k.Mod == tea.ModShift:
			m.advance(-1)
			return m, nil
		case k.Code == tea.KeyTab:
			m.advance(1)
			return m, nil
		case k.Mod == tea.ModCtrl && k.Code == 'r':
			m.revealed = !m.revealed
			m.syncMask()
			return m, nil
		}
	}
	if m.cursor == 0 && !m.submitted && !m.canceled {
		m.keyErr = false
	}
	var cmd tea.Cmd
	m.fields[m.cursor], cmd = m.fields[m.cursor].Update(msg)
	m.syncMask()
	return m, cmd
}

func (m *envCardModel) advance(delta int) {
	m.fields[m.cursor].Blur()
	m.cursor = clamp(m.cursor+delta, 0, len(m.fields)-1)
	m.fields[m.cursor].Focus()
}

func (m *envCardModel) View() tea.View {
	labels := [3]string{"Name", "Value", "Comment"}
	blocks := make([]string, len(m.fields))
	for i := range m.fields {
		block := m.theme.title.Render(labels[i]) + "\n" + m.fields[i].View()
		if i == m.cursor {
			blocks[i] = m.theme.fieldActive.Render(block)
		} else {
			blocks[i] = m.theme.fieldIdle.Render(block)
		}
	}
	var b strings.Builder
	if len(m.prior) > 0 {
		b.WriteString(renderSummary(m.theme, m.prior, termWidth()))
		b.WriteString("\n\n")
	}
	b.WriteString(strings.Join(blocks, "\n\n"))
	b.WriteString("\n")
	if m.keyErr {
		b.WriteString("\n")
		b.WriteString(m.theme.help.Render("invalid name: want [A-Za-z_][A-Za-z0-9_]* or ~NAME (" + m.blankKeyHint() + ")"))
		b.WriteString("\n")
	}
	help := "tab next · shift+tab prev · enter submit · " + m.blankNameHint() + " · esc cancel"
	if m.fields[1].EchoMode == textinput.EchoPassword || m.revealed {
		help += " · ctrl+r show/hide value"
	}
	b.WriteString(m.theme.help.Render(help))
	return tea.NewView(b.String())
}

func (m *envCardModel) Canceled() bool { return m.canceled }

// blankNameHint says what a blank name does on this card: a collecting session
// finishes there, while a single card goes back to the menu with nothing
// changed.
func (m *envCardModel) blankNameHint() string {
	if m.collecting {
		return "blank name finishes"
	}
	return "blank name finishes without changes"
}

// blankKeyHint is the refusal's shorter form of blankNameHint, which stands
// after the name rule rather than as a help entry of its own.
func (m *envCardModel) blankKeyHint() string {
	if m.collecting {
		return "blank finishes"
	}
	return "blank finishes without changes"
}

// result rebuilds the entry from the text fields plus the flags they cannot
// express, so a pass through the card never drops the mark or the encryption
// state.
func (m *envCardModel) result() EnvEntry {
	return EnvEntry{
		Key:       m.fields[0].Value(),
		Value:     m.fields[1].Value(),
		Comment:   m.fields[2].Value(),
		Secret:    m.secret,
		Encrypted: m.encrypted,
	}
}

// truncateRunes returns s unchanged when it fits in max runes; otherwise it
// returns the first max-1 runes followed by "…" (total max runes).
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// EntryKind classifies a summary entry so the renderer can pick its icon.
type EntryKind int

const (
	EntryAdded     EntryKind = iota // "+": own, just added
	EntryOverride                   // "↻": own, shadows an inherited variable
	EntryInherited                  // "↳": contributed by the extends chain
)

// SummaryEntry is one line of the collecting env-card summary: a masked key/value
// plus the semantic kind that selects its icon.
type SummaryEntry struct {
	Key   string
	Value string // already masked by the caller
	Kind  EntryKind
}

// renderSummary builds the icon-prefixed summary shown above a collecting env-card
// form: a count header, then one indented line per entry in the given order. Icons
// are colored via the theme; values are truncated with "…" to the terminal width.
func renderSummary(t *theme, entries []SummaryEntry, width int) string {
	if len(entries) == 0 {
		return ""
	}
	var own, inh int
	for _, e := range entries {
		if e.Kind == EntryInherited {
			inh++
		} else {
			own++
		}
	}
	glyph := map[EntryKind]string{EntryAdded: IconAdd, EntryOverride: IconOverride, EntryInherited: IconInherited}

	var b strings.Builder
	if inh > 0 {
		fmt.Fprintf(&b, "Variables (%d own · %d inherited)\n", own, inh)
	} else {
		fmt.Fprintf(&b, "Added (%d)\n", own)
	}
	for _, e := range entries {
		budget := width - len("  ") - 1 - len(" ") - len(e.Key) - len(" = ")
		if budget < 4 {
			budget = 4
		}
		b.WriteString("  " + t.icon(glyph[e.Kind]) + " " + e.Key + " = " + truncateRunes(e.Value, budget))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// EnvCard prompts for a single environment variable entry (key, value, comment).
// It returns (EnvEntry{Key:""}, nil) when the user finishes with a blank key name
// (callers check for empty Key to detect completion without error).
// Returns ErrCanceled if the user presses ESC or Ctrl+C.
func EnvCard(entry EnvEntry) (EnvEntry, error) {
	out, err := run(newEnvCardModel(entry))
	if err != nil {
		return EnvEntry{}, err
	}
	m := out.(*envCardModel)
	return m.result(), nil
}

// EnvCardCollecting prompts for one variable in a multi-variable collection flow
// (used by the add command). It renders an icon-prefixed summary of the already
// collected variables above the form. summary is display-only and should already
// be masked by the caller.
func EnvCardCollecting(entry EnvEntry, summary []SummaryEntry) (EnvEntry, error) {
	out, err := run(newCollectingEnvCardModel(entry, summary))
	if err != nil {
		return EnvEntry{}, err
	}
	return out.(*envCardModel).result(), nil
}
