package e2e

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

const patchRemoteURL = "https://example.com/llm.yaml"

// patchStore is the pristine content a pull leaves behind for the llm record:
// the projected profile ollama, with two plain keys the bootstrap backdrop
// should surface.
const patchStore = `profiles:
  ollama:
    env:
      MODEL: glm
      TEMP: "0.7"
`

// patchSandbox is the bootstrap fixture: a local record declaring llm, and the
// store a pull leaves behind. The record lives in the local file the add writes
// to, so the layer under test carries both its own record and the new profile.
func patchSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.writeLocal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\n")
	s.plantPatchStore(t, patchStore)
	return s
}

// plantPatchStore writes remote content and the state sidecar a pull records,
// so a load sees declared content that does not diverge from its record.
func (s *sandbox) plantPatchStore(t *testing.T, body string) {
	t.Helper()
	s.writeFile(filepath.Join(s.remotesDir(), "llm.yaml"), body)
	s.writeFile(filepath.Join(s.remotesDir(), "llm.meta"), "url: "+patchRemoteURL+"\npulled-at: 2026-11-15T10:00:00Z\n")
}

// patchCompletionSandbox is patchSandbox with the two names a completion list
// must treat differently from the pulled projection: a profile the local
// target owns, and a record declared but never pulled, whose absent content
// projects nothing.
func patchCompletionSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := patchSandbox(t)
	s.writeLocal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\n  ghost:\n    url: https://example.com/ghost.yaml\nprofiles:\n  own:\n    env:\n      A: \"1\"\n")
	return s
}

// plantPatchFile writes the --file variant beside the sandbox project: the file
// declares its own record, and the content a pull leaves for it sits in the
// store next to the file.
func (s *sandbox) plantPatchFile(t *testing.T) {
	t.Helper()
	s.writeFile(filepath.Join(s.project, "team.yaml"), "profiles:\n  t:\n    env:\n      A: \"1\"\nremotes:\n  r:\n    url: https://example.com/team.yaml\n")
	store := filepath.Join(s.project, ".enver", "team.yaml")
	s.writeFile(filepath.Join(store, "r.yaml"), "profiles:\n  default:\n    env:\n      R: \"1\"\n")
	s.writeFile(filepath.Join(store, "r.meta"), "url: https://example.com/team.yaml\npulled-at: 2026-11-15T10:00:00Z\n")
}

// plantBootstrapFile writes the --file fixture the mode-blind and refusal pins
// drive: a file declaring record llm, publish-marked when asked, and the content
// a pull leaves for it in the store beside the file.
func (s *sandbox) plantBootstrapFile(t *testing.T, publish bool) {
	t.Helper()
	body := "remotes:\n  llm:\n    url: " + patchRemoteURL + "\n"
	if publish {
		body = "publish: true\n" + body
	}
	s.writeFile(filepath.Join(s.project, "team.yaml"), body)
	store := filepath.Join(s.project, ".enver", "team.yaml")
	s.writeFile(filepath.Join(store, "llm.yaml"), patchStore)
	s.writeFile(filepath.Join(store, "llm.meta"), "url: "+patchRemoteURL+"\npulled-at: 2026-11-15T10:00:00Z\n")
}

// plantNestedPatchFile writes the --file fixture whose record nests another:
// the file declares team, its stored content declares llm, and that child's
// content projects team/llm/profile.
func (s *sandbox) plantNestedPatchFile(t *testing.T) {
	t.Helper()
	s.writeFile(filepath.Join(s.project, "team.yaml"), "remotes:\n  team:\n    url: https://example.com/team.yaml\n")
	store := filepath.Join(s.project, ".enver", "team.yaml")
	s.writeFile(filepath.Join(store, "team.yaml"), "remotes:\n  llm:\n    url: https://example.com/team/llm.yaml\n")
	s.writeFile(filepath.Join(store, "team.meta"), "url: https://example.com/team.yaml\npulled-at: 2026-11-15T10:00:00Z\n")
	s.writeFile(filepath.Join(store, "team", "llm.yaml"), "profiles:\n  profile:\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(store, "team", "llm.meta"), "url: https://example.com/team/llm.yaml\npulled-at: 2026-11-15T10:00:00Z\n")
}

// hasPrefixToken reports whether any candidate lies under the namespace a
// record prefixes its content with.
func hasPrefixToken(tokens []string, prefix string) bool {
	for _, token := range tokens {
		if strings.HasPrefix(token, prefix) {
			return true
		}
	}
	return false
}

// tuiSession drives one interactive enver process over a pty.
type tuiSession struct {
	t      *testing.T
	ptmx   *os.File
	tty    *os.File
	cmd    *exec.Cmd
	screen *syncBuffer
	done   chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
}

// startTUI runs the built binary with args on a sized pty, answering the
// terminal questions through keys.
func startTUI(t *testing.T, s *sandbox, args ...string) *tuiSession {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 40, Cols: 120}); err != nil {
		_ = ptmx.Close()
		_ = tty.Close()
		t.Skipf("cannot size the pty: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := exec.CommandContext(ctx, enverBin, args...)
	cmd.Dir = s.project
	cmd.Env = s.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if err := cmd.Start(); err != nil {
		cancel()
		_ = ptmx.Close()
		_ = tty.Close()
		t.Fatal(err)
	}
	a := &tuiSession{t: t, ptmx: ptmx, tty: tty, cmd: cmd, screen: &syncBuffer{}, done: make(chan struct{}), ctx: ctx, cancel: cancel}
	go func() {
		defer close(a.done)
		_, _ = io.Copy(a.screen, ptmx)
	}()
	t.Cleanup(func() {
		cancel()
		_ = ptmx.Close()
		_ = tty.Close()
		_ = cmd.Wait()
		<-a.done
	})
	return a
}

func startAdd(t *testing.T, s *sandbox, name string) *tuiSession {
	t.Helper()
	return startTUI(t, s, "add", name)
}

func startEdit(t *testing.T, s *sandbox, name string) *tuiSession {
	t.Helper()
	return startTUI(t, s, "edit", name)
}

func (a *tuiSession) wait(want string) {
	a.t.Helper()
	waitForScreen(a.t, a.screen, want)
}

func (a *tuiSession) keys(keys string) {
	a.t.Helper()
	typeKeys(a.t, a.ptmx, keys)
}

// enter types one env card and submits it.
func (a *tuiSession) enter(name, value string) {
	a.t.Helper()
	for _, c := range name {
		a.keys(string(c))
	}
	a.keys("\t")
	for _, c := range value {
		a.keys(string(c))
	}
	a.keys("\t")
	a.keys("\r")
}

// replaceValue clears the value field a card seeded, types value, and submits.
// The card opens on the name field; the cursor rides at the end of the seed.
func (a *tuiSession) replaceValue(value string) {
	a.t.Helper()
	a.keys("\t")
	a.keys("\x15") // ctrl+u: drop the seeded value
	for _, c := range value {
		a.keys(string(c))
	}
	a.keys("\t")
	a.keys("\r")
}

// finish waits for the process, closes the slave, and drains the screen. It
// fails the test unless the command exited cleanly within the timeout.
func (a *tuiSession) finish() string {
	a.t.Helper()
	err := a.cmd.Wait()
	_ = a.tty.Close()
	<-a.done
	if err != nil || a.ctx.Err() != nil {
		a.t.Fatalf("the session did not finish cleanly: err=%v ctx=%v\n%s", err, a.ctx.Err(), a.screen.String())
	}
	return a.screen.String()
}

// exit waits for a session expected to end on a refusal rather than a clean
// finish, draining the screen so the caller can assert on what it left.
func (a *tuiSession) exit() error {
	err := a.cmd.Wait()
	_ = a.tty.Close()
	<-a.done
	return err
}

var ansiSeqRe = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// plainScreen drops the SGR and cursor sequences so row assertions can span the
// styled icon and its label.
func plainScreen(screen string) string {
	return ansiSeqRe.ReplaceAllString(screen, "")
}

// TestAddPatchBackdropShowsRemoteKeys drives add on a name only remote content
// provides: the collector opens on the remote keys, the typed key is marked as an
// override of one, and the save writes only what the user entered.
func TestAddPatchBackdropShowsRemoteKeys(t *testing.T) {
	s := patchSandbox(t)
	a := startAdd(t, s, "llm/ollama")

	a.wait("Extends")
	a.keys("\r") // confirm the empty extends pick
	a.wait("Variables (0 own · 2 inherited)")
	first := plainScreen(a.screen.String())
	for _, want := range []string{"↳ MODEL = glm", "↳ TEMP = 0.7"} {
		if !strings.Contains(first, want) {
			t.Fatalf("the first frame must show %q as inherited:\n%s", want, first)
		}
	}

	a.enter("MODEL", "llama3")
	a.wait("Variables (1 own · 1 inherited)")
	frame := plainScreen(a.screen.String())
	if !strings.Contains(frame, "↻ MODEL = llama3") {
		t.Fatalf("the typed row must be marked as an override of the inherited key:\n%s", frame)
	}

	a.keys("\r") // blank name finishes the collection
	a.wait(`Set "llm/ollama" as the default profile?`)
	a.keys("n")
	a.keys("\r")
	a.wait("wrote profile")
	a.finish()

	cfg := s.readLocal()
	if !strings.Contains(cfg, "llm/ollama") || !strings.Contains(cfg, "MODEL: llama3") {
		t.Fatalf("the patch copy must carry the typed entry:\n%s", cfg)
	}
	if strings.Contains(cfg, "TEMP") {
		t.Fatalf("the backdrop must not be written into the patch copy:\n%s", cfg)
	}

	r := s.run("show", "llm/ollama")
	if r.ExitCode != 0 {
		t.Fatalf("show: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "MODEL=llama3") || !strings.Contains(r.Stdout, "# from llm/ollama (local)") {
		t.Fatalf("the typed key must win from the local layer:\n%s", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "TEMP=0.7") || !strings.Contains(r.Stdout, "# from llm/ollama (remote:llm)") {
		t.Fatalf("the untouched key must still come from the remote:\n%s", r.Stdout)
	}
}

// TestAddPatchBackdropFoldsMarks pins the mark the remote supplied: overriding a
// remote-marked key in plaintext keeps the key marked, so the saved copy stays
// masked and encrypt-eligible.
func TestAddPatchBackdropFoldsMarks(t *testing.T) {
	s := patchSandbox(t)
	s.plantPatchStore(t, `profiles:
  ollama:
    env:
      ~TOKEN: abc
      MODEL: glm
`)
	requireKeygen(t, s)
	a := startAdd(t, s, "llm/ollama")

	a.wait("Extends")
	a.keys("\r")
	a.wait("Variables (0 own · 2 inherited)")
	a.enter("TOKEN", "fresh-token")
	a.wait("Variables (1 own · 1 inherited)")
	a.keys("\r")
	a.wait(`Set "llm/ollama" as the default profile?`)
	a.keys("n")
	a.keys("\r")
	a.wait("wrote profile")
	// The save introduced a marked plaintext value, so it offers to encrypt it;
	// this test pins the fold of the remote mark, not the sealing.
	a.wait("1 marked value is stored in plaintext. Encrypt it now?")
	a.keys("n")
	a.keys("\r")
	a.wait("Use it:")
	a.finish()

	cfg := s.readLocal()
	if !strings.Contains(cfg, "~TOKEN: fresh-token") {
		t.Fatalf("the written key must keep the remote mark (loader-folded spelling):\n%s", cfg)
	}
	if strings.Contains(cfg, "MODEL") {
		t.Fatalf("the untouched remote key must not be written into the patch copy:\n%s", cfg)
	}

	r := s.run("show", "llm/ollama")
	if r.ExitCode != 0 {
		t.Fatalf("show: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if strings.Contains(r.Stdout, "fresh-token") {
		t.Fatalf("a marked key must be masked by show:\n%s", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "TOKEN=") || !strings.Contains(r.Stdout, "marked, not encrypted") {
		t.Fatalf("show must mask the marked row and say it is not encrypted yet:\n%s", r.Stdout)
	}

	if r := s.run("encrypt", "llm/ollama"); r.ExitCode != 0 {
		t.Fatalf("encrypt: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if cfg := s.readLocal(); !strings.Contains(cfg, "~TOKEN: enc:v4:") {
		t.Fatalf("the inherited mark must make encrypt seal the value:\n%s", cfg)
	}
}

// sealedExport extracts the ciphertext encrypt wrote for key from a config body.
func sealedExport(t *testing.T, cfg, key string) string {
	t.Helper()
	for _, line := range strings.Split(cfg, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "~"+key+": "); ok {
			if !strings.HasPrefix(v, "enc:v4:") {
				t.Fatalf("%s is not ciphertext: %q", key, v)
			}
			return v
		}
	}
	t.Fatalf("no sealed %s in:\n%s", key, cfg)
	return ""
}

// plantForeignCiphertext authors a sealed value under a key that goes away, so
// the sandbox key cannot read the ciphertext it returns: the remote-ciphertext
// fixture both bootstrap-degrade tests share.
func plantForeignCiphertext(t *testing.T, s *sandbox) string {
	t.Helper()
	s.writeLocal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\nprofiles:\n  foreign:\n    env:\n      ~SECRET: planted-secret\n")
	requireKeygen(t, s)
	if r := s.run("encrypt", "foreign"); r.ExitCode != 0 {
		t.Fatalf("encrypt foreign: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cipher := sealedExport(t, s.readLocal(), "SECRET")
	if r := s.run("keygen", "--random", "--force"); r.ExitCode != 0 {
		t.Fatalf("key rotation: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	s.writeLocal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\n")
	return cipher
}

// TestAddPatchBackdropDegradesUndecryptable pins the display seam: remote
// ciphertext the configured key cannot read degrades to a per-key note instead of
// failing the collector, and the user can still save a patch of another key.
func TestAddPatchBackdropDegradesUndecryptable(t *testing.T) {
	s := patchSandbox(t)
	cipher := plantForeignCiphertext(t, s)
	// Sealed remote values always carry the mark, so the fixture does too: the
	// note is visible only because the backdrop drops the mark before display,
	// and keeping the mark would mask the note a reader needs.
	s.plantPatchStore(t, "profiles:\n  ollama:\n    env:\n      MODEL: glm\n      ~SECRET: "+cipher+"\n")

	a := startAdd(t, s, "llm/ollama")
	a.wait("Extends")
	a.keys("\r")
	a.wait("Variables (0 own · 2 inherited)")
	frame := plainScreen(a.screen.String())
	if !strings.Contains(frame, "↳ SECRET = (cannot decrypt: wrong key (remote))") {
		t.Fatalf("the unreadable remote key must degrade to an unmasked note in the frame:\n%s", frame)
	}
	if strings.Contains(frame, "~SECRET") || strings.Contains(frame, "(can…") {
		t.Fatalf("the degraded row must not render under the remote mark:\n%s", frame)
	}
	if got := strings.Count(frame, "note: SECRET cannot be decrypted from the remote"); got != 1 {
		t.Fatalf("the per-key warning must print exactly once, got %d:\n%s", got, frame)
	}

	a.enter("MODEL", "llama3")
	a.wait("Variables (1 own · 1 inherited)")
	a.keys("\r")
	a.wait(`Set "llm/ollama" as the default profile?`)
	a.keys("n")
	a.keys("\r")
	a.wait("wrote profile")
	a.finish()

	cfg := s.readLocal()
	if !strings.Contains(cfg, "MODEL: llama3") || strings.Contains(cfg, "SECRET") {
		t.Fatalf("overriding a different key must save only that key:\n%s", cfg)
	}
}

// TestEditPatchBootstrapOpensOnRemoteBase drives edit on a name only remote
// content provides: the menu opens on the remote keys as inherited rows, the
// notice names the remote whose content the save patches, overriding one key
// marks it as an override, and the written copy carries only what the user
// entered.
func TestEditPatchBootstrapOpensOnRemoteBase(t *testing.T) {
	s := patchSandbox(t)
	e := startEdit(t, s, "llm/ollama")

	e.wait("Edit profile: llm/ollama")
	first := plainScreen(e.screen.String())
	for _, want := range []string{"↳  MODEL = glm", "↳  TEMP = 0.7"} {
		if !strings.Contains(first, want) {
			t.Fatalf("the first frame must list %q as inherited:\n%s", want, first)
		}
	}
	for _, want := range []string{`profile "llm/ollama" comes from remote "llm"`, "saving writes a patch copy here"} {
		if !strings.Contains(first, want) {
			t.Fatalf("the bootstrap notice must say %q:\n%s", want, first)
		}
	}

	e.keys("\r") // open MODEL's inherited row
	e.wait("blank name finishes")
	e.replaceValue("llama3")
	e.wait("MODEL = llama3")
	frame := plainScreen(e.screen.String())
	if !strings.Contains(frame, "↻  MODEL = llama3") {
		t.Fatalf("the overridden row must be marked as an override of the remote key:\n%s", frame)
	}
	if !strings.Contains(frame, "unsaved changes") {
		t.Fatalf("the override must read as an unsaved change:\n%s", frame)
	}

	e.keys("G") // jump to the last row (Done)
	e.keys("\r")
	e.wait("patches remote")
	screen := e.finish()

	if !strings.Contains(screen, `patches remote "llm"`) {
		t.Fatalf("the closing report must name the patched remote:\n%s", screen)
	}
	cfg := s.readLocal()
	if !strings.Contains(cfg, "MODEL: llama3") || strings.Contains(cfg, "TEMP") {
		t.Fatalf("the patch copy must carry only the overridden key:\n%s", cfg)
	}
	if strings.Contains(cfg, "extends") {
		t.Fatalf("the patch copy must not grow a chain of its own:\n%s", cfg)
	}

	r := s.run("show", "llm/ollama")
	if r.ExitCode != 0 {
		t.Fatalf("show: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "MODEL=llama3") || !strings.Contains(r.Stdout, "# from llm/ollama (local)") {
		t.Fatalf("the overridden key must win from the local layer:\n%s", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "TEMP=0.7") || !strings.Contains(r.Stdout, "# from llm/ollama (remote:llm)") {
		t.Fatalf("the untouched key must still come from the remote:\n%s", r.Stdout)
	}
}

func requireRemoteOnly(t *testing.T, s *sandbox) {
	t.Helper()
	r := s.run("show", "llm/ollama")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "MODEL=glm") || !strings.Contains(r.Stdout, "# from llm/ollama (remote:llm)") || strings.Contains(r.Stdout, "(local)") || strings.Contains(s.readLocal(), "llm/ollama:") {
		t.Fatal("expected the remote profile without a local patch")
	}
}

func TestEditCancelledRemotePatch(t *testing.T) {
	for _, action := range []string{"Esc", "Discard", "empty Done then Esc"} {
		t.Run(action, func(t *testing.T) {
			s := patchSandbox(t)
			before := s.readLocal()
			e := startEdit(t, s, "llm/ollama")
			e.wait("Edit profile: llm/ollama")
			switch action {
			case "Discard":
				e.keys("\r")
				e.wait("blank name finishes")
				e.replaceValue("other")
				e.wait("unsaved changes")
			case "empty Done then Esc":
				e.keys("G")
				e.keys("\r")
				e.wait("a profile needs at least one env var")
			}
			e.keys("\x1b")
			if action == "Discard" {
				e.wait("Discard unsaved changes and exit?")
				e.keys("y")
				e.keys("\r")
			}
			screen := e.finish()
			if strings.Contains(screen, "updated profile") || strings.Contains(screen, "patches remote") || strings.Contains(screen, "no changes") || s.readLocal() != before {
				t.Fatal("cancel reported a result or wrote a save")
			}
			requireRemoteOnly(t, s)
		})
	}
}

func TestEditRemoveRemotePatch(t *testing.T) {
	s := patchSandbox(t)
	s.writeLocal(s.readLocal() + "profiles:\n  llm/ollama:\n    env:\n      MODEL: other\n")
	e := startEdit(t, s, "llm/ollama")
	e.wait("Edit profile: llm/ollama")
	e.keys("G")
	e.keys("k") // Delete profile, just above Done
	e.keys("\r")
	e.wait(`Delete profile "llm/ollama"?`)
	e.keys("y")
	e.keys("\r")
	e.wait("unsaved changes")
	e.keys("G")
	e.keys("\r")
	screen := e.finish()
	if !strings.Contains(screen, `removed profile "llm/ollama"`) || strings.Contains(screen, "updated profile") || strings.Contains(screen, "patches remote") {
		t.Fatal("deleting the patch must report only removal")
	}
	requireRemoteOnly(t, s)
}

func TestAddUnchanged(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles: {p: {env: {A: one}}}\n")
	before := s.readLocal()
	a := startAdd(t, s, "p")
	a.wait("Extends")
	a.keys("\r")
	a.wait("blank name finishes")
	a.keys("\r")
	a.wait(`Set "p" as the default profile?`)
	a.keys("n")
	a.keys("\r")
	screen := a.finish()
	if !strings.Contains(screen, "no changes") || strings.Contains(screen, "wrote profile") || strings.Contains(screen, "Use it:") || before != s.readLocal() {
		t.Fatal("unchanged add must not report a write")
	}
}

func TestEditUnchangedEncryptNow(t *testing.T) {
	for _, action := range []string{"cancel", "decline", "failure"} {
		t.Run(action, func(t *testing.T) {
			s := newSandbox(t)
			s.writeLocal("profiles: {p: {env: {~A: one}}}\n")
			before := s.readLocal()
			e := startEdit(t, s, "p")
			e.wait("Edit profile: p")
			for range 4 {
				e.keys("j")
			}
			e.keys("\r")
			e.wait("Encrypt now")
			e.keys("\x1b[B")
			e.keys(" ")
			e.keys("\r")
			if action == "cancel" {
				e.keys("\x1b")
			} else {
				if action == "failure" {
					if err := os.MkdirAll(s.keyPath(), 0700); err != nil {
						t.Fatal(err)
					}
				}
				e.keys("G")
				e.keys("\r")
				if action == "decline" {
					e.wait("No encryption key found. Create one now?")
					e.keys("n")
					e.keys("\r")
				}
			}
			if err := e.exit(); (err != nil) != (action == "failure") || e.ctx.Err() != nil {
				t.Fatalf("unexpected session exit: %v", err)
			}
			screen := e.screen.String()
			if action == "failure" && !strings.Contains(screen, "encrypting secret candidates") {
				t.Fatal("expected an explicit encryption error")
			}
			if strings.Contains(screen, "updated profile") || strings.Contains(screen, `profile "p" saved`) || before != s.readLocal() {
				t.Fatal("Encrypt now with no edits must not claim a profile save")
			}
		})
	}
}

// TestEditPatchCopyKeepsRemoteBase pins the steady state: once the copy
// exists, edit still opens on the remote's keys as inherited rows, marks the
// copy's entry as an override. Only a write gets a closing patch report.
func TestEditPatchCopyKeepsRemoteBase(t *testing.T) {
	s := patchSandbox(t)
	s.writeLocal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\nprofiles:\n  llm/ollama:\n    env:\n      MODEL: llama3\n")
	e := startEdit(t, s, "llm/ollama")

	e.wait("Edit profile: llm/ollama")
	frame := plainScreen(e.screen.String())
	for _, want := range []string{"↳  TEMP = 0.7", "↻  MODEL = llama3", `is a patch over remote "llm"`} {
		if !strings.Contains(frame, want) {
			t.Fatalf("the steady frame must carry %q:\n%s", want, frame)
		}
	}
	for _, gone := range []string{"comes from remote", "saving writes a patch copy"} {
		if strings.Contains(frame, gone) {
			t.Fatalf("an existing copy must not announce a bootstrap (%q):\n%s", gone, frame)
		}
	}

	e.keys("G") // jump to the last row (Done)
	e.keys("\r")
	screen := e.finish()
	if !strings.Contains(screen, "no changes") || strings.Contains(screen, "patches remote") || strings.Contains(screen, "updated profile") {
		t.Fatal("unchanged Done must not report a patch write")
	}
	if cfg := s.readLocal(); !strings.Contains(cfg, "MODEL: llama3") || strings.Contains(cfg, "TEMP") {
		t.Fatalf("the no-op edit must leave the copy alone:\n%s", cfg)
	}
}

// TestEditBootstrapThenEditKeepsTheBase pins the transition: the frame after
// the bootstrap's save lists the same rows the bootstrap did.
func TestEditBootstrapThenEditKeepsTheBase(t *testing.T) {
	s := patchSandbox(t)
	first := startEdit(t, s, "llm/ollama")
	first.wait("Edit profile: llm/ollama")
	first.keys("\r") // open MODEL's inherited row
	first.wait("blank name finishes")
	first.replaceValue("llama3")
	first.wait("MODEL = llama3")
	first.keys("G")
	first.keys("\r")
	first.wait("patches remote")
	first.finish()

	e := startEdit(t, s, "llm/ollama")
	e.wait("Edit profile: llm/ollama")
	frame := plainScreen(e.screen.String())
	for _, want := range []string{"↳  TEMP = 0.7", "↻  MODEL = llama3", `is a patch over remote "llm"`} {
		if !strings.Contains(frame, want) {
			t.Fatalf("the reopened copy must still carry %q:\n%s", want, frame)
		}
	}
	e.keys("G")
	e.keys("\r")
	e.wait("no changes")
	e.finish()
}

// TestEditPatchCopyWithUnresolvableBase pins the one base a session cannot
// show: the remote's chain is broken, so the notice still prints, the note
// follows it, no base row is listed, Delete profile stays offered, and Done
// still reports the remote the copy patches after a real edit.
func TestEditPatchCopyWithUnresolvableBase(t *testing.T) {
	s := patchSandbox(t)
	// The broken chain must stay inside the remote's own namespace, so the load
	// accepts the content and the backdrop resolution is what fails: a target
	// outside the file is a projection refusal before any session opens.
	s.plantPatchStore(t, "profiles:\n  ollama:\n    extends: loop\n    env:\n      MODEL: glm\n  loop:\n    extends: ollama\n")
	s.writeLocal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\nprofiles:\n  llm/ollama:\n    env:\n      MODEL: llama3\n")
	e := startEdit(t, s, "llm/ollama")

	e.wait("Edit profile: llm/ollama")
	frame := plainScreen(e.screen.String())
	for _, want := range []string{`is a patch over remote "llm"`, `remote base for "llm/ollama" is unresolvable`, "Delete profile"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("the frame must carry %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "↳") {
		t.Fatalf("an unresolvable base must list no inherited rows:\n%s", frame)
	}

	e.keys("\r")
	e.wait("blank name finishes")
	e.replaceValue("other")
	e.wait("unsaved changes")
	e.keys("G")
	e.keys("\r")
	e.wait("patches remote")
	screen := e.finish()
	if !strings.Contains(screen, `patches remote "llm"`) {
		t.Fatalf("Done must still report the patched remote:\n%s", screen)
	}
}

// TestEditGlobalCopyOfLocalRecordStaysPlain pins the --global rule on an
// existing copy: a record only the local file declares gives the global copy
// no base — no remote rows, no notice, no report line, and no refusal.
func TestEditGlobalCopyOfLocalRecordStaysPlain(t *testing.T) {
	s := patchSandbox(t)
	s.writeGlobal("profiles:\n  llm/ollama:\n    env:\n      MODEL: llama3\n")
	e := startTUI(t, s, "edit", "--global", "llm/ollama")

	e.wait("Edit profile: llm/ollama")
	frame := plainScreen(e.screen.String())
	for _, gone := range []string{"↳", "patch over remote", "comes from remote"} {
		if strings.Contains(frame, gone) {
			t.Fatalf("a global copy of a locally declared record must stay plain (%q):\n%s", gone, frame)
		}
	}
	if !strings.Contains(frame, "MODEL = llama3") {
		t.Fatalf("the copy's own row must be listed:\n%s", frame)
	}

	const updatedModel = "new-model"
	e.keys("\r")
	e.wait("blank name finishes")
	e.replaceValue(updatedModel)
	e.wait("unsaved changes")
	e.keys("G")
	e.keys("\r")
	screen := e.finish()
	if !strings.Contains(screen, `updated profile "llm/ollama"`) {
		t.Fatal("the save must report the updated profile")
	}
	if !strings.Contains(s.readFile(s.configPath()), "MODEL: "+updatedModel+"\n") {
		t.Fatal("the edited value was not saved to the global config")
	}
	if strings.Contains(screen, "patches remote") {
		t.Fatalf("a plain edit must not report a patched remote:\n%s", screen)
	}
}

// TestExtendsPickerOffersOtherProfiles pins what the extends pickers list: the
// config's other profiles as rows, so a parent can be chosen rather than only
// skipped. A seed the picker does not offer is appended as an external row
// behind them, never offered instead of them.
func TestExtendsPickerOffersOtherProfiles(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("profiles:\n  base:\n    env:\n      A: \"1\"\n  ci:\n    extends: base\n    env:\n      B: \"2\"\n  plain:\n    env:\n      C: \"3\"\ndefault: ci\n")

	a := startAdd(t, s, "fresh")
	a.wait("Extends")
	frame := plainScreen(a.screen.String())
	for _, want := range []string{"base", "ci (extends → base)", "plain"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("a new profile's extends picker must offer %q:\n%s", want, frame)
		}
	}
	a.keys("\x1b")
	_ = a.exit()

	e := startTUI(t, s, "edit", "--global", "ci")
	e.wait("Edit profile: ci")
	e.keys("g") // the first row: the own variable
	e.keys("j") // the inherited variable
	e.keys("j") // Add variable
	e.keys("j") // Change extends…
	e.keys("\r")
	e.wait("Edit extends for ci")
	frame = plainScreen(e.screen.String())
	for _, want := range []string{"base", "plain"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("edit's extends picker must offer %q beside the current parent:\n%s", want, frame)
		}
	}
	if !strings.Contains(frame, "Back") {
		t.Fatalf("edit's extends picker must keep its Back row:\n%s", frame)
	}
	e.keys("\x1b") // back to the menu without a change
	e.wait("Edit profile: ci")
	e.keys("G")
	e.keys("\r")
	e.finish()
}

// TestEditPatchBootstrapDegradesUndecryptable pins the display seam in edit:
// remote ciphertext the configured key cannot read degrades to the note the menu
// can show instead of failing the session, and the save still writes the patch of
// another key alone.
func TestEditPatchBootstrapDegradesUndecryptable(t *testing.T) {
	s := patchSandbox(t)
	cipher := plantForeignCiphertext(t, s)
	s.plantPatchStore(t, "profiles:\n  ollama:\n    env:\n      MODEL: glm\n      ~SECRET: "+cipher+"\n")

	e := startEdit(t, s, "llm/ollama")
	e.wait("Edit profile: llm/ollama")
	frame := plainScreen(e.screen.String())
	if !strings.Contains(frame, "↳  SECRET = (cannot decrypt: wrong key (remote))") {
		t.Fatalf("the unreadable remote key must degrade to an unmasked note in the frame:\n%s", frame)
	}
	if strings.Contains(frame, "~SECRET") {
		t.Fatalf("the degraded row must not render under the remote mark:\n%s", frame)
	}
	if got := strings.Count(frame, "note: SECRET cannot be decrypted from the remote"); got != 1 {
		t.Fatalf("the per-key warning must print exactly once, got %d:\n%s", got, frame)
	}

	e.keys("\r") // open MODEL's inherited row
	e.wait("blank name finishes")
	e.replaceValue("llama3")
	e.wait("MODEL = llama3")
	e.keys("G") // jump to the last row (Done)
	e.keys("\r")
	e.wait("patches remote")
	e.finish()

	cfg := s.readLocal()
	if !strings.Contains(cfg, "MODEL: llama3") || strings.Contains(cfg, "SECRET") {
		t.Fatalf("overriding a different key must save only that key:\n%s", cfg)
	}
}

// TestEditDegradedRowDoesNotWriteNote pins the persistence half of the display
// seam: selecting the degraded inherited row keeps its card shut and reports why,
// so the note the menu shows can never be confirmed into the local copy as the
// variable's value. The save still writes the other key, and show keeps degrading
// the remote secret.
func TestEditDegradedRowDoesNotWriteNote(t *testing.T) {
	s := patchSandbox(t)
	cipher := plantForeignCiphertext(t, s)
	s.plantPatchStore(t, "profiles:\n  ollama:\n    env:\n      MODEL: glm\n      ~SECRET: "+cipher+"\n")

	e := startEdit(t, s, "llm/ollama")
	e.wait("Edit profile: llm/ollama")

	e.keys("\r") // open MODEL's inherited row
	e.wait("blank name finishes")
	e.replaceValue("llama3")
	e.wait("MODEL = llama3")

	e.keys("j") // the degraded inherited row
	e.keys("\r")
	e.wait("cannot decrypt: no key")

	e.keys("G") // jump to the last row (Done)
	e.keys("\r")
	e.wait("patches remote")
	e.finish()

	cfg := s.readLocal()
	if strings.Contains(cfg, "(cannot decrypt") {
		t.Fatalf("the degraded note must not be written as a value:\n%s", cfg)
	}
	if strings.Contains(cfg, "SECRET") {
		t.Fatalf("the degraded row must not be staged as an own key:\n%s", cfg)
	}
	if !strings.Contains(cfg, "MODEL: llama3") {
		t.Fatalf("the override of the other key must still save:\n%s", cfg)
	}

	r := s.run("show", "llm/ollama")
	if r.ExitCode != 0 {
		t.Fatalf("show: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "SECRET=(cannot decrypt: wrong key (remote))") {
		t.Fatalf("show must still degrade the remote secret:\n%s", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "MODEL=llama3") {
		t.Fatalf("the saved override must win from the local layer:\n%s", r.Stdout)
	}
}

// TestEditAddCompletionOffersRemoteNames pins discoverability: the two commands
// that bootstrap a patch copy offer the names remote content projects, beside
// the target's own names, and under --file they offer the file's own projection
// with nothing from the user layer. An unpulled record contributes no name.
func TestEditAddCompletionOffersRemoteNames(t *testing.T) {
	s := patchCompletionSandbox(t)
	for _, sub := range []string{"add", "edit"} {
		r := s.run("__complete", sub, "")
		if r.ExitCode != 0 {
			t.Fatalf("%s: exit = %d, stderr: %s", sub, r.ExitCode, r.Stderr)
		}
		tokens := completionTokens(r.Stdout)
		for _, want := range []string{"own", "llm/ollama"} {
			if !slices.Contains(tokens, want) {
				t.Errorf("%s completion = %q, want %q", sub, tokens, want)
			}
		}
		if hasPrefixToken(tokens, "ghost/") {
			t.Errorf("%s completion = %q, an unpulled record must contribute no name", sub, tokens)
		}
	}

	s.plantPatchFile(t)
	fileEdit := s.run("__complete", "edit", "--file", "team.yaml", "")
	if fileEdit.ExitCode != 0 {
		t.Fatalf("edit --file: exit = %d, stderr: %s", fileEdit.ExitCode, fileEdit.Stderr)
	}
	tokens := completionTokens(fileEdit.Stdout)
	for _, want := range []string{"t", "r/default"} {
		if !slices.Contains(tokens, want) {
			t.Fatalf("edit --file completion = %q, want %q", tokens, want)
		}
	}
	for _, gone := range []string{"own", "llm/ollama"} {
		if slices.Contains(tokens, gone) {
			t.Fatalf("edit --file completion = %q, must not carry the user layer's %q", tokens, gone)
		}
	}
}

// TestMutatorCompletionStaysTargetScoped pins the other half: every mutator that
// cannot bootstrap a patch offers the names either user layer holds — a write
// goes to whichever layer holds the profile — but never a remote-projected
// name the mutator would refuse. edit also offers the remote projection.
func TestMutatorCompletionStaysTargetScoped(t *testing.T) {
	s := patchCompletionSandbox(t)
	s.writeGlobal("profiles:\n  g:\n    env:\n      G: \"1\"\n")

	strict := []string{"remove", "rename", "duplicate", "default", "encrypt", "decrypt"}
	for _, sub := range strict {
		r := s.run("__complete", sub, "")
		if r.ExitCode != 0 {
			t.Fatalf("%s: exit = %d, stderr: %s", sub, r.ExitCode, r.Stderr)
		}
		tokens := completionTokens(r.Stdout)
		for _, want := range []string{"own", "g"} {
			if !slices.Contains(tokens, want) {
				t.Errorf("%s completion = %q, want the user layers' name %q", sub, tokens, want)
			}
		}
		if slices.Contains(tokens, "llm/ollama") {
			t.Errorf("%s completion = %q, must not offer the remote-projected name", sub, tokens)
		}
		if hasPrefixToken(tokens, "ghost/") {
			t.Errorf("%s completion = %q, an unpulled record must contribute no name", sub, tokens)
		}
	}

	edit := s.run("__complete", "edit", "")
	if edit.ExitCode != 0 {
		t.Fatalf("edit: exit = %d, stderr: %s", edit.ExitCode, edit.Stderr)
	}
	tokens := completionTokens(edit.Stdout)
	if !slices.Contains(tokens, "g") {
		t.Errorf("edit completion = %q, want the global profile %q: the edit goes to the layer holding it", tokens, "g")
	}
	if hasPrefixToken(tokens, "ghost/") {
		t.Errorf("edit completion = %q, an unpulled record must contribute no name", tokens)
	}
}

// TestAddCompletionHidesNestedProjectedNames pins the nested-name half of the
// filter: add refuses a name with more than one slash, so the name a nested
// record projects must stay out of its offers, while edit accepts and writes
// such a name and keeps offering it.
func TestAddCompletionHidesNestedProjectedNames(t *testing.T) {
	s := newSandbox(t)
	s.plantNestedPatchFile(t)

	add := s.run("__complete", "add", "--file", "team.yaml", "")
	if add.ExitCode != 0 {
		t.Fatalf("add --file: exit = %d, stderr: %s", add.ExitCode, add.Stderr)
	}
	if tokens := completionTokens(add.Stdout); slices.Contains(tokens, "team/llm/profile") {
		t.Fatalf("add --file completion = %q, must not offer a nested name it refuses", tokens)
	}

	edit := s.run("__complete", "edit", "--file", "team.yaml", "")
	if edit.ExitCode != 0 {
		t.Fatalf("edit --file: exit = %d, stderr: %s", edit.ExitCode, edit.Stderr)
	}
	if tokens := completionTokens(edit.Stdout); !slices.Contains(tokens, "team/llm/profile") {
		t.Fatalf("edit --file completion = %q, want the nested projected name", tokens)
	}
}

// TestAddCompletionHidesNestedTargetNames pins the other half of the add
// filter: add refuses a name with more than one slash wherever the name comes
// from, so a nested name the write target itself declares must stay out of its
// offers, while edit accepts and writes such a name and keeps offering it.
func TestAddCompletionHidesNestedTargetNames(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  team/llm/own:\n    env:\n      A: \"1\"\n")

	add := s.run("__complete", "add", "")
	if add.ExitCode != 0 {
		t.Fatalf("add: exit = %d, stderr: %s", add.ExitCode, add.Stderr)
	}
	if tokens := completionTokens(add.Stdout); slices.Contains(tokens, "team/llm/own") {
		t.Fatalf("add completion = %q, must not offer a nested name it refuses", tokens)
	}

	edit := s.run("__complete", "edit", "")
	if edit.ExitCode != 0 {
		t.Fatalf("edit: exit = %d, stderr: %s", edit.ExitCode, edit.Stderr)
	}
	if tokens := completionTokens(edit.Stdout); !slices.Contains(tokens, "team/llm/own") {
		t.Fatalf("edit completion = %q, want the nested name the target declares", tokens)
	}
}

// TestGlobalCompletionHidesInvisibleRecord pins the -g half of the filter: the
// global bootstrap is refused a record the global file does not declare, so
// completion must not offer the name a record only the local file declares, and
// must still offer it once the global file declares the same record.
func TestGlobalCompletionHidesInvisibleRecord(t *testing.T) {
	local := patchSandbox(t)
	declared := patchSandbox(t)
	declared.writeGlobal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\n")

	for _, sub := range []string{"add", "edit"} {
		hidden := local.run("__complete", sub, "-g", "")
		if hidden.ExitCode != 0 {
			t.Fatalf("%s -g: exit = %d, stderr: %s", sub, hidden.ExitCode, hidden.Stderr)
		}
		if tokens := completionTokens(hidden.Stdout); slices.Contains(tokens, "llm/ollama") {
			t.Errorf("%s -g completion = %q, must not offer a name only the local record projects", sub, tokens)
		}

		ok := declared.run("__complete", sub, "-g", "")
		if ok.ExitCode != 0 {
			t.Fatalf("%s -g with the record global: exit = %d, stderr: %s", sub, ok.ExitCode, ok.Stderr)
		}
		if tokens := completionTokens(ok.Stdout); !slices.Contains(tokens, "llm/ollama") {
			t.Errorf("%s -g completion = %q, want the record the global file declares", sub, tokens)
		}
	}
}

// TestPatchBootstrapIsModeBlind pins that the publish mark never reaches the
// writer: a publish-marked --file target offers a remote-projected name to add
// and accepts the bootstrap write exactly as an unmarked target does, and the
// file that leaves behind is what validate --strict refuses. The mark says how a
// file is judged, not what a mutator may write, so validate — not the writer —
// is the seam that reports the non-bare name the write produced.
func TestPatchBootstrapIsModeBlind(t *testing.T) {
	s := newSandbox(t)
	s.plantBootstrapFile(t, true)

	r := s.run("__complete", "add", "--file", "team.yaml", "")
	if r.ExitCode != 0 {
		t.Fatalf("completion: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if tokens := completionTokens(r.Stdout); !slices.Contains(tokens, "llm/ollama") {
		t.Fatalf("add --file completion = %q, want the published name on offer", tokens)
	}

	a := startTUI(t, s, "add", "--file", "team.yaml", "llm/ollama")
	a.wait("Extends")
	a.keys("\r") // confirm the empty extends pick
	a.wait("Variables (0 own · 2 inherited)")
	a.enter("MODEL", "llama3")
	a.wait("Variables (1 own · 1 inherited)")
	a.keys("\r") // blank name finishes the collection
	a.wait(`Set "llm/ollama" as the default profile?`)
	a.keys("n")
	a.keys("\r")
	a.wait("wrote profile")
	a.finish()

	cfg := s.readFile(filepath.Join(s.project, "team.yaml"))
	if !strings.Contains(cfg, "publish: true") {
		t.Fatalf("the mark must survive the write it did not gate:\n%s", cfg)
	}
	if !strings.Contains(cfg, "llm/ollama") || !strings.Contains(cfg, "MODEL: llama3") || strings.Contains(cfg, "TEMP") {
		t.Fatalf("the bootstrap must write a minimal patch over the published name:\n%s", cfg)
	}

	v := s.run("validate", "--strict", "team.yaml")
	if v.ExitCode != 3 {
		t.Fatalf("validate: exit = %d, stdout: %s, stderr: %s", v.ExitCode, v.Stdout, v.Stderr)
	}
	if !strings.Contains(v.Stdout, `team.yaml: error: profile "llm/ollama" is not a bare upstream profile name`) {
		t.Fatalf("validate must name the non-bare profile the blind write produced:\n%s", v.Stdout)
	}
}

// TestOtherMutatorsRefuseRemoteOnlyNames pins the refusals the bootstrap leaves
// unchanged: every mutator that cannot write the patch copy still exits non-zero
// on a remote-only name with the message its verb calls for, the --file spelling
// of the suggested command included, and none of them leaves the target file
// changed by a byte. The command is the next step, so it goes on the line after
// the fact, ready to copy, with no quotes around it. Deleting intents — remove,
// rename, duplicate — point at the command that removes the remote content; the
// rest point at the patch copy. Every verb is checked even when an earlier one
// fails, so one run proves all six.
//
// The code is the configuration code: a name the user's own files do not hold
// is a problem in the configuration, the same as any other missing profile,
// wherever a remedy points.
func TestOtherMutatorsRefuseRemoteOnlyNames(t *testing.T) {
	s := newSandbox(t)
	s.plantBootstrapFile(t, false)
	target := filepath.Join(s.project, "team.yaml")
	before := s.readFile(target)
	const want = "enver: profile \"llm/ollama\" comes from remote \"llm\" and has no copy here; add a patch copy first\n" +
		"  hint: enver add --file team.yaml llm/ollama\n"
	const wantPull = "enver: profile \"llm/ollama\" comes from remote \"llm\" and has no copy here\n" +
		"  hint: enver remote rm --file team.yaml llm\n"
	for _, c := range []struct {
		verb string
		args []string
		want string
	}{
		{"remove", []string{"remove", "--yes", "--file", "team.yaml", "llm/ollama"}, wantPull},
		{"rename", []string{"rename", "--file", "team.yaml", "llm/ollama", "mine"}, wantPull},
		{"duplicate", []string{"duplicate", "--file", "team.yaml", "llm/ollama", "mine"}, wantPull},
		{"default", []string{"default", "--file", "team.yaml", "llm/ollama"}, want},
		{"encrypt", []string{"encrypt", "--file", "team.yaml", "llm/ollama"}, want},
		{"decrypt", []string{"decrypt", "--file", "team.yaml", "llm/ollama"}, want},
	} {
		r := s.run(c.args...)
		if r.ExitCode != 3 {
			t.Errorf("%s: exit = %d, stderr: %s", c.verb, r.ExitCode, r.Stderr)
			continue
		}
		if r.Stderr != c.want {
			t.Errorf("%s: stderr = %q, want %q", c.verb, r.Stderr, c.want)
		}
		if after := s.readFile(target); after != before {
			t.Errorf("%s: a refused mutator must leave the target byte-identical:\n%s", c.verb, after)
		}
	}
}

// TestRemoteOnlyRefusalNamesTopLevelRecord pins that the delete refusal names a
// record a removal can take: remote rm takes top-level records only, so a profile
// under the nested record team/llm must be pointed at team. A missing profile
// leaves with the configuration code.
func TestRemoteOnlyRefusalNamesTopLevelRecord(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("remotes:\n  team:\n    url: https://example.com/team.yaml\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team.yaml"), "remotes:\n  llm:\n    url: https://example.com/team/llm.yaml\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team.meta"), "url: https://example.com/team.yaml\npulled-at: 2026-11-15T10:00:00Z\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team", "llm.yaml"), "profiles:\n  profile:\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team", "llm.meta"), "url: https://example.com/team/llm.yaml\npulled-at: 2026-11-15T10:00:00Z\n")

	r := s.run("remove", "--yes", "team/llm/profile")
	if r.ExitCode != 3 {
		t.Fatalf("exit = %d, stdout: %s, stderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "  hint: enver remote rm team\n") {
		t.Fatalf("the refusal must name the top-level record a removal removes:\n%s", r.Stderr)
	}
	if strings.Contains(r.Stderr, "remote rm team/llm") {
		t.Fatalf("remote rm refuses a nested record, so the hint must not name one:\n%s", r.Stderr)
	}
}

// TestEditPatchBootstrapRefusesGlobalInvisibleRecord pins the -g guard: the
// global patch copy is read against the global file everywhere else, so the
// bootstrap may only open over a record that file declares itself. A record only
// the local file declares is refused before the menu opens, leaving both files
// untouched, while a global file declaring the same record opens the bootstrap
// exactly as a local write does.
func TestEditPatchBootstrapRefusesGlobalInvisibleRecord(t *testing.T) {
	s := patchSandbox(t)
	e := startTUI(t, s, "edit", "--global", "llm/ollama")
	waitForScreen(t, e.screen, "not declared by the global config")
	if err := e.exit(); err == nil {
		t.Fatalf("a global patch over a locally declared record must exit non-zero:\n%s", plainScreen(e.screen.String()))
	}
	screen := plainScreen(e.screen.String())
	if !strings.Contains(screen, `profile "llm/ollama" comes from remote "llm" not declared by the global config`) {
		t.Fatalf("the refusal must say the record is not the global config's:\n%s", screen)
	}
	if !strings.Contains(screen, "re-run without -g") {
		t.Fatalf("the refusal must point at dropping -g:\n%s", screen)
	}
	if cfg := s.readLocal(); strings.Contains(cfg, "llm/ollama") {
		t.Fatalf("a refused bootstrap must write nothing:\n%s", cfg)
	}

	ok := patchSandbox(t)
	ok.writeGlobal("remotes:\n  llm:\n    url: " + patchRemoteURL + "\n")
	o := startTUI(t, ok, "edit", "--global", "llm/ollama")
	o.wait("saving writes a patch copy here")
	// The notice is printed before the menu program starts, and only that
	// program puts the terminal in raw mode: a ctrl+c typed before the menu
	// frame is up is echoed and dropped by the line discipline, and the
	// session then waits for a key that never arrives. Wait for the frame.
	o.wait("Edit profile: llm/ollama")
	o.keys("\x03") // ctrl+c: cancel the session without writing
	o.finish()
}

// TestPatchRecordRefusalNamesTopLevelRecord pins that the -g patch refusal names
// a record the global file can declare: a remotes entry takes a single-level
// name, so a profile under the nested record team/llm must be pointed at team.
func TestPatchRecordRefusalNamesTopLevelRecord(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("remotes:\n  team:\n    url: https://example.com/team.yaml\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team.yaml"), "remotes:\n  llm:\n    url: https://example.com/team/llm.yaml\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team.meta"), "url: https://example.com/team.yaml\npulled-at: 2026-11-15T10:00:00Z\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team", "llm.yaml"), "profiles:\n  profile:\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.remotesDir(), "team", "llm.meta"), "url: https://example.com/team/llm.yaml\npulled-at: 2026-11-15T10:00:00Z\n")

	e := startTUI(t, s, "edit", "--global", "team/llm/profile")
	waitForScreen(t, e.screen, "not declared by the global config")
	if err := e.exit(); err == nil {
		t.Fatalf("a global patch over a locally declared record must exit non-zero:\n%s", plainScreen(e.screen.String()))
	}
	screen := plainScreen(e.screen.String())
	if !strings.Contains(screen, `profile "team/llm/profile" comes from remote "team" not declared by the global config`) {
		t.Fatalf("the refusal must name the top-level record the global file can declare:\n%s", screen)
	}
	if strings.Contains(screen, `remote "team/llm"`) {
		t.Fatalf("a remotes entry cannot carry a slash, so the refusal must not name a nested record:\n%s", screen)
	}
}
