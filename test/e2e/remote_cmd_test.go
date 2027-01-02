package e2e

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRemoteAddShowsRequirementInLoadOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		present bool
		value   string
	}{{"absent", false, ""}, {"empty", true, ""}, {"present", true, "supplied"}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			s.dropEnv("K", "k")
			if tc.present {
				s.setEnv("K", tc.value)
			}
			z := filepath.Join(s.project, "z.yaml")
			a := filepath.Join(s.project, "a.yaml")
			s.writeFile(z, "profiles: {p: {unset: [K]}}\n")
			s.writeFile(a, "profiles: {p: {env: {K: supplied}, requires: [K]}}\n")
			if r := s.run("remote", "add", "file:"+z, "--as", "z", "--no-prefix"); r.ExitCode != 0 {
				t.Fatalf("add z: exit %d", r.ExitCode)
			}
			args := []string{"remote", "add", "file:" + a, "--as", "a", "--no-prefix"}
			before := s.readFile(s.configPath())
			if dry := s.run(append(args, "--dry-run")...); dry.ExitCode != 0 || s.readFile(s.configPath()) != before {
				t.Fatalf("dry run failed or changed config: exit %d", dry.ExitCode)
			}
			if _, err := os.Stat(filepath.Join(s.remotesDir(), "a.yaml")); !os.IsNotExist(err) {
				t.Fatal("dry run stored a")
			}
			add := s.run(args...)
			if add.ExitCode != 0 {
				t.Fatalf("add a: exit %d", add.ExitCode)
			}
			child := []string{"sh", "-c", "printf started"}
			if runtime.GOOS == "windows" {
				child = []string{"cmd", "/c", "echo started"}
			}
			run := s.run(append([]string{"x", "p", "--"}, child...)...)
			if tc.present {
				if strings.Contains(add.Stdout, "needs from you:") || run.ExitCode != 0 || strings.TrimSpace(run.Stdout) != "started" {
					t.Fatal("process variable should satisfy K in preview and x")
				}
				return
			}
			if run.Stdout != "" || !strings.Contains(run.Stderr, `profile "p" requires K`) {
				t.Fatal("x should refuse missing K before starting the child")
			}
			if !strings.Contains(add.Stdout, "needs from you: K (p)") || run.ExitCode != 3 {
				t.Fatal("preview disagrees with x")
			}
		})
	}
}

// githubContent is the config the fake repository publishes for the remote
// command tests: a provider profile and a model extending it.
const githubContent = `profiles:
  ollama:
    env:
      OLLAMA_HOST: http://localhost:11434
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder:32b
`

// newHostContent declares a child record on cdn.example.net, a host no saved
// record knows, so adding it needs the new-host confirmation.
const newHostContent = `profiles:
  base:
    env:
      BASE: "1"
remotes:
  extra:
    url: https://cdn.example.net/base.yaml
`

const cdnChildContent = `profiles:
  child:
    env:
      CHILD: "1"
`

func skipNoCertTrust(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs SSL_CERT_FILE, which Windows does not read")
	}
}

// trustRepo wires a fake GitHub into the sandbox and serves body at the given
// repo tag.
func trustRepo(t *testing.T, s *sandbox, repo, tag, body string) {
	t.Helper()
	gh := startFakeGitHub(t, s)
	gh.setTags(repo, tag)
	gh.tagBody(repo, tag, body)
}

// TestRemoteAddPinsGitHubToLatestTag drives the registration story over a fake
// GitHub: a source registered without a ref is pinned to the highest semver
// tag the API lists, the record lands in the global config, the trust screen
// prints, and no question is asked outside a terminal when nothing is risky.
func TestRemoteAddPinsGitHubToLatestTag(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setTags("team/presets", "v1.2.0", "v1.10.0")
	gh.tagBody("team/presets", "v1.10.0", githubContent)

	r := s.run("remote", "add", "github:team/presets", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if gh.countMatching("/git/ref/tags/v1.10.0") != 1 || gh.countMatching("/git/ref/heads/") != 0 || gh.countMatching("/team/presets/"+refOne+"/enver.yaml") != 1 {
		t.Fatal("automatic tag did not use the exact tag commit")
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "url: github:team/presets") || !strings.Contains(cfg, "ref: v1.10.0") {
		t.Fatalf("record not pinned to the highest tag:\n%s", cfg)
	}
	for _, want := range []string{
		`✓ presets ← github:team/presets @ v1.10.0`,
		"profiles: presets/ollama, presets/qwen",
		"next: enver x presets/ollama -- <command>",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("trust screen misses %q:\n%s", want, r.Stdout)
		}
	}
	if strings.Contains(r.Stderr, "?") {
		t.Fatalf("no question may be asked for a safe add outside a terminal: %s", r.Stderr)
	}
}

// TestRemoteAddExplicitRefSkipsTagLookup pins that an explicit @ref is used as
// written: exact lookups establish the type without listing all tags.
func TestRemoteAddExplicitRefSkipsTagLookup(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.exact("team/presets", "tags/v1.2.0", refOne)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refOne+"/enver.yaml", githubContent)

	r := s.run("remote", "add", "github:team/presets@v1.2.0", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "ref: v1.2.0") {
		t.Fatalf("record must pin the explicit ref:\n%s", cfg)
	}
	if gh.countMatching("/repos/team/presets/tags") != 0 || gh.countMatching("/git/ref/tags/v1.2.0") != 1 {
		t.Fatal("expected exact tag lookup without listing")
	}
}

// TestRemoteAddHEADStaysUnpinned pins that @HEAD stores the ref as written and
// the listing reads it as unpinned without touching the network.
func TestRemoteAddHEADStaysUnpinned(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setHead("team/presets", "1111111111111111111111111111111111111111")
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refOne+"/enver.yaml", githubContent)

	r := s.run("remote", "add", "github:team/presets@HEAD", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "ref: HEAD") {
		t.Fatalf("record must store ref HEAD:\n%s", cfg)
	}
	before := gh.count()
	list := s.run("remote", "list")
	if list.ExitCode != 0 {
		t.Fatalf("remote list: exit = %d, stderr: %s", list.ExitCode, list.Stderr)
	}
	if !strings.Contains(list.Stdout, "presets  github:team/presets  # unpinned") {
		t.Fatalf("a HEAD record must read as unpinned:\n%s", list.Stdout)
	}
	if after := gh.count(); after != before {
		t.Fatalf("remote list made %d network requests, want none", after-before)
	}
}

// TestRemoteAddRequiresNameForHTTPSSource pins the usage refusal: an https
// source has no name to derive, and --as is named as the remedy.
func TestRemoteAddRequiresNameForHTTPSSource(t *testing.T) {
	s := newSandbox(t)
	r := s.run("remote", "add", "https://example.com/x/presets.yaml")
	want := "enver: a name is required for an https: source; pass --as <name>\n"
	if r.ExitCode != 2 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("remote add: exit %d\nstdout:\n%s\nstderr:\n%s\nwant:\n%s", r.ExitCode, r.Stdout, r.Stderr, want)
	}
}

// TestRemoteAddHTTPSWithAsStaysUnpinned pins R-20a: an https source registered
// with --as gets the record under that name, with no ref, and the trust screen
// warns that it is unpinned.
func TestRemoteAddHTTPSWithAsStaysUnpinned(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.rawBody("example.com", "/x/presets.yaml", githubContent)

	r := s.run("remote", "add", "https://example.com/x/presets.yaml", "--as", "presets", "--yes", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	cfg := s.readFile(s.configPath())
	if !strings.Contains(cfg, "url: https://example.com/x/presets.yaml") || strings.Contains(cfg, "ref:") {
		t.Fatalf("an https record must carry its url and no ref:\n%s", cfg)
	}
	for _, want := range []string{
		`✓ presets ← https://example.com/x/presets.yaml`,
		"warning: an https source has no ref: the record is unpinned, and its content is whatever the address serves",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("trust screen misses %q:\n%s", want, r.Stdout)
		}
	}
}

// TestRemoteAddRefusesOccupiedDerivedName pins that a derived name already held
// by a record is a usage refusal naming --as, instead of overwriting the record.
func TestRemoteAddRefusesOccupiedDerivedName(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	trustRepo(t, s, "team/presets", "v1.10.0", githubContent)
	if r := s.run("remote", "add", "github:team/presets", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("first add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	r := s.run("remote", "add", "github:team/presets", "--allow-private")
	want := "enver: remote \"presets\" already exists; pass --as <name> to register it under another name\n"
	if r.ExitCode != 2 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("second add: exit %d\nstdout:\n%s\nstderr:\n%s\nwant:\n%s", r.ExitCode, r.Stdout, r.Stderr, want)
	}
}

// TestRemoteAddNewHostAsksForYes: content declaring a record on a host no
// saved record knows is refused outside a terminal with the host and the flag
// that accepts it, and with --yes the screen names the host and the record
// lands.
func TestRemoteAddNewHostAsksForYes(t *testing.T) {
	skipNoCertTrust(t)
	t.Run("refused without --yes", func(t *testing.T) {
		s := newSandbox(t)
		gh := startFakeGitHub(t, s)
		gh.setTags("team/presets", "v1.10.0")
		gh.tagBody("team/presets", "v1.10.0", newHostContent)

		r := s.run("remote", "add", "github:team/presets", "--allow-private")
		want := "enver: remote \"presets\" declares a new host cdn.example.net\n  hint: pass --yes to add the remote without confirming\n"
		if r.ExitCode != 2 || r.Stdout != "" || r.Stderr != want {
			t.Fatalf("remote add: exit %d\nstdout:\n%s\nstderr:\n%s\nwant:\n%s", r.ExitCode, r.Stdout, r.Stderr, want)
		}
		if n := gh.countMatching("cdn.example.net"); n != 0 {
			t.Fatalf("the refused host was contacted %d times, want none", n)
		}
		if _, err := os.Stat(s.configPath()); !os.IsNotExist(err) {
			t.Fatalf("a refused add wrote the config: %v", err)
		}
	})

	t.Run("--yes accepts and prints the host", func(t *testing.T) {
		s := newSandbox(t)
		gh := startFakeGitHub(t, s)
		gh.setTags("team/presets", "v1.10.0")
		gh.tagBody("team/presets", "v1.10.0", newHostContent)
		gh.rawBody("cdn.example.net", "/base.yaml", cdnChildContent)

		r := s.run("remote", "add", "github:team/presets", "--yes", "--allow-private")
		if r.ExitCode != 0 {
			t.Fatalf("remote add --yes: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
		}
		if !strings.Contains(r.Stdout, "new hosts: cdn.example.net") {
			t.Fatalf("trust screen must name the new host:\n%s", r.Stdout)
		}
		if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "presets:") {
			t.Fatalf("the record was not added:\n%s", cfg)
		}
	})
}

// TestRemoteAddGateRefusalIsOneLine: content the gate refuses leaves with the
// remote code, one line naming the record and the rule, and nothing is written.
func TestRemoteAddGateRefusalIsOneLine(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	trustRepo(t, s, "team/presets", "v1.10.0", "profiles:\n  base:\n    env:\n      \"1BAD\": v\n")

	r := s.run("remote", "add", "github:team/presets", "--allow-private")
	if r.ExitCode != 5 {
		t.Fatalf("remote add: exit = %d, want 5; stderr: %s", r.ExitCode, r.Stderr)
	}
	if r.Stdout != "" {
		t.Fatalf("a refused add printed stdout:\n%s", r.Stdout)
	}
	if strings.Count(r.Stderr, "\n") != 1 || !strings.Contains(r.Stderr, `remote "presets"`) || !strings.Contains(r.Stderr, `invalid env key name "1BAD"`) {
		t.Fatalf("stderr = %q, want one line naming the record and the invalid key", r.Stderr)
	}
	if _, err := os.Stat(s.configPath()); !os.IsNotExist(err) {
		t.Fatalf("a refused add wrote the config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.remotesDir(), "presets.yaml")); !os.IsNotExist(err) {
		t.Fatalf("a refused add stored content: %v", err)
	}
}

// TestRemoteAddDryRunPrintsPlanAndWritesNothing pins --dry-run: the plan is
// printed, no question is asked about the new host, and neither the config nor
// the store changes.
func TestRemoteAddDryRunPrintsPlanAndWritesNothing(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setTags("team/presets", "v1.10.0")
	gh.tagBody("team/presets", "v1.10.0", newHostContent)
	gh.rawBody("cdn.example.net", "/base.yaml", cdnChildContent)

	r := s.run("remote", "add", "github:team/presets", "--dry-run", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add --dry-run: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	for _, want := range []string{
		`plan for remote "presets":`,
		"  fetch presets ← github:team/presets @ v1.10.0",
		"    profiles: presets/base",
		"  fetch presets/extra ← https://cdn.example.net/base.yaml",
		"  new hosts: cdn.example.net",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("plan misses %q:\n%s", want, r.Stdout)
		}
	}
	if _, err := os.Stat(s.configPath()); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote the config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.remotesDir(), "presets.yaml")); !os.IsNotExist(err) {
		t.Fatalf("dry run stored content: %v", err)
	}
}

// TestRemoteDiffPrintsPlanAndWritesNothing: remote diff shows the plan an
// update would apply, and changes neither the stored content nor the sidecar.
func TestRemoteDiffPrintsPlanAndWritesNothing(t *testing.T) {
	skipNoCertTrust(t)
	const (
		head1 = "1111111111111111111111111111111111111111"
		head2 = "2222222222222222222222222222222222222222"
	)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setHead("team/presets", head1)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+head1+"/enver.yaml", githubContent)
	if r := s.run("remote", "add", "github:team/presets@HEAD", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	updated := strings.Replace(githubContent, "qwen2.5-coder:32b", "qwen2.5-coder:14b", 1)
	gh.setHead("team/presets", head2)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+head2+"/enver.yaml", updated)
	before := s.readFile(filepath.Join(s.remotesDir(), "presets.yaml"))
	cfgBefore := s.readFile(s.configPath())

	r := s.run("remote", "diff", "presets", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote diff: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	for _, want := range []string{`plan for remote "presets":`, "  fetch presets ← github:team/presets @ HEAD (commit " + head2 + ")"} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("plan misses %q:\n%s", want, r.Stdout)
		}
	}
	if after := s.readFile(filepath.Join(s.remotesDir(), "presets.yaml")); after != before {
		t.Fatalf("diff replaced the stored content:\n%s", after)
	}
	if after := s.readFile(s.configPath()); after != cfgBefore {
		t.Fatalf("diff rewrote the config:\n%s", after)
	}
}

// TestPullAliasUpdatesOneThenAll: pull is an alias of remote update — a named
// record is the only one refreshed, an argument-less run refreshes every
// record, and the output reads as remote update's.
func TestPullAliasUpdatesOneThenAll(t *testing.T) {
	skipNoCertTrust(t)
	const (
		head1 = "1111111111111111111111111111111111111111"
		head2 = "2222222222222222222222222222222222222222"
	)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setHead("team/one", head1)
	gh.setHead("team/two", head1)
	gh.rawBody("raw.githubusercontent.com", "/team/one/"+head1+"/enver.yaml", githubContent)
	gh.rawBody("raw.githubusercontent.com", "/team/two/"+head1+"/enver.yaml", githubContent)
	for _, repo := range []string{"team/one", "team/two"} {
		if r := s.run("remote", "add", "github:"+repo+"@HEAD", "--allow-private"); r.ExitCode != 0 {
			t.Fatalf("remote add %s: exit = %d, stderr: %s", repo, r.ExitCode, r.Stderr)
		}
	}
	oneUpdated := strings.Replace(githubContent, "qwen2.5-coder:32b", "qwen2.5-coder:14b", 1)
	twoUpdated := strings.Replace(githubContent, "qwen2.5-coder:32b", "qwen2.5-coder:7b", 1)
	gh.setHead("team/one", head2)
	gh.setHead("team/two", head2)
	gh.rawBody("raw.githubusercontent.com", "/team/one/"+head2+"/enver.yaml", oneUpdated)
	gh.rawBody("raw.githubusercontent.com", "/team/two/"+head2+"/enver.yaml", twoUpdated)

	r := s.run("pull", "one", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("pull one: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if !strings.Contains(r.Stdout, `✓ remote "one" ←`) {
		t.Fatalf("pull one summary:\n%s", r.Stdout)
	}
	if got := s.readFile(filepath.Join(s.remotesDir(), "one.yaml")); got != oneUpdated {
		t.Fatalf("pull one did not store the new content:\n%s", got)
	}
	if got := s.readFile(filepath.Join(s.remotesDir(), "two.yaml")); got != githubContent {
		t.Fatalf("pull one must not touch another record:\n%s", got)
	}

	all := s.run("pull", "--allow-private")
	if all.ExitCode != 0 {
		t.Fatalf("pull: exit = %d, stderr: %s", all.ExitCode, all.Stderr)
	}
	for _, want := range []string{`✓ remote "one" ←`, `✓ remote "two" ←`} {
		if !strings.Contains(all.Stdout, want) {
			t.Errorf("pull summary misses %q:\n%s", want, all.Stdout)
		}
	}
	if got := s.readFile(filepath.Join(s.remotesDir(), "two.yaml")); got != twoUpdated {
		t.Fatalf("pull did not store the second record's content:\n%s", got)
	}
}

// TestPullRemovedModesAreRefused pins the replaced pull modes: each tells the
// command that took its place, with the usage code.
func TestPullRemovedModesAreRefused(t *testing.T) {
	s := newSandbox(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"pull", "--list"}, "enver: pull is an alias of remote update; list records with enver remote list\n"},
		{[]string{"pull", "--rm", "presets"}, "enver: pull is an alias of remote update; remove a record with enver remote rm\n"},
	} {
		r := s.run(tc.args...)
		if r.ExitCode != 2 || r.Stdout != "" || r.Stderr != tc.want {
			t.Fatalf("%v: exit %d\nstdout:\n%s\nstderr:\n%s\nwant:\n%s", tc.args, r.ExitCode, r.Stdout, r.Stderr, tc.want)
		}
	}
}

// TestRemotePinToCommitAndRef drives remote pin: without a ref the record is
// pinned to the commit the sidecar holds and the next update fetches nothing;
// with a ref the sidecar stays and the next update fetches that ref.
func TestRemotePinToCommitAndRef(t *testing.T) {
	skipNoCertTrust(t)
	const headSHA = "1111111111111111111111111111111111111111"
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setHead("team/presets", headSHA)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+headSHA+"/enver.yaml", githubContent)
	if r := s.run("remote", "add", "github:team/presets@HEAD", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}

	pin := s.run("remote", "pin", "presets")
	if pin.ExitCode != 0 {
		t.Fatalf("remote pin: exit = %d, stderr: %s", pin.ExitCode, pin.Stderr)
	}
	if want := `✓ pinned remote "presets" to ` + headSHA; !strings.Contains(pin.Stdout, want) {
		t.Fatalf("pin summary = %q, want %q", pin.Stdout, want)
	}
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "ref: \""+headSHA+"\"") {
		t.Fatalf("record not pinned to the sidecar commit:\n%s", cfg)
	}
	before := gh.count()
	next := s.run("remote", "update", "presets", "--allow-private")
	if next.ExitCode != 0 {
		t.Fatalf("remote update after pin: exit = %d, stderr: %s", next.ExitCode, next.Stderr)
	}
	if !strings.Contains(next.Stdout, `✓ remote "presets" ←`) {
		t.Fatalf("update after pin summary:\n%s", next.Stdout)
	}
	if after := gh.count(); after != before {
		t.Fatalf("an update after pin fetched %d times, want none", after-before)
	}

	// Pinning a ref remembers its type; only the next update downloads it.
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refTwo+"/enver.yaml", githubContent)
	gh.exact("team/presets", "tags/v1.3.0", refTwo)
	refPin := s.run("remote", "pin", "presets", "v1.3.0", "--allow-private")
	if refPin.ExitCode != 0 || !strings.Contains(refPin.Stdout, `✓ pinned remote "presets" to v1.3.0`) {
		t.Fatalf("remote pin v1.3.0: exit %d, stdout: %s, stderr: %s", refPin.ExitCode, refPin.Stdout, refPin.Stderr)
	}
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "ref: v1.3.0") {
		t.Fatalf("record not pinned to v1.3.0:\n%s", cfg)
	}
	before = gh.count()
	if r := s.run("remote", "list"); r.ExitCode != 0 || !strings.Contains(r.Stdout, "tag v1.3.0") || gh.count() != before {
		t.Error("offline list lost pinned tag")
	}
	gh.mu.Lock()
	delete(gh.raw, "api.github.com/repos/team/presets/git/ref/tags/v1.3.0")
	gh.mu.Unlock()
	gh.exact("team/presets", "heads/v1.3.0", refThree)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refThree+"/enver.yaml", githubContent)
	if r := s.run("remote", "update", "presets", "--allow-private"); r.ExitCode == 0 || gh.countMatching("/team/presets/"+refThree+"/enver.yaml") != 0 {
		t.Fatal("missing tag silently switched to a branch")
	}
	gh.exact("team/presets", "tags/v1.3.0", refTwo)
	if r := s.run("remote", "update", "presets", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("remote update after ref pin: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if n := gh.countMatching("/team/presets/" + refTwo + "/enver.yaml"); n == 0 {
		t.Fatalf("the update after pinning v1.3.0 never fetched it: %v", gh.requestsSnapshot())
	}
}

// TestRemoteRemoveDeletesRecordAndContent: remote rm removes the declaration
// and the content no longer declared, and the listing no longer shows it.
func TestRemoteRemoveDeletesRecordAndContent(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	trustRepo(t, s, "team/presets", "v1.10.0", githubContent)
	if r := s.run("remote", "add", "github:team/presets", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	rm := s.run("remote", "rm", "presets")
	if rm.ExitCode != 0 || !strings.Contains(rm.Stdout, `removed remote "presets"`) {
		t.Fatalf("remote rm: exit %d, stdout: %s, stderr: %s", rm.ExitCode, rm.Stdout, rm.Stderr)
	}
	if _, err := os.Stat(filepath.Join(s.remotesDir(), "presets.yaml")); !os.IsNotExist(err) {
		t.Fatalf("the last declaration must delete the stored content: %v", err)
	}
	list := s.run("remote", "list")
	if list.ExitCode != 0 || strings.Contains(list.Stdout, "presets") {
		t.Fatalf("remote list after rm: exit %d\n%s", list.ExitCode, list.Stdout)
	}
}

// TestRemoteAddRequiresNameForFileSource pins R-44: a file: source has no name
// to derive either, and --as is named as the remedy.
func TestRemoteAddRequiresNameForFileSource(t *testing.T) {
	s := newSandbox(t)
	s.writeFile(filepath.Join(s.project, "enver.yaml"), githubContent)
	r := s.run("remote", "add", "file:./enver.yaml")
	want := "enver: a name is required for a file: source; pass --as <name>\n"
	if r.ExitCode != 2 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("remote add: exit %d\nstdout:\n%s\nstderr:\n%s\nwant:\n%s", r.ExitCode, r.Stdout, r.Stderr, want)
	}
}

// TestRemoteListRefreshComparesWithTheSource: a plain listing never contacts
// the network and never claims an update; --refresh asks the source and marks
// a newer tag on a tag-pinned record.
func TestRemoteListRefreshComparesWithTheSource(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setTags("team/presets", "v1.2.0")
	gh.tagBody("team/presets", "v1.2.0", githubContent)
	if r := s.run("remote", "add", "github:team/presets", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	gh.setTags("team/presets", "v1.2.0", "v1.3.0")

	before := gh.count()
	list := s.run("remote", "list")
	if list.ExitCode != 0 {
		t.Fatalf("remote list: exit = %d, stderr: %s", list.ExitCode, list.Stderr)
	}
	if strings.Contains(list.Stdout, "update available") {
		t.Fatalf("a plain listing must not claim an update:\n%s", list.Stdout)
	}
	if after := gh.count(); after != before {
		t.Fatalf("remote list made %d network requests, want none", after-before)
	}

	refreshed := s.run("remote", "list", "--refresh", "--allow-private")
	if refreshed.ExitCode != 0 {
		t.Fatalf("remote list --refresh: exit = %d, stderr: %s", refreshed.ExitCode, refreshed.Stderr)
	}
	if !strings.Contains(refreshed.Stdout, "update available (v1.3.0)") {
		t.Fatalf("refreshed listing must mark the newer tag:\n%s", refreshed.Stdout)
	}
	if n := gh.countMatching("api.github.com"); n == 0 {
		t.Fatalf("--refresh never asked the API: %v", gh.requestsSnapshot())
	}
}

const refOne = "1111111111111111111111111111111111111111"
const refTwo = "2222222222222222222222222222222222222222"
const refThree = "3333333333333333333333333333333333333333"

func TestRemoteGitHubRefTracking(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	run := func(args ...string) string {
		t.Helper()
		r := s.run(append([]string{"remote"}, append(args, "--allow-private")...)...)
		if r.ExitCode != 0 {
			t.Fatalf("%s failed: %s", args[0], r.Stderr)
		}
		return r.Stdout
	}
	raw := func(repo, ref, body string) {
		gh.rawBody("raw.githubusercontent.com", "/team/"+repo+"/"+ref+"/enver.yaml", body)
	}
	publish := func(sha string) {
		body := "# " + sha + "\n" + githubContent
		branch := body + "remotes:\n  child:\n    url: github:team/child\n    ref: refs/heads/release/next\n"
		gh.exact("team/branch", "heads/main", sha)
		gh.exact("team/tag", "tags/stable", sha)
		gh.exact("team/child", "heads/release/next", sha)
		gh.setHead("team/defaults", sha)
		raw("defaults", sha, body)
		raw("branch", sha, branch)
		raw("tag", sha, body)
		raw("fixed", refOne, body)
		raw("child", sha, cdnChildContent)
	}
	publish(refOne)
	for _, src := range []string{"branch@main", "tag@stable", "fixed@" + refOne, "defaults@HEAD"} {
		run("add", "github:team/"+src)
	}
	gets := func(repo string) int { return gh.countMatching("raw.githubusercontent.com GET /team/" + repo + "/") }
	for _, sha := range []string{refTwo, refThree} {
		publish(sha)
		run("update")
	}
	branchGets, tagGets, shaGets := gets("branch")-1, gets("tag")-1, gets("fixed")-1
	if branchGets != 2 || tagGets != 0 || shaGets != 0 {
		t.Fatal("wrong tracking")
	}
	if gets("child") != 1 || gets("defaults") != 3 || gh.countMatching("/git/ref/heads/main") != 3 || gh.countMatching("/git/ref/tags/main") != 1 || gh.countMatching("/git/ref/tags/stable") != 1 || gh.countMatching("/git/ref/heads/release/next") != 1 {
		t.Fatal("wrong ref lookups or child fetched again")
	}
	for repo, sha := range map[string]string{"branch": refThree, "defaults": refThree, "fixed": refOne, "tag": refOne} {
		if !strings.HasPrefix(s.readFile(filepath.Join(s.remotesDir(), repo+".yaml")), "# "+sha) {
			t.Fatalf("wrong bytes for %s", repo)
		}
	}
	meta := filepath.Join(s.remotesDir(), "branch.meta")
	state := s.readFile(meta)
	n := gh.count()
	list := run("list")
	if !strings.Contains(state, "ref_kind: branch") || !strings.Contains(list, "branch main") || !strings.Contains(list, "tag stable") || gh.count() != n {
		t.Fatal("offline type missing")
	}
	publish(refTwo)
	if !strings.Contains(run("list", "--refresh"), "branch main · update available ("+refTwo+")") || gh.countMatching("/git/ref/tags/main") != 1 || s.readFile(meta) != state {
		t.Fatal("refresh did not use only the saved branch")
	}
	unchanged := func() func() bool {
		path := filepath.Join(s.remotesDir(), "branch.yaml")
		content, cfg := s.readFile(path), s.readFile(s.configPath())
		return func() bool { return s.readFile(path) == content && s.readFile(s.configPath()) == cfg }
	}
	intact := unchanged()
	legacy := strings.Replace(state, "ref_kind: branch\n", "", 1)
	if err := os.WriteFile(meta, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run("list"), "unknown main") || !strings.Contains(run("list", "--refresh"), "branch main · update available ("+refTwo+")") {
		t.Fatal("wrong legacy status")
	}
	run("update", "branch", "--dry-run")
	if s.readFile(meta) != legacy || !intact() {
		t.Fatal("read-only migration")
	}
	gh.mu.Lock()
	gh.failPath = "/repos/team/branch/git/ref/tags/main"
	gh.mu.Unlock()
	if s.run("remote", "update", "branch", "--allow-private").ExitCode == 0 || s.readFile(meta) != legacy || !intact() {
		t.Fatal("partial answer accepted")
	}
	gh.mu.Lock()
	gh.failPath = ""
	gh.mu.Unlock()
	run("update", "branch")
	if !strings.Contains(s.readFile(meta), "ref_kind: branch") {
		t.Fatal("missing migration")
	}
	gh.mu.Lock()
	delete(gh.raw, "api.github.com/repos/team/branch/git/ref/heads/main")
	gh.mu.Unlock()
	gh.exact("team/branch", "tags/main", refThree)
	before := s.readFile(meta)
	intact = unchanged()
	if s.run("remote", "update", "branch", "--allow-private").ExitCode == 0 || s.readFile(meta) != before || !intact() {
		t.Fatal("missing branch silently switched to tag")
	}
	gh.exact("team/branch", "heads/stable", refTwo)
	gh.exact("team/branch", "tags/stable", refOne)
	cfg := s.readFile(s.configPath())
	r := s.run("remote", "pin", "branch", "stable", "--allow-private")
	if r.ExitCode == 0 || !strings.Contains(r.Stderr, "refs/heads/stable") || !strings.Contains(r.Stderr, "refs/tags/stable") || s.readFile(s.configPath()) != cfg {
		t.Fatal("ambiguous pin")
	}
	if !strings.Contains(run("pin", "branch", "refs/heads/stable"), "tracking") {
		t.Fatal("branch pin not tracking")
	}
	run("update", "branch")
	run("pin", "branch", "refs/tags/stable")
	run("update", "branch")
	if !strings.HasPrefix(s.readFile(filepath.Join(s.remotesDir(), "branch.yaml")), "# "+refOne) {
		t.Fatal("qualified tag fetched branch")
	}
}

func TestRemotePinRejectsRepointedCache(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setHead("team/presets", refOne)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refOne+"/enver.yaml", githubContent)
	if s.run("remote", "add", "github:team/presets@HEAD", "--allow-private").ExitCode != 0 {
		t.Fatal("add failed")
	}
	a := s.readFile(s.configPath())
	b := strings.Replace(a, "github:team/presets", "github:other/presets", 1)
	s.writeGlobal(b)
	meta := filepath.Join(s.remotesDir(), "presets.meta")
	body := filepath.Join(s.remotesDir(), "presets.yaml")
	state, content, requests := s.readFile(meta), s.readFile(body), gh.count()
	refuse := func(hint string, flags ...string) {
		t.Helper()
		r := s.run(append([]string{"remote", "pin", "presets"}, flags...)...)
		if r.ExitCode != 3 || !strings.Contains(r.Stderr, hint) {
			t.Fatal("pin did not refuse with the selected source's update command")
		}
		if s.readFile(s.configPath()) != b || state != s.readFile(meta) || content != s.readFile(body) || gh.count() != requests {
			t.Fatal("refused pin changed files or used the network")
		}
	}
	refuse("enver remote update presets")
	s.writeLocal(a)
	refuse("enver remote update --no-local presets", "--global")
	gh.setHead("other/presets", refTwo)
	gh.rawBody("raw.githubusercontent.com", "/other/presets/"+refTwo+"/enver.yaml", githubContent)
	if s.run("remote", "update", "--no-local", "presets", "--allow-private").ExitCode != 0 || s.run("remote", "pin", "presets", "--global").ExitCode != 0 {
		t.Fatal("updating the global source did not restore pinning")
	}
	if !strings.Contains(s.readFile(s.configPath()), refTwo) || s.readFile(s.localPath()) != a {
		t.Fatal("pinned the wrong layer or revision")
	}
}

func TestRemotePinKeepsDownloadedBytes(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	const repo = "team/presets"
	const raw = "raw.githubusercontent.com"
	const first = "# first\n" + githubContent
	const second = "# second\n" + githubContent
	gh.setHead(repo, refOne)
	gh.rawBody(raw, "/team/presets/HEAD/enver.yaml", first)
	gh.rawBody(raw, "/team/presets/"+refOne+"/enver.yaml", first)
	gh.rawBody(raw, "/team/presets/"+refTwo+"/enver.yaml", second)
	gh.mu.Lock()
	gh.afterFirst = func() {
		gh.head[repo] = refTwo
		gh.raw[raw+"/team/presets/HEAD/enver.yaml"] = second
	}
	gh.mu.Unlock()
	if r := s.run("remote", "add", "github:"+repo+"@HEAD", "--allow-private"); r.ExitCode != 0 {
		t.Fatal("add failed")
	}
	path := filepath.Join(s.remotesDir(), "presets.yaml")
	before := s.readFile(path)
	if r := s.run("remote", "pin", "presets"); r.ExitCode != 0 {
		t.Fatal("pin failed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	n := gh.count()
	if r := s.run("remote", "update", "presets", "--allow-private"); r.ExitCode != 0 {
		t.Fatal("clean update failed")
	}
	if before != first || s.readFile(path) != before || gh.count() != n+1 || gh.countMatching("/team/presets/"+refOne+"/enver.yaml") != 2 {
		t.Fatal("pin did not reproduce downloaded bytes by SHA")
	}
}

func TestRemoteRevisionFailures(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	const repo = "team/presets"
	gh.setHead(repo, refOne)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refOne+"/enver.yaml", githubContent)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/HEAD/enver.yaml", githubContent)
	if r := s.run("remote", "add", "github:"+repo+"@HEAD", "--allow-private"); r.ExitCode != 0 {
		t.Fatal("add failed")
	}
	meta := filepath.Join(s.remotesDir(), "presets.meta")
	file := filepath.Join(s.remotesDir(), "presets.yaml")
	state, body, cfg := s.readFile(meta), s.readFile(file), s.readFile(s.configPath())
	gh.rawBody("raw.githubusercontent.com", "/team/presets/HEAD/enver.yaml", cdnChildContent)
	for _, sha := range []string{"invalid", refTwo} {
		gh.setHead(repo, sha)
		if r := s.run("remote", "update", "presets", "--allow-private"); r.ExitCode == 0 || state != s.readFile(meta) || body != s.readFile(file) || cfg != s.readFile(s.configPath()) {
			t.Fatal("unconfirmed revision replaced a good snapshot")
		}
	}
	gh.setHead(repo, "invalid")
	if r := s.run("remote", "add", "github:"+repo, "--allow-private"); r.ExitCode == 0 || state != s.readFile(meta) || body != s.readFile(file) || cfg != s.readFile(s.configPath()) {
		t.Fatal("automatic fallback replaced a good snapshot")
	}
	// Older HEAD snapshots could have been labeled after the download.
	legacy := strings.Replace(state, "revision_verified: true\n", "", 1)
	s.writeFile(meta, legacy)
	if r := s.run("remote", "pin", "presets"); r.ExitCode == 0 || legacy != s.readFile(meta) || cfg != s.readFile(s.configPath()) {
		t.Fatal("pin accepted a commit without revision evidence")
	}
	gh.setHead(repo, refOne)
	if s.run("remote", "update", "presets", "--allow-private").ExitCode != 0 || s.run("remote", "pin", "presets").ExitCode != 0 {
		t.Fatal("freshly downloaded HEAD did not restore pinning")
	}
}

func TestRemoteAutomaticPinFallback(t *testing.T) {
	skipNoCertTrust(t)
	for _, sha := range []string{refOne, "invalid"} {
		t.Run(sha, func(t *testing.T) {
			s := newSandbox(t)
			gh := startFakeGitHub(t, s)
			gh.setHead("team/presets", sha)
			ref := sha
			if sha != refOne {
				ref = "HEAD"
			}
			gh.rawBody("raw.githubusercontent.com", "/team/presets/"+ref+"/enver.yaml", githubContent)
			if r := s.run("remote", "add", "github:team/presets", "--allow-private"); r.ExitCode != 0 || gh.countMatching("/commits/HEAD") != 1 {
				t.Fatal("failed to default to a commit or floating HEAD")
			}
			state := s.readFile(filepath.Join(s.remotesDir(), "presets.meta"))
			cfg := s.readFile(s.configPath())
			if sha == refOne {
				if !strings.Contains(state, sha) || !strings.Contains(cfg, sha) {
					t.Fatal("did not record automatic commit")
				}
			} else if strings.Contains(state, "commit:") || strings.Contains(cfg, "ref:") || s.run("remote", "pin", "presets").ExitCode == 0 {
				t.Fatal("fallback claimed a revision")
			}
		})
	}
}

func TestRemoteLiteralGitHubURL(t *testing.T) {
	skipNoCertTrust(t)
	for _, ref := range []string{"HEAD", refOne} {
		t.Run(ref, func(t *testing.T) {
			s := newSandbox(t)
			gh := startFakeGitHub(t, s)
			const host = "raw.githubusercontent.com"
			path := "/team/presets/" + ref + "/presets.yaml"
			gh.rawBody(host, path, githubContent)
			if r := s.run("remote", "add", "https://"+host+path+"@"+ref, "--as", "presets", "--yes", "--allow-private"); r.ExitCode != 0 || gh.count() != 1 {
				t.Fatal("literal URL label triggered revision resolution")
			}
			if strings.Contains(s.readFile(filepath.Join(s.remotesDir(), "presets.meta")), "commit:") {
				t.Fatal("literal URL label became a commit")
			}
		})
	}
}

func TestRemoteModernMissingChecksum(t *testing.T) {
	for name, evidence := range map[string]string{
		"verified":   "revision_verified: true\n",
		"kind":       "ref_kind: branch\n",
		"legacy":     "",
		"tag intent": "tag_url: https://raw.githubusercontent.com/team/presets/v2/enver.yaml\ntag_ref: v2\n",
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.writeFile(filepath.Join(s.project, "team.yaml"), "remotes: {presets: {url: 'github:team/presets', ref: stable}}\n")
			dir := filepath.Join(s.project, ".enver", "team.yaml")
			body, meta := filepath.Join(dir, "presets.yaml"), filepath.Join(dir, "presets.meta")
			s.writeFile(meta, "url: https://raw.githubusercontent.com/team/presets/stable/enver.yaml\nref: stable\ncommit: '"+refOne+"'\n"+evidence)
			s.writeFile(body, strings.Replace(githubContent, "11434", "9999", 1))
			show := s.run("show", "--file", "team.yaml", "presets/ollama")
			showOK := show.ExitCode == 0
			sealOK := s.run("seal", "--file", "team.yaml", "-o", "sealed.yaml").ExitCode == 0
			if name == "legacy" || name == "tag intent" {
				if !showOK || !sealOK || strings.Count(show.Stderr, "using legacy remote cache without a checksum") != 1 {
					t.Fatal("legacy cache not admitted with one warning")
				}
			} else if showOK || sealOK {
				t.Fatal("accepted inconsistent state")
			}
			if runtime.GOOS == "windows" {
				return
			}
			gh := startFakeGitHub(t, s)
			gh.exact("team/presets", "heads/stable", refOne)
			gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refOne+"/enver.yaml", githubContent)
			if s.run("remote", "update", "presets", "--file", "team.yaml", "--allow-private").ExitCode != 0 || s.readFile(body) != githubContent || !strings.Contains(s.readFile(meta), "sha256:") {
				t.Fatal("update did not replace the cache")
			}
			if r := s.run("show", "--file", "team.yaml", "presets/ollama"); r.ExitCode != 0 || strings.Contains(r.Stderr, "legacy remote cache") {
				t.Fatal("repaired cache unavailable")
			}
		})
	}
}

func TestRemoteLegacyNamedPin(t *testing.T) {
	skipNoCertTrust(t)
	for _, namespace := range []string{"heads", "tags"} {
		t.Run(namespace, func(t *testing.T) {
			s := newSandbox(t)
			gh := startFakeGitHub(t, s)
			gh.exact("team/presets", namespace+"/stable", refOne)
			gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refOne+"/enver.yaml", githubContent)
			if s.run("remote", "add", "github:team/presets@stable", "--allow-private").ExitCode != 0 {
				t.Fatal("add failed")
			}
			meta := filepath.Join(s.remotesDir(), "presets.meta")
			legacy := strings.Replace(s.readFile(meta), "revision_verified: true\n", "", 1)
			s.writeFile(meta, legacy)
			before := gh.count()
			if s.run("remote", "pin", "presets").ExitCode == 0 || s.readFile(meta) != legacy || gh.count() != before {
				t.Fatal("implicit pin trusted old named-ref metadata")
			}
			if s.run("remote", "update", "presets", "--allow-private").ExitCode != 0 || gh.count() == before || !strings.Contains(s.readFile(meta), "revision_verified: true") {
				t.Fatal("unchanged refresh failed to verify the named ref")
			}
			before = gh.count()
			for range 2 {
				if s.run("remote", "pin", "presets").ExitCode != 0 || !strings.Contains(s.readFile(s.configPath()), "ref: \""+refOne+"\"") {
					t.Fatal("verified pin lost its revision")
				}
			}
			if s.run("remote", "update", "presets", "--allow-private").ExitCode != 0 || gh.count() != before {
				t.Fatal("verified pin was not kept offline")
			}
		})
	}
}

func TestRemoteLegacySHAPin(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	const path = "/team/presets/" + refOne + "/enver.yaml"
	const host = "raw.githubusercontent.com"
	gh.rawBody(host, path, githubContent)
	if s.run("remote", "add", "github:team/presets@"+refOne, "--allow-private").ExitCode != 0 {
		t.Fatal("add failed")
	}
	meta := filepath.Join(s.remotesDir(), "presets.meta")
	body := filepath.Join(s.remotesDir(), "presets.yaml")
	legacy := strings.Replace(s.readFile(meta), "revision_verified: true\n", "", 1)
	s.writeFile(meta, legacy)
	const fresh = "# by SHA\n" + githubContent
	gh.rawBody(host, path, fresh)
	if s.run("remote", "pin", "presets").ExitCode == 0 || s.readFile(meta) != legacy {
		t.Error("implicit pin trusted old SHA metadata")
	}
	for range 2 {
		if s.run("remote", "update", "presets", "--allow-private").ExitCode != 0 || s.readFile(body) != fresh || gh.count() != 2 {
			t.Fatal("legacy SHA was not downloaded exactly once")
		}
		if s.run("remote", "pin", "presets").ExitCode != 0 {
			t.Fatal("verified pin failed")
		}
	}
}

func TestRemotePinCustomConfigInCache(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setHead("team/presets", refOne)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/"+refOne+"/enver.yaml", githubContent)
	cfg := filepath.Join(s.remotesDir(), "custom.yaml")
	if s.run("--config", cfg, "remote", "add", "github:team/presets@HEAD", "--allow-private").ExitCode != 0 {
		t.Fatal("custom config add failed")
	}
	before := gh.count()
	if s.run("--config", cfg, "remote", "pin", "presets").ExitCode != 0 || !strings.Contains(s.readFile(cfg), refOne) || gh.count() != before {
		t.Fatal("failed to pin custom config offline inside the cache directory")
	}
}

func TestRemoteConfigCollision(t *testing.T) {
	for _, tc := range []struct{ name, path, op string }{
		{"update marker", "team.meta.pending", "update"}, {"remove marker", "team.meta.pending", "rm"},
		{"content", "team.yaml", "update"}, {"state", "team.meta", "rm"},
		{"register", "team.meta.pending", "add"}, {"pin", "team.meta.pending", "pin"},
		{"sweep", "team/sub/config.yaml", "rm"}, {"orphan", "team/sub/config.yaml", "update"},
		{"other layer", "team.meta.pending", "update"}, {"file", "team.meta.pending", "rm"},
		{"alias", "team.meta.pending", "update"}, {"linked directory", "team/link/config.yaml", "rm"},
		{"custom", "custom.yaml", "update"},
		{"surviving declaration", "team.meta.pending", "rm"},
		{"missing root", "", "add"},
		{"case sibling", "TEAM.yaml", "add"},
		{"numeric cache entry", "TEAM.yaml", "add"},
		{"hard link", "team.meta.pending", "update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			src := filepath.Join(s.project, "source.yaml")
			s.writeFile(src, "profiles: {p: {env: {K: sample}}}\n")
			decl := "remotes:\n  team:\n    url: file:" + filepath.ToSlash(src) + "\n"
			s.writeLocal("profiles: {}\n")
			cache := s.remotesDir()
			flag := "--config"
			cfg := filepath.Join(cache, tc.path)
			link := func(target, path string) {
				t.Helper()
				if err := os.Symlink(target, path); err != nil {
					if runtime.GOOS == "windows" {
						t.Skip("symlinks unavailable")
					}
					t.Fatal(err)
				}
			}
			distinct := false
			switch tc.name {
			case "missing root", "case sibling", "numeric cache entry":
				s.writeGlobal("profiles: {}\n")
				if tc.name == "numeric cache entry" {
					s.writeFile(filepath.Join(cache, "123"), "")
				}
				if tc.name != "missing root" {
					s.writeFile(filepath.Join(cache, "probe"), "")
					_, err := os.Stat(filepath.Join(cache, "PROBE"))
					if err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
					distinct = os.IsNotExist(err)
					if err := os.Remove(filepath.Join(cache, "probe")); err != nil {
						t.Fatal(err)
					}
					t.Logf("case sensitive: %v", distinct)
				}
			case "surviving declaration":
				s.writeLocal(decl)
				s.writeFile(cfg, decl)
			case "hard link":
				s.writeFile(cfg, decl)
				target := cfg
				cfg = filepath.Join(s.project, "linked.yaml")
				if err := os.Link(target, cfg); err != nil {
					t.Fatal(err)
				}
			case "pin":
				s.writeFile(cfg, "remotes:\n  team:\n    url: github:org/team\n")
			case "file":
				flag = "--file"
				cfg = filepath.Join(s.project, "standalone.yaml")
				cache = filepath.Join(s.project, ".enver", "standalone.yaml")
				target := filepath.Join(cache, tc.path)
				s.writeFile(target, decl)
				link(target, cfg)
			case "other layer":
				s.writeFile(cfg, "profiles: {}\n")
				cfg = s.localPath()
				if err := os.Remove(cfg); err != nil {
					t.Fatal(err)
				}
				link(filepath.Join(cache, tc.path), cfg)
				cfg = s.configPath()
				s.writeFile(cfg, decl)
			case "alias":
				s.writeFile(cfg, decl)
				target := cfg
				cfg = filepath.Join(s.project, "alias.yaml")
				link(target, cfg)
			case "linked directory":
				s.writeFile(filepath.Join(s.project, "config.yaml"), decl)
				if err := os.MkdirAll(filepath.Join(cache, "team"), 0700); err != nil {
					t.Fatal(err)
				}
				link(s.project, filepath.Join(cache, "team", "link"))
			case "register":
				s.writeFile(cfg, "profiles: {}\n")
			default:
				s.writeFile(cfg, decl)
			}
			if tc.name == "orphan" {
				s.writeFile(filepath.Join(cache, "team", "sub.yaml"), "profiles: {}\n")
			}
			snapshot := func() map[string]string {
				files := map[string]string{}
				for _, root := range []string{filepath.Dir(s.configPath()), s.project} {
					err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
						if err != nil {
							return err
						}
						if info.Mode()&os.ModeSymlink != 0 {
							files[path], err = os.Readlink(path)
							return err
						}
						if info.IsDir() {
							files[path] = "dir"
						} else {
							files[path] = s.readFile(path)
						}
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				return files
			}
			args := []string{flag, cfg, "remote", tc.op, "team"}
			if tc.name == "surviving declaration" {
				args = append(args, "--no-local")
			}
			switch tc.op {
			case "add":
				args = []string{flag, cfg, "remote", "add", "file:" + src, "--as", "team"}
			case "pin":
				args = append(args, refOne)
			}
			before := snapshot()
			r := s.run(args...)
			code := r.ExitCode
			if distinct && (code != 0 || !strings.Contains(s.readFile(cfg), "team:")) {
				t.Fatal("distinct config not registered")
			}
			if tc.name == "custom" || distinct {
				if code != 0 || s.readFile(filepath.Join(cache, "team.yaml")) != s.readFile(src) {
					t.Fatal("noncolliding config refused")
				}
				return
			}
			intact := maps.Equal(before, snapshot())
			if code == 0 || !intact {
				t.Fatal("active configuration not protected")
			}
			if !strings.Contains(r.Stderr, "overlaps") {
				t.Fatal("missing collision diagnostic")
			}
		})
	}
}
