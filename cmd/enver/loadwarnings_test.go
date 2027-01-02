package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

// Load-time advisories Config.LoadMerged collects — a diverged remote, orphaned
// content, a no-prefix fold collision — reach the user on stderr from the shared
// load path, never on stdout, and never through completion.

const loadWarningsBody = "profiles:\n  dev:\n    env:\n      A: \"1\"\n"

// divergentConfig builds a config whose one record points at a source its stored
// content was not fetched from, which the load reports as a warning.
func (en *cli) divergentConfig(t *testing.T) *pullCmdFixture {
	t.Helper()
	f := en.newPullCmdFixture(t)
	writePullFile(t, f.globalPath, "remotes:\n  llm:\n    url: https://example.com/new.yaml\n"+loadWarningsBody)
	if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte("profiles:\n  base:\n    env:\n      K: pulled\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/old.yaml"}); err != nil {
		t.Fatal(err)
	}
	en.globalFlags.noLocal = true
	return f
}

// captureLoadWarnings swaps the warning sink for a buffer.
func (en *cli) captureLoadWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := en.loadWarningsOut
	en.loadWarningsOut = &buf
	t.Cleanup(func() { en.loadWarningsOut = prev })
	return &buf
}

// TestRenderNoticeGoesToStderrSink pins the notice line format: one line on
// the same stderr sink as load warnings, prefixed like CLI errors.
func TestRenderNoticeGoesToStderrSink(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)
	en.renderNotice("key cached at /k (mode 0600); delete it to forget the key")
	if got := buf.String(); got != "enver: key cached at /k (mode 0600); delete it to forget the key\n" {
		t.Fatalf("notice = %q", got)
	}
}

func TestLoadWarningsRenderOnReadCommands(t *testing.T) {
	en := newCLI()
	commands := map[string]func(out io.Writer) error{
		"show": func(out io.Writer) error {
			cmd := &cobra.Command{}
			cmd.SetOut(out)
			return en.showCmd.RunE(cmd, []string{"dev"})
		},
		"list": func(out io.Writer) error {
			cmd := &cobra.Command{}
			cmd.SetOut(out)
			return en.listCmd.RunE(cmd, nil)
		},
		"validate": func(out io.Writer) error {
			cmd := &cobra.Command{}
			cmd.SetOut(out)
			return en.validateCmd.RunE(cmd, nil)
		},
	}
	for name, run := range commands {
		t.Run(name, func(t *testing.T) {
			en.divergentConfig(t)
			warnings := en.captureLoadWarnings(t)
			var out bytes.Buffer
			if err := run(&out); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got := warnings.String()
			if !strings.Contains(got, `remote "llm"`) || !strings.Contains(got, "https://example.com/old.yaml") {
				t.Fatalf("stderr misses the load warning: %q", got)
			}
			if !strings.HasPrefix(got, "warning: ") {
				t.Fatalf("warning line lacks its prefix: %q", got)
			}
			if strings.Contains(out.String(), "warning:") {
				t.Fatalf("warnings leaked onto stdout:\n%s", out.String())
			}
		})
	}
}

// add and edit reach the same sink through the shared load path; the sink is
// what a non-TTY test can reach without driving the TUI.
func TestLoadWarningsReachEveryLoadPath(t *testing.T) {
	en := newCLI()
	t.Run("app.LoadStack", func(t *testing.T) {
		f := en.divergentConfig(t)
		warnings := en.captureLoadWarnings(t)
		cfg, err := app.LoadStack(en.wsOf(nil).Opts)
		if err != nil {
			t.Fatalf("LoadStack: %v", err)
		}
		if len(cfg.Warnings) == 0 {
			t.Fatal("fixture should have produced a load warning")
		}
		// The sink prints the fact and, on the next line, the step with the
		// flags of the session in the command: the fixture names its config.
		want := "warning: " + cfg.Warnings[0].Text + "\n  hint: enver pull --config " + f.globalPath + " llm\n"
		if got := warnings.String(); got != want {
			t.Fatalf("sink = %q, want %q", got, want)
		}
	})

	t.Run("app.ResolveDefault before the exec path", func(t *testing.T) {
		en.divergentConfig(t)
		warnings := en.captureLoadWarnings(t)
		if _, _, err := app.ResolveProfiles(en.wsOf(nil).Opts, []string{"dev"}); err != nil {
			t.Fatalf("ResolveDefault: %v", err)
		}
		if !strings.Contains(warnings.String(), `remote "llm"`) {
			t.Fatalf("sink = %q, want the warning emitted before x runs the child", warnings.String())
		}
	})
}

// A suggestion under --file keeps the flag: the store a --file config has is
// its own, so a pull run without the flag would refresh another one.
func TestLoadWarningsKeepTheFlagOfTheSessionInTheStep(t *testing.T) {
	en := newCLI()
	en.globalFlags.configPath = "/tmp/with space/c.yaml"
	buf := en.captureLoadWarnings(t)

	en.renderLoadWarnings([]config.Warning{{Text: `remote "llm": content was fetched from https://a/llm.yaml, but the record now points at https://b/llm.yaml`, Hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}}}})

	want := "warning: remote \"llm\": content was fetched from https://a/llm.yaml, but the record now points at https://b/llm.yaml\n" +
		"  hint: enver pull --config \"/tmp/with space/c.yaml\" llm\n"
	if got := buf.String(); got != want {
		t.Fatalf("sink = %q, want %q", got, want)
	}
}

func TestLoadWarningsSilentInCompletions(t *testing.T) {
	en := newCLI()
	f := en.divergentConfig(t)
	warnings := en.captureLoadWarnings(t)

	cmd := &cobra.Command{}
	cmd.Flags().String("config", "", "")
	cmd.Flags().Bool("no-local", false, "")
	_ = cmd.Flags().Set("config", f.globalPath)

	got, directive := en.completeProfile(cmd, nil, "")
	if directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("directive = %v, want NoFileComp", directive)
	}
	if len(got) == 0 {
		t.Fatal("completion should still offer the merged profiles")
	}
	if warnings.Len() != 0 {
		t.Fatalf("completion wrote load warnings into the shell: %q", warnings.String())
	}
}

// A remotes directory that is not isolated by the fixtures still must not leak
// into tests through the default sink.
func TestLoadWarningsDefaultSinkIsStderr(t *testing.T) {
	en := newCLI()
	if en.loadWarningsOut != os.Stderr {
		t.Fatalf("default warning sink = %T, want os.Stderr", en.loadWarningsOut)
	}
}

func TestPullCommandWarnsAboutItsOwnConfig(t *testing.T) {
	en := newCLI()
	f := en.divergentConfig(t)
	warnings := en.captureLoadWarnings(t)
	en.withPullFlags(t, func(string, bool) ([]byte, error) {
		return []byte(pullContent), nil
	})

	if _, err := en.runPull(t, "llm"); err != nil {
		t.Fatalf("pull llm: %v", err)
	}
	if !strings.Contains(warnings.String(), `remote "llm"`) {
		t.Fatalf("pull did not report the divergent view it loaded: %q", warnings.String())
	}
	if st, ok := config.ReadRemoteState(store.DefaultRemotes(), "llm"); !ok || st.URL != "https://example.com/new.yaml" {
		t.Fatalf("sidecar = %+v ok=%v, want the re-fetch recorded", st, ok)
	}
	_ = f
}

// The default sink must be os.Stderr and stay untouched when the caller supplies
// nothing, so a warning cannot be lost by a missing wiring step.
func TestRenderLoadWarningsPrefixesEachLine(t *testing.T) {
	en := newCLI()
	var buf bytes.Buffer
	prev := en.loadWarningsOut
	en.loadWarningsOut = &buf
	t.Cleanup(func() { en.loadWarningsOut = prev })

	en.renderLoadWarnings([]config.Warning{{Text: "first"}, {Text: "second"}})
	want := "warning: first\nwarning: second\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderLoadWarnings = %q, want %q", got, want)
	}
	buf.Reset()
	en.renderLoadWarnings(nil)
	if buf.Len() != 0 {
		t.Fatalf("no warnings must print nothing, got %q", buf.String())
	}
}

// TestRenderLoadWarningsGiveTheStepItsOwnLine pins the second line of a load
// warning: the fact under the word warning, the next step under the word hint
// on the line of its own. A command is spelled from its parts and repeats the
// flags of the session, so a suggestion copied into a shell reaches the config
// the warning is about; a sentence is printed as written.
func TestRenderLoadWarningsGiveTheStepItsOwnLine(t *testing.T) {
	en := newCLI()
	en.globalFlags.file = "team.yaml"
	buf := en.captureLoadWarnings(t)

	en.renderLoadWarnings([]config.Warning{
		{Text: `remote "acme": content was fetched from https://a/llm.yaml, but the record now points at https://b/llm.yaml`, Hint: apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"acme"}}}},
		{Text: `remote "other": stored content has no record declaring it, so its profiles are not loaded`, Hint: apperr.Hint{Text: "remove /home/u/.config/enver/remotes/other.yaml or register the record"}},
		{Text: `remote "b": its profile "shared" collides with the same profile name already loaded from remote "a"`},
	})

	want := "warning: remote \"acme\": content was fetched from https://a/llm.yaml, but the record now points at https://b/llm.yaml\n" +
		"  hint: enver pull --file team.yaml acme\n" +
		"warning: remote \"other\": stored content has no record declaring it, so its profiles are not loaded\n" +
		"  hint: remove /home/u/.config/enver/remotes/other.yaml or register the record\n" +
		"warning: remote \"b\": its profile \"shared\" collides with the same profile name already loaded from remote \"a\"\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderLoadWarnings = %q, want %q", got, want)
	}
}

// TestLoadWarningsEscapeControlCharacters pins that a load warning goes
// through the sanitizer like every other line of the program: a control
// character in a path or a name read from the disk is shown as its escape and
// cannot drive the terminal, and it cannot start a line of its own.
func TestLoadWarningsEscapeControlCharacters(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)

	// The escapes are built from code points; the file stays pure ASCII.
	bell := string(rune(0x07))
	escape := string(rune(0x1b)) + "[2J"
	en.renderLoadWarnings([]config.Warning{
		{Text: "stored content cannot be read " + bell + " ignored", Hint: apperr.Hint{Text: "run enver pull " + bell + "team"}},
		{Text: "remote " + escape + " is unusable"},
	})

	want := "warning: stored content cannot be read \\x07 ignored\n" +
		"  hint: run enver pull \\x07team\n" +
		"warning: remote \\x1b[2J is unusable\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderLoadWarnings = %q, want %q", got, want)
	}
}

// TestRenderNoticeEscapesControlCharacters is the same for the note.
func TestRenderNoticeEscapesControlCharacters(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)

	bell := string(rune(0x07))
	en.renderNotice("key cached at /k" + bell + " (mode 0600)")

	want := "enver: key cached at /k\\x07 (mode 0600)\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderNotice = %q, want %q", got, want)
	}
}

// TestRenderNoticeWithHintKeepsItsHintOnItsOwnLine pins the note about an
// untrusted local file: the fact under the program's name, the next step on
// its own line under the word hint. A line break carried inside the fact is
// shown as its escape, so no line of the note can go without its prefix.
func TestRenderNoticeWithHintKeepsItsHintOnItsOwnLine(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)

	// The escapes are built from code points; the file stays pure ASCII.
	bell := string(rune(0x07))
	newline := string(rune(0x0a))
	en.renderNoticeWithHint("ignoring untrusted ./.enver.yaml"+newline+"enver: a line of its own"+bell, apperr.Hint{Run: &apperr.Command{Verb: "allow"}})

	want := "enver: ignoring untrusted ./.enver.yaml\\x0aenver: a line of its own\\x07\n" +
		"  hint: enver allow\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderNoticeWithHint = %q, want %q", got, want)
	}
}

// TestRenderNoticeWithHintSpellsTheCommandFromItsParts pins that the next
// step of the note is a command of this program, spelled from the verb and
// the arguments it carries as data, with the flags of the session after the
// verb — the same line a refusal gets.
func TestRenderNoticeWithHintSpellsTheCommandFromItsParts(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)
	en.globalFlags.configPath = "/tmp/with space/c.yaml"

	en.renderNoticeWithHint("ignoring untrusted ./.enver.yaml (never allowed)", apperr.Hint{Run: &apperr.Command{Verb: "allow"}})

	want := "enver: ignoring untrusted ./.enver.yaml (never allowed)\n" +
		"  hint: enver allow --config \"/tmp/with space/c.yaml\"\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderNoticeWithHint = %q, want %q", got, want)
	}
}

// A note's step is spelled like a refusal's: a sentence as written, a command
// through the one speller that knows the flags of the session.
func TestRenderNoticeWithHintSpellsACommandLikeARefusal(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)

	en.renderNoticeWithHint("the key was cached", apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"--rm", "team"}}})

	want := "enver: the key was cached\n  hint: enver pull --rm team\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderNoticeWithHint = %q, want %q", got, want)
	}
}

// TestRenderNoticeWithHintPrintsASentenceAsIs pins a next step that is a
// sentence: printed as written, on its own line.
func TestRenderNoticeWithHintPrintsASentenceAsIs(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)

	en.renderNoticeWithHint("the key was cached", apperr.Hint{Text: "delete it to forget the key"})

	want := "enver: the key was cached\n  hint: delete it to forget the key\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderNoticeWithHint = %q, want %q", got, want)
	}
}

// TestRenderNoticeWithHintWithoutANextStep pins that the hint line is printed
// only when there is a next step.
func TestRenderNoticeWithHintWithoutANextStep(t *testing.T) {
	en := newCLI()
	buf := en.captureLoadWarnings(t)

	en.renderNoticeWithHint("the key was cached", apperr.Hint{})

	want := "enver: the key was cached\n"
	if got := buf.String(); got != want {
		t.Fatalf("renderNoticeWithHint = %q, want %q", got, want)
	}
}

func TestLegacyRemoteWarningOncePerCommand(t *testing.T) {
	en := newCLI()
	f := en.divergentConfig(t)
	if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/new.yaml"}); err != nil {
		t.Fatal(err)
	}
	for _, command := range []*cli{en, newCLI()} {
		buf := command.captureLoadWarnings(t)
		for range 2 {
			view, err := app.LoadStack(app.Options{ConfigPath: f.globalPath, NoLocal: true, Warn: command.renderLoadWarnings})
			if err != nil || view.Layer("llm/base") == "" {
				t.Fatal("legacy profile unavailable")
			}
		}
		if strings.Count(buf.String(), "checksum") != 1 || !strings.Contains(buf.String(), "enver remote update") {
			t.Fatal("expected one actionable legacy cache warning")
		}
	}
}

func TestDoctorUnknownRefOffline(t *testing.T) {
	en, _ := newKeyCLI(t, &memKeychain{})
	f := en.newPullCmdFixture(t)
	en.pullResolveRef = nil
	writePullFile(t, f.globalPath, "remotes:\n  team: {url: github:team/presets, ref: stable}\n")
	rs := store.DefaultRemotes()
	if err := config.WriteRemoteContent(rs, "team", []byte(loadWarningsBody)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "team", config.RemoteState{URL: "https://raw.githubusercontent.com/team/presets/stable/enver.yaml", Ref: "stable"}); err != nil {
		t.Fatal(err)
	}
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	transport.Proxy = func(*http.Request) (*url.URL, error) {
		t.Error("doctor attempted HTTP lookup")
		return nil, errors.New("offline")
	}
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })
	out, err := en.runCommand(t, "doctor")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "unknown ref type") {
		t.Fatal("missing unknown ref advisory")
	}
}
