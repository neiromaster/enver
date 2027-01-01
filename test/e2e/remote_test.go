package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
)

// remoteBody is the config the fake repository publishes: a provider profile and
// a model profile extending it from the same file, which is the shape a pull
// projects into the record's namespace.
const remoteBody = `profiles:
  ollama:
    env:
      OLLAMA_HOST: http://localhost:11434
      OLLAMA_MODEL_SERIES: v0.5
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder:32b
`

// pulledPatch is the user layer's patch of a projected profile: one secret key,
// which composes with everything the remote supplies.
const pulledPatch = `profiles:
  llm/ollama:
    env:
      OLLAMA_API_KEY: sk-live
`

// serveRepo starts a fake repository over TLS and makes the sandbox trust its
// certificate. enver fetches https only, so the certificate is trusted rather
// than bypassed: Go reads SSL_CERT_FILE for that on Unix. The server listens on
// loopback, which a pull refuses unless --allow-private is passed, so a pull
// against it passes the flag.
func serveRepo(t *testing.T, s *sandbox, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/llm.yaml" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	certPath := filepath.Join(t.TempDir(), "repo.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(certPath, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	// The developer's own SSL_CERT_FILE would otherwise shadow the sandbox's, so
	// the trust anchor is installed rather than appended.
	s.dropEnv("SSL_CERT_FILE", "SSL_CERT_DIR")
	s.setEnv("SSL_CERT_FILE", certPath)
	return srv
}

// remotesDir is where pulled content and its provenance live.
func (s *sandbox) remotesDir() string {
	return filepath.Join(s.home, ".config", "enver", "remotes")
}

// seedPulledRemote writes what a pull leaves on disk: the pristine content, the
// sidecar recording where it came from, and the record declaring it.
func (s *sandbox) seedPulledRemote(name, url, body string) {
	s.t.Helper()
	s.seedCache(s.remotesDir(), name, url, body)
	s.writeGlobal("remotes:\n  " + name + ":\n    url: " + url + "\n")
}

// TestE2ERemotePull drives the remote story through the binary: register a
// source, patch a projected profile, run the composed env, re-pull, notice a
// record that moved away from its content, and remove the record. Registration
// and re-fetch need a real fetch, and enver fetches https only — the fake
// repository's certificate is trusted through SSL_CERT_FILE, which Go reads on
// Unix and not on Windows. Windows therefore seeds the artifacts a pull leaves
// behind and skips the fetch-only assertions; every step after the pull still
// runs there.
func TestE2ERemotePull(t *testing.T) {
	s := newSandbox(t)
	liveFetch := runtime.GOOS != "windows"

	var source string
	if liveFetch {
		srv := serveRepo(t, s, remoteBody)
		source = srv.URL + "/llm.yaml"
		r := s.run("remote", "add", source, "--as", "llm", "--yes", "--allow-private")
		if r.ExitCode != 0 {
			t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
		}
		for _, want := range []string{`✓ llm ← ` + source, "llm/ollama", "llm/qwen", "next: enver x"} {
			if !strings.Contains(r.Stdout, want) {
				t.Fatalf("pull summary misses %q:\n%s", want, r.Stdout)
			}
		}
		if rec := s.readFile(s.configPath()); !strings.Contains(rec, "remotes:") || !strings.Contains(rec, "url: "+source) {
			t.Fatalf("registration must write the record to the global config, got:\n%s", rec)
		}
		// Stored content is the pristine upstream copy: what the user diffs
		// against the URL has to be exactly what the repo publishes.
		if got := s.readFile(filepath.Join(s.remotesDir(), "llm.yaml")); got != remoteBody {
			t.Fatalf("stored content is not the fetched bytes:\n%q", got)
		}
	} else {
		source = "https://example.com/llm.yaml"
		s.seedPulledRemote("llm", source, remoteBody)
	}

	// The project's local file patches the projected provider profile.
	s.writeLocal(pulledPatch)

	// Composed: the remote supplies the endpoint and the series, the patch
	// supplies the key, and the model profile inherits all of it.
	composed := map[string]string{
		"MODEL":               "qwen2.5-coder:32b",
		"OLLAMA_HOST":         "http://localhost:11434",
		"OLLAMA_MODEL_SERIES": "v0.5",
		"OLLAMA_API_KEY":      "sk-live",
	}
	for _, key := range slices.Sorted(maps.Keys(composed)) {
		r := s.run(append([]string{"x", "llm/qwen", "--"}, childPrinter(key)...)...)
		if r.ExitCode != 0 {
			t.Fatalf("x llm/qwen: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
		}
		if got := strings.TrimSpace(r.Stdout); got != composed[key] {
			t.Fatalf("child %s = %q, want %q (stderr: %s)", key, got, composed[key], r.Stderr)
		}
	}

	// Provenance is what lets a user notice a swapped endpoint: show names the
	// remote layer for the inherited keys and the local layer for the patch.
	shown := s.run("show", "--no-mask", "llm/qwen")
	if shown.ExitCode != 0 {
		t.Fatalf("show: exit = %d, stderr: %s", shown.ExitCode, shown.Stderr)
	}
	for _, want := range []string{"OLLAMA_HOST=http://localhost:11434  # from llm/ollama (remote:llm)", "OLLAMA_API_KEY=sk-live  # from llm/ollama (local)"} {
		if !strings.Contains(shown.Stdout, want) {
			t.Fatalf("show misses %q:\n%s", want, shown.Stdout)
		}
	}

	if liveFetch {
		r := s.run("remote", "update", "llm", "--allow-private")
		if r.ExitCode != 0 {
			t.Fatalf("remote update: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
		}
		if got := s.readFile(s.localPath()); got != pulledPatch {
			t.Fatalf("a re-pull must leave the user layer alone, got:\n%s", got)
		}
		again := s.run(append([]string{"x", "llm/qwen", "--"}, childPrinter("OLLAMA_API_KEY")...)...)
		if again.ExitCode != 0 || strings.TrimSpace(again.Stdout) != "sk-live" {
			t.Fatalf("the patch must survive a re-pull, got %d, %q, stderr: %s", again.ExitCode, again.Stdout, again.Stderr)
		}
	}

	// A record re-pointed by hand serves the stored content offline and says so
	// on stderr: silence here is the failure the sidecar exists to prevent.
	s.writeGlobal("remotes:\n  llm:\n    url: https://example.com/moved.yaml\n")
	diverged := s.run("show", "llm/ollama")
	if diverged.ExitCode != 0 {
		t.Fatalf("show: exit = %d, stderr: %s", diverged.ExitCode, diverged.Stderr)
	}
	for _, want := range []string{`warning: remote "llm"`, "content was fetched from " + source, "https://example.com/moved.yaml"} {
		if !strings.Contains(diverged.Stderr, want) {
			t.Fatalf("stderr misses the divergence warning %q:\n%s", want, diverged.Stderr)
		}
	}

	// Removal deletes the record and its content, and reports the patch profile
	// that now stands alone.
	rm := s.run("remote", "rm", "llm")
	if rm.ExitCode != 0 {
		t.Fatalf("remote rm: exit = %d, stderr: %s", rm.ExitCode, rm.Stderr)
	}
	if !strings.Contains(rm.Stdout, `remote "llm"`) || !strings.Contains(rm.Stdout, "no longer inherits") {
		t.Fatalf("removal must report the orphaned patch:\n%s", rm.Stdout)
	}
	if got := s.readFile(s.configPath()); strings.Contains(got, "moved.yaml") {
		t.Fatalf("the record survived removal:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(s.remotesDir(), "llm.yaml")); !os.IsNotExist(err) {
		t.Fatalf("the last declaration must delete the stored content, stat err: %v", err)
	}
	if got := s.readLocal(); got != pulledPatch {
		t.Fatalf("removal must leave the patch profile in place, got:\n%s", got)
	}
	alone := s.run("show", "llm/ollama")
	if alone.ExitCode != 0 {
		t.Fatalf("show the orphaned patch: exit = %d, stderr: %s", alone.ExitCode, alone.Stderr)
	}
	if strings.Contains(alone.Stdout, "OLLAMA_HOST") || !strings.Contains(alone.Stdout, "OLLAMA_API_KEY") {
		t.Fatalf("the orphaned patch must keep only its own keys, got:\n%s", alone.Stdout)
	}
	if gone := s.run("show", "llm/qwen"); gone.ExitCode == 0 {
		t.Fatalf("a remote-only profile must be gone with its content, got:\n%s", gone.Stdout)
	}
}

// TestE2ERemoteLoadWarningReachesTheTUI pins the load path no read-command test
// reaches: an interactive command reports the advisories a merged load collects
// on stderr before it starts drawing, so a divergent remote is not silent just
// because the command driving the load is `add`.
func TestE2ERemoteLoadWarningReachesTheTUI(t *testing.T) {
	s := newSandbox(t)
	s.writeGlobal("remotes:\n  llm:\n    url: https://example.com/new.yaml\nprofiles:\n  dev:\n    env:\n      A: \"1\"\n")
	s.writeFile(filepath.Join(s.remotesDir(), "llm.yaml"), "profiles:\n  base:\n    env:\n      K: pulled\n")
	s.writeFile(filepath.Join(s.remotesDir(), "llm.meta"), "url: https://example.com/old.yaml\npulled-at: 2026-11-15T10:00:00Z\n")

	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	defer func() { _ = ptmx.Close() }()
	defer func() { _ = tty.Close() }()
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 40, Cols: 120}); err != nil {
		t.Skipf("cannot size the pty: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, enverBin, "add", "llm/patch")
	cmd.Dir = s.project
	cmd.Env = s.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	screen := &syncBuffer{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(screen, ptmx)
	}()

	waitForScreen(t, screen, `warning: remote "llm": content was fetched from https://example.com/old.yaml`)
	// Wait for the picker before cancelling: a ctrl+c sent before the terminal is
	// in raw mode is a signal, not a keystroke.
	waitForScreen(t, screen, "Extends")
	typeKeys(t, ptmx, "\x03")

	if err := cmd.Wait(); err != nil || ctx.Err() != nil {
		t.Fatalf("add did not finish cleanly: err=%v ctx=%v\n%s", err, ctx.Err(), screen.String())
	}
	_ = tty.Close()
	<-done

	if _, err := os.Stat(s.localPath()); !os.IsNotExist(err) {
		t.Fatalf("a cancelled add must not write the local layer, stat err: %v", err)
	}
}

// TestPullEmptyShowsRegistrationHint pins the empty state of an argument-less
// pull: with nothing registered, the run explains how to register a remote
// instead of printing the interactive-run fallback.
func TestPullEmptyShowsRegistrationHint(t *testing.T) {
	s := newSandbox(t)
	r := s.run("remote", "list")
	if r.ExitCode != 0 {
		t.Fatalf("remote list: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	for _, want := range []string{"no remotes registered", "register one with enver remote add <source>"} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("stdout misses %q:\n%s", want, r.Stdout)
		}
	}
	if strings.Contains(r.Stdout, "aborted") {
		t.Fatalf("an empty pull must explain registration instead of aborting:\n%s", r.Stdout)
	}
}

// TestPullAsWithoutASourceStatesTheCommandOnItsOwnLine pins the refusal of a
// --as with nothing to register: the fact on one line with the usage code, and
// the command that registers a source on the line after it, as a sample with
// its placeholders spelled as written, and with no quotes around it.
func TestPullAsWithoutASourceStatesTheCommandOnItsOwnLine(t *testing.T) {
	s := newSandbox(t)
	r := s.run("--config", s.configPath(), "remote", "add", "--as", "llm")
	want := "enver: --as names the record for a source\n  hint: enver remote add --config " + s.configPath() + " <source> --as <name>\n"
	if r.ExitCode != 2 || r.Stderr != want {
		t.Fatalf("pull: exit %d\nstderr:\n%s\nwant:\n%s", r.ExitCode, r.Stderr, want)
	}
}

// TestPullDeclaredRemoteIsNotTheEmptyState pins the other side of the
// empty-state branch: a declared record makes an argument-less pull fetch, so
// the registration hint must never print over a real run. The record points at
// a loopback port nothing listens on, which fails the fetch without a network —
// the pull passes --allow-private so the failure under test is the connection,
// not the address policy — and the fetch error surfaces on stderr naming the
// record.
func TestPullDeclaredRemoteIsNotTheEmptyState(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy")
	s.writeGlobal("remotes:\n  llm:\n    url: https://127.0.0.1:1/llm.yaml\n")
	r := s.run("remote", "update", "--allow-private")
	if r.ExitCode == 0 {
		t.Fatalf("a declared record makes an argument-less update fetch; exit = 0:\n%s", r.Stdout)
	}
	if strings.Contains(r.Stdout, "no remotes registered") {
		t.Fatalf("a declared remote must not produce the registration hint:\n%s", r.Stdout)
	}
	for _, want := range []string{`remote "llm"`, "https://127.0.0.1:1/llm.yaml"} {
		if !strings.Contains(r.Stderr, want) {
			t.Fatalf("stderr misses the fetch failure %q:\nstderr:\n%s", want, r.Stderr)
		}
	}
}

// TestE2EPullRefusesPrivateAddress: a pull refuses to connect to a loopback
// address before opening a connection. The refusal is the remote class, one
// line naming the record, the address and the flag that allows it, and the
// server hears nothing.
func TestE2EPullRefusesPrivateAddress(t *testing.T) {
	s := newSandbox(t)
	s.dropEnv("HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy")
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, remoteBody)
	}))
	t.Cleanup(srv.Close)

	r := s.run("remote", "add", srv.URL+"/llm.yaml", "--as", "r")
	want := "enver: remote \"r\" points at a private address (127.0.0.1); pass --allow-private\n"
	if r.ExitCode != 5 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("remote add: exit %d\nstdout:\n%s\nstderr:\n%s\nwant stderr:\n%s", r.ExitCode, r.Stdout, r.Stderr, want)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("the refused pull contacted the server %d times, want none", got)
	}
	if _, err := os.Stat(s.configPath()); !os.IsNotExist(err) {
		t.Fatalf("a refused pull wrote the config: %v", err)
	}
}

// TestE2EPullHTTPSLeavesRecordUnpinned: an https source has nothing to pin a
// record to, so registration stores the record without a ref and the summary
// says the record is unpinned; a later re-pull leaves the record as it is.
func TestE2EPullHTTPSLeavesRecordUnpinned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs SSL_CERT_FILE, which Windows does not read")
	}
	s := newSandbox(t)
	srv := serveRepo(t, s, remoteBody)
	r := s.run("remote", "add", srv.URL+"/llm.yaml", "--as", "llm", "--yes", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if want := "  warning: an https source has no ref: the record is unpinned, and its content is whatever the address serves\n"; !strings.Contains(r.Stdout, want) {
		t.Fatalf("pull summary misses %q:\n%s", want, r.Stdout)
	}
	registered := s.readFile(s.configPath())
	if !strings.Contains(registered, "url: "+srv.URL+"/llm.yaml") || strings.Contains(registered, "ref:") {
		t.Fatalf("an https record must carry its url and no ref, got:\n%s", registered)
	}
	again := s.run("remote", "update", "llm", "--allow-private")
	if again.ExitCode != 0 {
		t.Fatalf("remote update: exit = %d, stderr: %s", again.ExitCode, again.Stderr)
	}
	if after := s.readFile(s.configPath()); after != registered {
		t.Fatalf("a re-pull rewrote the record:\n%s\nwant:\n%s", after, registered)
	}
}

// TestE2EPullFileSource: a file: source is read from disk with no network. The
// pull registers the record by the file's absolute path, stores the file's
// bytes and their sidecar, and a later re-pull picks up an edited file. Any
// fetch would have to go through the proxy, which counts hits.
func TestE2EPullFileSource(t *testing.T) {
	s := newSandbox(t)
	source := filepath.Join(s.project, "enver.yaml")
	s.writeFile(source, remoteBody)

	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "no network expected", http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	s.setEnv("HTTPS_PROXY", proxy.URL)
	s.setEnv("HTTP_PROXY", proxy.URL)

	r := s.run("remote", "add", "file:./enver.yaml", "--as", "test")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	wantURL := "file:" + filepath.ToSlash(source)
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "url: "+wantURL) {
		t.Fatalf("the record must be stored by its absolute path %s:\n%s", wantURL, cfg)
	}
	if got := s.readFile(filepath.Join(s.remotesDir(), "test.yaml")); got != remoteBody {
		t.Fatalf("stored content is not the file's bytes:\n%q", got)
	}
	meta := s.readFile(filepath.Join(s.remotesDir(), "test.meta"))
	for _, want := range []string{"url: " + wantURL, "pulled-at:"} {
		if !strings.Contains(meta, want) {
			t.Fatalf("sidecar misses %q:\n%s", want, meta)
		}
	}

	updated := strings.Replace(remoteBody, "v0.5", "v0.6", 1)
	s.writeFile(source, updated)
	if r := s.run("remote", "update", "test"); r.ExitCode != 0 {
		t.Fatalf("remote update: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if got := s.readFile(filepath.Join(s.remotesDir(), "test.yaml")); got != updated {
		t.Fatalf("the re-pull did not store the edited file:\n%q", got)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("the pull made %d network requests, want none", got)
	}
}

func TestRemoteFileSizeBoundary(t *testing.T) {
	const limit = 8 << 20
	const comment = "# ..............................................................................\n"
	padding := limit - len(remoteBody)
	atLimit := remoteBody + strings.Repeat(comment, padding/len(comment)) + comment[:padding%len(comment)]
	for _, tc := range []struct {
		name   string
		suffix string
	}{
		{"at the cap", ""},
		{"one byte over the cap", "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			s.writeFile(filepath.Join(s.project, "seed.yaml"), remoteBody)
			if r := s.run("remote", "add", "file:./seed.yaml", "--as", "existing"); r.ExitCode != 0 {
				t.Fatal("could not seed the config and cache")
			}
			before := s.readFile(s.configPath())
			cached := map[string]string{}
			for _, name := range []string{"existing.yaml", "existing.meta"} {
				cached[name] = s.readFile(filepath.Join(s.remotesDir(), name))
			}

			s.writeFile(filepath.Join(s.project, "boundary.yaml"), atLimit+tc.suffix)
			r := s.run("remote", "add", "file:./boundary.yaml", "--as", "boundary", "--dry-run")
			if tc.suffix == "" {
				if r.ExitCode != 0 || !strings.Contains(r.Stdout, "profiles: boundary/ollama") {
					t.Errorf("expected a plan at the cap: exit %d, stderr: %s", r.ExitCode, r.Stderr)
				}
			} else if r.ExitCode == 0 || !strings.Contains(r.Stderr, "remote source body exceeds the 8 MiB cap") {
				t.Errorf("expected a file size refusal one byte over the cap: exit %d, stderr: %s", r.ExitCode, r.Stderr)
			}
			if s.readFile(s.configPath()) != before {
				t.Error("dry run changed the config")
			}
			entries, err := os.ReadDir(s.remotesDir())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != len(cached) {
				t.Errorf("dry run changed the number of cache entries: got %d, want %d", len(entries), len(cached))
			}
			for name, content := range cached {
				if s.readFile(filepath.Join(s.remotesDir(), name)) != content {
					t.Errorf("dry run changed %s", name)
				}
			}
		})
	}
}

func TestRemoteOfflineRejectsMixedCache(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "source.yaml"), remoteBody)
	if r := s.run("remote", "add", "file:./source.yaml", "--as", "test"); r.ExitCode != 0 {
		t.Fatal("file registration failed")
	}
	cached := filepath.Join(s.remotesDir(), "test.yaml")
	changed := strings.Replace(remoteBody, "v0.5", "v0.6", 1)
	s.writeFile(cached, changed)
	r := s.run("show", "test/ollama")
	if r.ExitCode == 0 || strings.Contains(r.Stdout, "v0.6") || !strings.Contains(r.Stderr, "checksum") {
		t.Fatal("show did not reject valid YAML with the wrong checksum")
	}
	if s.readFile(cached) != changed {
		t.Fatal("show modified cache")
	}
	if r := s.run("remote", "update", "test"); r.ExitCode != 0 {
		t.Fatal("repair failed")
	}
	if r := s.run("show", "test/ollama"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "v0.5") || strings.Contains(r.Stderr, "checksum") {
		t.Fatal("repaired cache unavailable")
	}
}

func (s *sandbox) seedCache(dir, name, url, body string) {
	s.t.Helper()
	s.writeFile(filepath.Join(dir, name+".yaml"), body)
	s.writeFile(filepath.Join(dir, name+".meta"), fmt.Sprintf("url: %s\npulled-at: 2026-11-15T10:00:00Z\nsha256: %x\n", url, sha256.Sum256([]byte(body))))
}

func TestRemoteOfflineRejectsMissingState(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "source.yaml"), remoteBody)
	if r := s.run("remote", "add", "file:./source.yaml", "--as", "test"); r.ExitCode != 0 {
		t.Fatal("file registration failed")
	}
	s.writeFile(filepath.Join(s.remotesDir(), "test.yaml"), strings.Replace(remoteBody, "v0.5", "v0.6", 1))
	if err := os.Remove(filepath.Join(s.remotesDir(), "test.meta")); err != nil {
		t.Fatal(err)
	}
	if r := s.run("show", "test/ollama"); r.ExitCode == 0 || strings.Contains(r.Stdout, "v0.6") || !strings.Contains(r.Stderr, "enver pull test") {
		t.Fatal("show used unverified content or omitted repair command")
	}
	if r := s.run("remote", "update", "test"); r.ExitCode != 0 {
		t.Fatal("repair failed")
	}
	if r := s.run("show", "test/ollama"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "v0.5") {
		t.Fatal("repaired cache unavailable")
	}
}
