package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
)

// File-flag tests: --file points every command at one config file as the whole
// config — resolution order, the store it redirects, and the helpers every
// command resolves through.

func (en *cli) resetFile(t *testing.T, file string) string {
	t.Helper()
	old := en.globalFlags
	t.Cleanup(func() { en.globalFlags = old })
	en.globalFlags = globalOptions{}
	if file != "" {
		en.globalFlags.file = file
	}
	return file
}

// TestASuggestedCommandCarriesTheFlagsOfTheSession: a command enver suggests
// repeats the flags of the run after its verb, in the order they were given,
// so a line copied into a shell sees the same config as the run that printed
// it. Layer-selecting flags stay out: -g and --no-local pick the command's
// own layer rather than replay the view.
func TestASuggestedCommandCarriesTheFlagsOfTheSession(t *testing.T) {
	en := newCLI()
	for _, c := range []struct {
		name string
		g    globalOptions
		want string
	}{
		{"plain", globalOptions{}, "enver pull team"},
		{"chdir", globalOptions{chdir: "sub"}, "enver pull --chdir sub team"},
		{"config", globalOptions{configPath: "c.yaml"}, "enver pull --config c.yaml team"},
		{"file", globalOptions{file: "x.yaml"}, "enver pull --file x.yaml team"},
		{"chdir+file", globalOptions{chdir: "sub", file: "x.yaml"}, "enver pull --chdir sub --file x.yaml team"},
		{"chdir+config", globalOptions{chdir: "sub", configPath: "c.yaml"}, "enver pull --chdir sub --config c.yaml team"},
		{"whitespace", globalOptions{chdir: "my dir", file: "team.yaml"}, `enver pull --chdir "my dir" --file team.yaml team`},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := en.globalFlags
			t.Cleanup(func() { en.globalFlags = old })
			en.globalFlags = c.g
			if got := hint(en.wsOf(nil), "pull", "team"); got != c.want {
				t.Fatalf("hint() = %q, want %q", got, c.want)
			}
		})
	}
}

// TestASuggestedCommandQuotesAPathThatIsNotAPlainWord: the value of a flag is
// spelled by one rule in every suggested command, the rule the package that
// prints follows. A path with an apostrophe in it used to come out bare from
// the commands the shell built itself, and a shell ends the word at the
// apostrophe.
func TestASuggestedCommandQuotesAPathThatIsNotAPlainWord(t *testing.T) {
	en := newCLI()
	old := en.globalFlags
	t.Cleanup(func() { en.globalFlags = old })
	en.globalFlags = globalOptions{file: "it's.yaml"}
	// An apostrophe is not a separator or an escape on any platform, so the
	// word is quoted the same way under both rules of the shell.
	if got, want := hint(en.wsOf(nil), "pull", "team"), `enver pull --file "it's.yaml" team`; got != want {
		t.Fatalf("hint() = %q, want %q", got, want)
	}
}

func TestApplyFileConflicts(t *testing.T) {
	en := newCLI()
	for _, c := range []struct {
		name string
		set  func()
	}{
		{"config", func() { en.globalFlags.configPath = "other.yaml" }},
		{"no-local", func() { en.globalFlags.noLocal = true }},
		{"global", func() { en.globalFlags.global = true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			en.resetFile(t, "x.yaml")
			c.set()
			err := en.applyFile()
			if err == nil || !strings.Contains(err.Error(), c.name) {
				t.Fatalf("applyFile() with --%s = %v, want an error naming the flag", c.name, err)
			}
		})
	}
}

func TestApplyFileResolvesAgainstChdir(t *testing.T) {
	en := newCLI()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// EvalSymlinks: on macOS t.TempDir() returns /var/... but Getwd resolves the
	// /var → /private/var symlink, so the store compare holds.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Restore cwd before TempDir's cleanup removes dir: cleanups run LIFO, and
	// Windows cannot remove a directory that is still the process cwd.
	t.Cleanup(func() { _ = os.Chdir(wd) })
	en.resetFile(t, filepath.Join("sub", "team.yaml"))
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	en.globalFlags.chdir = dir
	if err := en.applyGlobalFlags(); err != nil {
		t.Fatal(err)
	}
	if got := en.wsOf(nil).Remotes().Root(); got != filepath.Join(dir, "sub", ".enver", "team.yaml") {
		t.Fatalf("store = %q", got)
	}
}

func TestApplyFileRefusesDirectoryAndDotEnver(t *testing.T) {
	en := newCLI()
	en.resetFile(t, t.TempDir())
	if err := en.applyFile(); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("a directory as --file: %v", err)
	}
	dotEnver := filepath.Join(t.TempDir(), ".enver")
	if err := os.WriteFile(dotEnver, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	en.resetFile(t, filepath.Join(filepath.Dir(dotEnver), "x.yaml"))
	if err := en.applyFile(); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("a .enver file beside X: %v", err)
	}
	// A missing parent is accepted now — a writer creates it, a reader reports
	// the missing file — so only a parent path that is a regular file fails.
	en.resetFile(t, filepath.Join(t.TempDir(), "missing", "x.yaml"))
	if err := en.applyFile(); err != nil {
		t.Fatalf("a missing parent directory must be accepted: %v", err)
	}
	notDir := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	en.resetFile(t, filepath.Join(notDir, "x.yaml"))
	if err := en.applyFile(); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("a parent that is a file: %v", err)
	}
}

func TestAppOptsUnderFile(t *testing.T) {
	en := newCLI()
	en.resetFile(t, "x.yaml")
	o := en.wsOf(nil).Opts
	if o.FilePath != "x.yaml" || o.ConfigPath != "" || o.NoLocal {
		t.Fatalf("wsOf(nil).Opts = %+v", o)
	}
}

func TestWriteTargetAndAddCommandUnderFile(t *testing.T) {
	en := newCLI()
	en.resetFile(t, "x.yaml")
	if err := en.applyGlobalFlags(); err != nil {
		t.Fatal(err)
	}
	if got := en.wsOf(nil).WriteTarget(); got != "x.yaml" {
		t.Fatalf("wsOf(nil).WriteTarget() = %q", got)
	}
	// The command is carried as its verb and arguments; the file it is about
	// is the one the run names, and the line printed from it says so.
	if got := render.Command(addCommand(en.wsOf(nil), "p"), sessionOf(en.wsOf(nil))); got != "enver add --file x.yaml p" {
		t.Fatalf("the add command under --file = %q", got)
	}
}

// TestAddCommandCarriesTheScopeFlag: the patch copy lands in the write target,
// so the command that makes one carries the scope flag the refused write had.
// The relocation flags come with the line printed from the command, not with
// the command itself.
func TestAddCommandCarriesTheScopeFlag(t *testing.T) {
	en := newCLI()
	old := en.globalFlags
	t.Cleanup(func() { en.globalFlags = old })
	en.globalFlags = globalOptions{chdir: "sub", configPath: "c.yaml", global: true}
	if got := render.Command(addCommand(en.wsOf(nil), "p"), sessionOf(en.wsOf(nil))); got != "enver add --chdir sub --config c.yaml -g p" {
		t.Fatalf("the add command under relocation flags = %q", got)
	}
	en.globalFlags = globalOptions{local: true}
	if got := addCommand(en.wsOf(nil), "p"); got.Verb != "add" || !slices.Equal(got.Args, []string{"--local", "p"}) || got.File != "" {
		t.Fatalf("the add command under --local = %+v", got)
	}
	en.globalFlags = globalOptions{global: true}
	if got := render.Command(addCommand(en.wsOf(nil), "p"), sessionOf(en.wsOf(nil))); got != "enver add -g p" {
		t.Fatalf("the add command without relocation flags = %q", got)
	}
}

func TestLayerLabelUnderFile(t *testing.T) {
	en := newCLI()
	en.resetFile(t, "")
	if layerLabel(en.wsOf(nil), config.LayerGlobal) != config.LayerGlobal {
		t.Fatal("without --file the label is unchanged")
	}
	en.globalFlags.file = "x.yaml"
	if layerLabel(en.wsOf(nil), config.LayerGlobal) != config.LayerFile || layerLabel(en.wsOf(nil), "remote:r") != "remote:r" {
		t.Fatalf("layerLabel under --file = %q / %q", layerLabel(en.wsOf(nil), config.LayerGlobal), layerLabel(en.wsOf(nil), "remote:r"))
	}
}

func TestScanCryptIncludesFile(t *testing.T) {
	en := newCLI()
	en.resetFile(t, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	en.globalFlags.file = filepath.Join(t.TempDir(), "team.yaml")
	if err := os.WriteFile(en.globalFlags.file, []byte("profiles:\n  p:\n    env:\n      K: "+sealedValue(t, "K", "v")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scan, err := scanCryptForApp(en.wsOf(nil))
	if err != nil || scan.Salt == nil {
		t.Fatalf("scan did not see the file's ciphertext: %+v, %v", scan, err)
	}
}
