package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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
	gh.rawBody("raw.githubusercontent.com", "/"+repo+"/"+tag+"/enver.yaml", body)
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
	gh.rawBody("raw.githubusercontent.com", "/team/presets/v1.10.0/enver.yaml", githubContent)

	r := s.run("remote", "add", "github:team/presets", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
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
// written: the tags API is never asked.
func TestRemoteAddExplicitRefSkipsTagLookup(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/v1.2.0/enver.yaml", githubContent)

	r := s.run("remote", "add", "github:team/presets@v1.2.0", "--allow-private")
	if r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "ref: v1.2.0") {
		t.Fatalf("record must pin the explicit ref:\n%s", cfg)
	}
	if n := gh.countMatching("api.github.com"); n != 0 {
		t.Fatalf("an explicit ref asked the API %d times, want none", n)
	}
}

// TestRemoteAddHEADStaysUnpinned pins that @HEAD stores the ref as written and
// the listing reads it as unpinned without touching the network.
func TestRemoteAddHEADStaysUnpinned(t *testing.T) {
	skipNoCertTrust(t)
	s := newSandbox(t)
	gh := startFakeGitHub(t, s)
	gh.setHead("team/presets", "1111111111111111111111111111111111111111")
	gh.rawBody("raw.githubusercontent.com", "/team/presets/HEAD/enver.yaml", githubContent)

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
		gh.rawBody("raw.githubusercontent.com", "/team/presets/v1.10.0/enver.yaml", newHostContent)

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
		gh.rawBody("raw.githubusercontent.com", "/team/presets/v1.10.0/enver.yaml", newHostContent)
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
	gh.rawBody("raw.githubusercontent.com", "/team/presets/v1.10.0/enver.yaml", newHostContent)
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
	gh.rawBody("raw.githubusercontent.com", "/team/presets/HEAD/enver.yaml", githubContent)
	if r := s.run("remote", "add", "github:team/presets@HEAD", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("remote add: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	updated := strings.Replace(githubContent, "qwen2.5-coder:32b", "qwen2.5-coder:14b", 1)
	gh.setHead("team/presets", head2)
	gh.rawBody("raw.githubusercontent.com", "/team/presets/HEAD/enver.yaml", updated)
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
	gh.rawBody("raw.githubusercontent.com", "/team/one/HEAD/enver.yaml", githubContent)
	gh.rawBody("raw.githubusercontent.com", "/team/two/HEAD/enver.yaml", githubContent)
	for _, repo := range []string{"team/one", "team/two"} {
		if r := s.run("remote", "add", "github:"+repo+"@HEAD", "--allow-private"); r.ExitCode != 0 {
			t.Fatalf("remote add %s: exit = %d, stderr: %s", repo, r.ExitCode, r.Stderr)
		}
	}
	oneUpdated := strings.Replace(githubContent, "qwen2.5-coder:32b", "qwen2.5-coder:14b", 1)
	twoUpdated := strings.Replace(githubContent, "qwen2.5-coder:32b", "qwen2.5-coder:7b", 1)
	gh.setHead("team/one", head2)
	gh.setHead("team/two", head2)
	gh.rawBody("raw.githubusercontent.com", "/team/one/HEAD/enver.yaml", oneUpdated)
	gh.rawBody("raw.githubusercontent.com", "/team/two/HEAD/enver.yaml", twoUpdated)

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
	gh.rawBody("raw.githubusercontent.com", "/team/presets/HEAD/enver.yaml", githubContent)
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

	// Pinning a ref rewrites the record only; the next update fetches that ref.
	gh.rawBody("raw.githubusercontent.com", "/team/presets/v1.3.0/enver.yaml", githubContent)
	refPin := s.run("remote", "pin", "presets", "v1.3.0")
	if refPin.ExitCode != 0 || !strings.Contains(refPin.Stdout, `✓ pinned remote "presets" to v1.3.0`) {
		t.Fatalf("remote pin v1.3.0: exit %d, stdout: %s, stderr: %s", refPin.ExitCode, refPin.Stdout, refPin.Stderr)
	}
	if cfg := s.readFile(s.configPath()); !strings.Contains(cfg, "ref: v1.3.0") {
		t.Fatalf("record not pinned to v1.3.0:\n%s", cfg)
	}
	if r := s.run("remote", "update", "presets", "--allow-private"); r.ExitCode != 0 {
		t.Fatalf("remote update after ref pin: exit = %d, stderr: %s", r.ExitCode, r.Stderr)
	}
	if n := gh.countMatching("/team/presets/v1.3.0/enver.yaml"); n == 0 {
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
	gh.rawBody("raw.githubusercontent.com", "/team/presets/v1.2.0/enver.yaml", githubContent)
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
