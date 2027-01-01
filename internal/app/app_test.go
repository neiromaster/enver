package app

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/envname"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/runner"
	"github.com/neiromaster/enver/internal/store"
)

func TestParseProfilesAndCmd(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		dashAt    int
		wantProfs []string
		wantCmd   []string
	}{
		{"profile then command", []string{"anth", "claude"}, 1, []string{"anth"}, []string{"claude"}},
		{"two profiles then command", []string{"a", "b", "cmd"}, 2, []string{"a", "b"}, []string{"cmd"}},
		{"three profiles then command", []string{"a", "b", "c", "cmd"}, 3, []string{"a", "b", "c"}, []string{"cmd"}},
		{"default profile via dash", []string{"claude"}, 0, nil, []string{"claude"}},
		{"command keeps its own flags", []string{"anth", "cobra", "claude", "--model", "x"}, 1, []string{"anth"}, []string{"cobra", "claude", "--model", "x"}},
		{"no dash: nothing is interpretable", []string{"anth"}, -1, nil, nil},
		{"no dash: empty", nil, -1, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			profs, cmd := ParseProfilesAndCmd(c.args, c.dashAt)
			if !slices.Equal(profs, c.wantProfs) {
				t.Errorf("profiles = %v, want %v", profs, c.wantProfs)
			}
			if !slices.Equal(cmd, c.wantCmd) {
				t.Errorf("cmdArgs = %v, want %v", cmd, c.wantCmd)
			}
		})
	}
}

func TestProfilesOrDefault(t *testing.T) {
	cases := []struct {
		name      string
		profiles  []string
		def       string
		want      []string
		wantError bool
	}{
		{"default applied to an empty list", nil, "dev", []string{"dev"}, false},
		{"no list and no default errors", nil, "", nil, true},
		{"explicit list ignores the default", []string{"a", "b"}, "dev", []string{"a", "b"}, false},
		{"explicit single keeps default ignored", []string{"solo"}, "dev", []string{"solo"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := profilesOrDefault(c.profiles, c.def)
			if c.wantError {
				if err == nil || !strings.Contains(err.Error(), "no default set in config") {
					t.Fatalf("err = %v, want the no-default error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("profilesOrDefault: %v", err)
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("profiles = %v, want %v", got, c.want)
			}
		})
	}
}

// TestNoProfilesErrorNamesBothCommands pins the first-run refusal: the fact
// on its own, naming neither command, and the next step apart from it as a
// sentence that names both ways to get a first profile in. The step is a
// sentence, because it offers two commands: one command line cannot hold
// both, so it is not printed as one and carries no flags of the session.
func TestNoProfilesErrorNamesBothCommands(t *testing.T) {
	err := NoProfilesError()
	if got, want := err.Error(), "no profiles defined yet"; got != want {
		t.Errorf("fact = %q, want %q", got, want)
	}
	hint, ok := apperr.HintOf(err)
	if !ok {
		t.Fatal("the first-run refusal must carry a next step")
	}
	if hint.Run != nil {
		t.Errorf("the step must be a sentence, got a command: %v", hint.Run)
	}
	if got, want := hint.Text, "run enver add, or enver import <file> <profile>"; got != want {
		t.Errorf("step = %q, want %q", got, want)
	}
	if hint != FirstRunStep() {
		t.Errorf("the refusal carries %+v, the listing would print %+v: the two must be one step", hint, FirstRunStep())
	}
}

// TestFirstRunStepIsASentence pins what the empty listing prints in place of
// the step: the sentence of the first-run refusal, never a command line, so
// that the listing cannot come to repeat the flags of the run.
func TestFirstRunStepIsASentence(t *testing.T) {
	step := FirstRunStep()
	if step.Run != nil {
		t.Errorf("the step must be a sentence, got a command: %v", step.Run)
	}
	if got, want := step.Text, "run enver add, or enver import <file> <profile>"; got != want {
		t.Errorf("step = %q, want %q", got, want)
	}
}

// TestResolveProfilesEmptyConfig pins the empty-config guard: a config with no
// profiles gets the first-run remedy whether the profile list was empty or
// named, since neither can resolve anything.
func TestResolveProfilesEmptyConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true}
	want, wantStep := firstRunTexts(t)
	for _, profiles := range [][]string{nil, {"dev"}} {
		_, _, err := ResolveProfiles(opts, profiles)
		if err == nil {
			t.Fatalf("ResolveProfiles(%v) on an empty config must error", profiles)
		}
		if got := err.Error(); got != want {
			t.Fatalf("ResolveProfiles(%v) err = %q, want the first-run refusal %q", profiles, got, want)
		}
		hint, ok := apperr.HintOf(err)
		if !ok || hint.Text != wantStep {
			t.Fatalf("ResolveProfiles(%v) must carry the first-run next step %q, got %+v", profiles, wantStep, hint)
		}
	}
}

// firstRunTexts returns the fact and the sentence step of the first-run
// refusal as the refusal itself states them, so that a test of a caller
// checks the caller hands back that refusal whole, step included.
func firstRunTexts(t *testing.T) (fact, step string) {
	t.Helper()
	err := NoProfilesError()
	hint, ok := apperr.HintOf(err)
	if !ok {
		t.Fatal("the first-run refusal must carry a next step")
	}
	return err.Error(), hint.Text
}

// TestResolveProfilesDanglingDefaultOnEmptyConfig pins that a default pointing
// at nothing on an otherwise empty config is still a first run: the guard
// fires before the default is applied, so the remedy is the one that creates
// the profile the default needs, never a miss for a profile nothing supplies.
func TestResolveProfilesDanglingDefaultOnEmptyConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("default: dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true}
	want, wantStep := firstRunTexts(t)

	_, _, err := ResolveProfiles(opts, nil)
	if err == nil {
		t.Fatal("ResolveProfiles(nil) on a dangling-default config must error")
	}
	if err.Error() != want {
		t.Fatalf("ResolveProfiles(nil) err = %q, want the first-run refusal %q", err.Error(), want)
	}
	hint, ok := apperr.HintOf(err)
	if !ok || hint.Text != wantStep {
		t.Fatalf("the refusal must carry the first-run next step %q, got %+v", wantStep, hint)
	}
}

// TestResolveProfilesRecordsOnlyKeepsPullHint pins the boundary the first-run guard draws:
// a config that declares a record but no profiles is not a first run, so its
// named miss keeps the pull remedy that would actually supply the profile,
// and an unnamed request keeps the plain no-profile error.
func TestResolveProfilesRecordsOnlyKeepsPullHint(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	body := "remotes:\n  other:\n    url: https://example.com/other.yaml\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true}

	_, _, err := ResolveProfiles(opts, nil)
	if err == nil || !strings.Contains(err.Error(), "no profile specified and no default set in config") {
		t.Fatalf("an unnamed request on a records-only config must keep the plain no-profile error, got: %v", err)
	}

	// The pull that would supply the profile is the next step of the refusal,
	// as a command, and is not spelled inside its text.
	_, _, err = ResolveProfiles(opts, []string{"other/base"})
	if err == nil {
		t.Fatal("ResolveProfiles(other/base) on a records-only config must error")
	}
	typed, ok := errors.AsType[*apperr.Error](err)
	if !ok || typed.Msg != `profile "other/base" not found` {
		t.Fatalf("err = %v, want the plain miss", err)
	}
	if typed.Hint.Text != "" || typed.Hint.Run == nil || typed.Hint.Run.Verb != "pull" || strings.Join(typed.Hint.Run.Args, " ") != "other" {
		t.Fatalf("next step = %+v, want the one command: enver pull other", typed.Hint)
	}
	if strings.Contains(err.Error(), "no profiles defined yet") {
		t.Errorf("the first-run remedy must not fire on a records-only config: %q", err.Error())
	}
}

// TestRunRequiresCommand: nothing that can run follows, so the run refuses
// before it reads the config. The refusal is the fact alone: there is no
// command to suggest, since the sample of the line has a placeholder where
// the profiles go.
func TestRunRequiresCommand(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		dashAt int
	}{
		{"profile but no command", []string{"anth"}, -1},
		{"nothing at all", nil, -1},
		{"dash but nothing after", nil, 0},
		{"several profiles and nothing after the dash", []string{"base", "slot"}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Run(c.args, c.dashAt, Options{})
			if err == nil {
				t.Fatal("Run returned nil, want an error")
			}
			if got, want := err.Error(), "a command is required after `--`"; got != want {
				t.Fatalf("Run = %q, want the fact alone %q", got, want)
			}
			typed, ok := errors.AsType[*apperr.Error](err)
			if !ok {
				t.Fatalf("Run = %T, want a refusal of the package of errors", err)
			}
			if typed.Hint.Text != "" || typed.Hint.Run != nil {
				t.Errorf("the refusal carries a next step %+v, want none: there is no command to suggest", typed.Hint)
			}
			if code := apperr.CodeOf(err); code != apperr.Usage {
				t.Errorf("code = %v, want a usage mistake", code)
			}
		})
	}
}

// TestRunMissingDashSuggestsTheShapeOfTheLine: a line without the dash is
// refused with the shape of the line, the profile before the dash and the
// command after it. The shape is not the line that was typed: a word of that
// line would have to be printed in a form the shell reads back as the same
// word, and there is no such form for every word.
func TestRunMissingDashSuggestsTheShapeOfTheLine(t *testing.T) {
	err := Run([]string{"dev", "echo", "a b"}, -1, Options{})
	if err == nil {
		t.Fatal("Run returned nil, want an error")
	}
	if got, want := err.Error(), "missing `--` before the command"; got != want {
		t.Fatalf("Run = %q, want the fact %q", got, want)
	}
	typed, ok := errors.AsType[*apperr.Error](err)
	if !ok {
		t.Fatalf("Run = %T, want a refusal of the package of errors", err)
	}
	// The shape is a sentence: it names no command to copy, so it is not
	// carried as one and the flags of the session stay out of it.
	if got, want := typed.Hint.Text, "enver x <profile> -- <command>"; typed.Hint.Run != nil || got != want {
		t.Errorf("next step = %+v, want the sentence %q", typed.Hint, want)
	}
	if code := apperr.CodeOf(err); code != apperr.Usage {
		t.Errorf("code = %v, want a usage mistake", code)
	}
}

func TestResolveLazyKey(t *testing.T) {
	// A plaintext profile resolves with no key available.
	cfg := config.Config{Profiles: map[string]config.Profile{
		"p": {Env: map[string]string{"MODEL": "claude-sonnet-5"}},
	}}
	t.Setenv("ENVER_KEY", "")
	r, err := resolveCfg(cfg, []string{"p"}, Options{})
	if err != nil {
		t.Fatalf("plaintext resolve: %v", err)
	}
	if r.Env["MODEL"] != "claude-sonnet-5" {
		t.Fatalf("env = %v", r.Env)
	}
	if len(r.Chain) != 1 || r.Chain[0] != "p" {
		t.Fatalf("chain = %v", r.Chain)
	}

	// An encrypted profile with no key available → error. Encrypt with a real
	// key file so the later decrypt step can reuse the same file.
	dir := t.TempDir()
	kpath := filepath.Join(dir, "key")
	if err := store.GenerateKey(kpath, true); err != nil {
		t.Fatal(err)
	}
	key, salt, err := store.LoadKey(kpath)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret-value", "API_KEY", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	encCfg := config.Config{Profiles: map[string]config.Profile{
		"e": {Env: map[string]string{"API_KEY": enc}},
	}}
	if _, err := resolveCfg(encCfg, []string{"e"}, Options{KeyPath: "/nonexistent/key"}); err == nil {
		t.Fatal("encrypted profile without key should error")
	}

	// Same profile with the right key file → decrypts.
	r2, err := resolveCfg(encCfg, []string{"e"}, Options{KeyPath: kpath})
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if r2.Env["API_KEY"] != "secret-value" {
		t.Fatalf("decrypted = %q, want secret-value", r2.Env["API_KEY"])
	}
}

// TestResolveRecordsEncrypted pins the at-rest report: resolve names the keys
// that were ciphertext before decryption, and leaves the map nil for a profile
// with none, matching the nil-when-empty convention of the other Resolved
// side-maps.
func TestResolveRecordsEncrypted(t *testing.T) {
	dir := t.TempDir()
	kpath := filepath.Join(dir, "key")
	if err := store.GenerateKey(kpath, true); err != nil {
		t.Fatal(err)
	}
	key, salt, err := store.LoadKey(kpath)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret-value", "API_KEY", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Profiles: map[string]config.Profile{
		"p": {Env: map[string]string{"API_KEY": enc, "MODEL": "claude-sonnet-5"}},
	}}
	r, err := resolveCfg(cfg, []string{"p"}, Options{KeyPath: kpath})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Env["API_KEY"] != "secret-value" {
		t.Fatalf("decrypted = %q, want secret-value", r.Env["API_KEY"])
	}
	if !r.Encrypted["API_KEY"] || r.Encrypted["MODEL"] {
		t.Fatalf("Encrypted = %v, want only API_KEY", r.Encrypted)
	}
	if r.Undecryptable != nil {
		t.Fatalf("Undecryptable = %v, want nil when a key read every value", r.Undecryptable)
	}

	plain := config.Config{Profiles: map[string]config.Profile{
		"p": {Env: map[string]string{"MODEL": "claude-sonnet-5"}},
	}}
	pr, err := resolveCfg(plain, []string{"p"}, Options{})
	if err != nil {
		t.Fatalf("plaintext resolve: %v", err)
	}
	if pr.Encrypted != nil {
		t.Fatalf("Encrypted = %v, want nil for an all-plaintext profile", pr.Encrypted)
	}
	if pr.Undecryptable != nil {
		t.Fatalf("Undecryptable = %v, want nil for an all-plaintext profile", pr.Undecryptable)
	}
}

// encValue encrypts value as the value of key name under a throwaway key and returns the ciphertext.
func encValue(t *testing.T, name, value string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	key, err := crypto.DeriveKey("hunter2", salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	enc, err := crypto.EncryptValue(value, name, key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return enc
}

// noKeyFixture writes a config holding one encrypted value plus plaintext ones,
// one of which interpolates the encrypted key, and removes every key source so
// resolve reaches the real no-key path.
func noKeyFixture(t *testing.T) string {
	t.Helper()
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	// Options carry no terminal by default, so resolve cannot prompt.

	path := filepath.Join(t.TempDir(), "config.yaml")
	body := fmt.Sprintf("profiles:\n  work:\n    env:\n      TOKEN: %s\n      PLAIN: kept\n      DERIVED: '$PLAIN/x'\n      AUTH: 'Bearer $TOKEN'\n", encValue(t, "TOKEN", "secret"))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// TestResolveToleratesMissingKey pins the display degrade: a tolerant resolve
// leaves the ciphertext untouched, reports why per key, and keeps expanding the
// values it can read.
func TestResolveToleratesMissingKey(t *testing.T) {
	cfgPath := noKeyFixture(t)
	t.Setenv("TOKEN", "from-shell")
	_, r, err := ResolveProfiles(Options{ConfigPath: cfgPath, NoLocal: true, TolerateMissingKey: true}, []string{"work"})
	if err != nil {
		t.Fatalf("tolerant resolve must not fail: %v", err)
	}
	if !strings.HasPrefix(r.Env["TOKEN"], "enc:v4:") {
		t.Fatalf("the ciphertext must be left untouched, got %q", r.Env["TOKEN"])
	}
	if !strings.Contains(r.Undecryptable["TOKEN"], "no key") {
		t.Fatalf("reason missing: %#v", r.Undecryptable)
	}
	if _, ok := r.Undecryptable["PLAIN"]; ok {
		t.Fatalf("a plaintext key must not be reported undecryptable: %#v", r.Undecryptable)
	}
	if r.Env["DERIVED"] != "kept/x" {
		t.Fatalf("DERIVED = %q, want kept/x: readable values still expand", r.Env["DERIVED"])
	}
	if r.Env["AUTH"] != "Bearer " {
		t.Fatalf("AUTH = %q, want %q: the unreadable key must not borrow the shell's value", r.Env["AUTH"], "Bearer ")
	}
}

// TestResolveToleranceDoesNotSwallowForeignEra pins the ordering: a value from
// an older era is rejected before key resolution, so tolerating a missing key
// never turns a foreign prefix into a degraded row.
func TestResolveToleranceDoesNotSwallowForeignEra(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := fmt.Sprintf("profiles:\n  work:\n    env:\n      TOKEN: %s\n      LEGACY: enc:v2:YWJj\n", encValue(t, "TOKEN", "secret"))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	opts := Options{ConfigPath: path, NoLocal: true, TolerateMissingKey: true}
	if _, _, err := ResolveProfiles(opts, []string{"work"}); err == nil || errors.Is(err, ErrNoKey) {
		t.Fatalf("a foreign era must stay a hard error, got %v", err)
	} else if !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Fatalf("err = %v, want unsupported encrypted value", err)
	}
}

// TestResolveFailsWithoutKeyByDefault pins the execution paths: x, export, and
// dotenv share this call, so the failure must carry ErrNoKey and name the
// encrypted keys that blocked the run. The fact names what was blocked and
// nothing more; what to do about it travels apart, as the next step.
func TestResolveFailsWithoutKeyByDefault(t *testing.T) {
	cfgPath := noKeyFixture(t)
	_, _, err := ResolveProfiles(Options{ConfigPath: cfgPath, NoLocal: true}, []string{"work"})
	if !errors.Is(err, ErrNoKey) {
		t.Fatalf("want ErrNoKey, got %v", err)
	}
	if got, want := err.Error(), "no key found (encrypted: TOKEN)"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	var typed *apperr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("the refusal is not typed: %T", err)
	}
	if typed.Hint.Text != "enver keygen, or pass --key <file>, or set ENVER_KEY" {
		t.Fatalf("the next step must be carried apart from the fact, got %q", typed.Hint.Text)
	}
	if strings.Contains(err.Error(), "PLAIN") {
		t.Fatalf("the error must name only the encrypted keys: %v", err)
	}
}

// TestResolveToleranceDoesNotSwallowWrongKey pins the boundary between an
// absent key and an unusable one: a key that exists but cannot read the value
// is a misconfiguration and stays a hard error.
func TestResolveToleranceDoesNotSwallowWrongKey(t *testing.T) {
	cfgPath := noKeyFixture(t)
	otherKey := filepath.Join(t.TempDir(), "other-key")
	if err := store.GenerateKey(otherKey, true); err != nil {
		t.Fatalf("generate key: %v", err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true, KeyPath: otherKey, TolerateMissingKey: true}
	if _, _, err := ResolveProfiles(opts, []string{"work"}); err == nil {
		t.Fatal("a wrong key must fail even when a missing key is tolerated")
	} else if errors.Is(err, ErrNoKey) {
		t.Fatalf("a wrong key is not a missing key: %v", err)
	} else if !strings.Contains(err.Error(), "TOKEN") {
		t.Fatalf("the decrypt failure must name the key: %v", err)
	}
}

// wrongKeyFile generates a key file no fixture ciphertext was written for.
func wrongKeyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wrong-key")
	if err := store.GenerateKey(path, true); err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return path
}

// remoteFixture lands a pulled remote's content with its state sidecar and writes
// the global config declaring the record, followed by userBody's profiles. It
// returns the global config path.
func remoteFixture(t *testing.T, content, userBody string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()

	if err := config.WriteRemoteContent(rs, "llm", []byte(content)); err != nil {
		t.Fatalf("write remote content: %v", err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/enver.yaml", PulledAt: time.Now(), SHA256: config.RemoteChecksum([]byte(content))}); err != nil {
		t.Fatalf("write remote state: %v", err)
	}
	path := filepath.Join(dir, "config.yaml")
	body := "remotes:\n  llm:\n    url: https://example.com/enver.yaml\n" + userBody
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// TestRemoteWrongKeyDegrades pins the remote-provenance degradation: ciphertext a
// remote supplied that the local key cannot read costs only its own key, so the
// display paths work and report it per key while the exec path refuses loudly.
func TestRemoteWrongKeyDegrades(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	content := fmt.Sprintf("profiles:\n  app:\n    env:\n      REMOTE_TOKEN: %s\n      PLAIN: remote-value\n", encValue(t, "REMOTE_TOKEN", "author-secret"))
	// The value interpolating the unreadable key lives in the user's patch: a
	// remote value may not refer to an encrypted key at all, while the user's
	// own values may.
	cfgPath := remoteFixture(t, content, "profiles:\n  llm/app:\n    env:\n      AUTH: 'Bearer $REMOTE_TOKEN'\n")
	const profile = "llm/app"
	keyPath := wrongKeyFile(t)

	displayOpts := Options{
		ConfigPath:             cfgPath,
		NoLocal:                true,
		KeyPath:                keyPath,
		TolerateMissingKey:     true,
		TolerateRemoteWrongKey: true,
	}
	_, r, err := ResolveProfiles(displayOpts, []string{profile})
	if err != nil {
		t.Fatalf("a wrong key on remote content must degrade, not fail: %v", err)
	}
	if got := r.Undecryptable["REMOTE_TOKEN"]; got != "wrong key (remote)" {
		t.Fatalf("Undecryptable[REMOTE_TOKEN] = %q, want the remote wrong-key reason (%#v)", got, r.Undecryptable)
	}
	if _, ok := r.Undecryptable["PLAIN"]; ok {
		t.Fatalf("a readable value must not be reported: %#v", r.Undecryptable)
	}
	if !crypto.IsEncrypted(r.Env["REMOTE_TOKEN"]) {
		t.Fatalf("the unread ciphertext must stay in place, got %q", r.Env["REMOTE_TOKEN"])
	}
	if r.Env["PLAIN"] != "remote-value" {
		t.Fatalf("PLAIN = %q, want remote-value: readable remote values still resolve", r.Env["PLAIN"])
	}
	if r.Env["AUTH"] != "Bearer " {
		t.Fatalf("AUTH = %q, want %q: an unreadable key must not leak ciphertext into a value that interpolates it", r.Env["AUTH"], "Bearer ")
	}

	execOpts := Options{ConfigPath: cfgPath, NoLocal: true, KeyPath: keyPath}
	_, _, err = ResolveProfiles(execOpts, []string{profile})
	if err == nil {
		t.Fatal("the exec path must refuse rather than run a child with a secret missing")
	}
	// The fact names every key that stayed closed; what to do about it is the
	// next step, apart from the fact.
	if got, want := err.Error(), "remote ciphertext cannot be decrypted with the configured key: REMOTE_TOKEN"; got != want {
		t.Fatalf("refusal %q, want the fact %q", got, want)
	}
	step, has := apperr.HintOf(err)
	const patchStep = "patch these keys with plaintext values in your own layer while foreign ciphertext remains, and encrypt only after every foreign value is replaced"
	if !has || step.Run != nil || step.Text != patchStep {
		t.Fatalf("next step = %+v (found %v), want %q", step, has, patchStep)
	}
	if strings.Contains(err.Error(), "enc:v4:") || strings.Contains(step.Text, "enc:v4:") {
		t.Fatalf("the refusal must not echo ciphertext: %v", err)
	}
	// The guard above proves resolve fails here, so Run cannot reach exec.
	if rerr := Run([]string{profile, "--", "env"}, 1, execOpts); rerr == nil {
		t.Fatal("enver x must refuse before starting the child")
	}
}

// TestOwnWrongKeyOverRemoteBaseHardFails pins the scoping rule where it is
// easiest to get wrong: a user profile layered over a remote that defines the
// same key. Attribution follows the winning entry, so the user's own ciphertext
// is what decides — it fails the resolve even though the remote supplies a copy
// this key can read and the display tolerances are on — and the remote value is
// never substituted for it.
func TestOwnWrongKeyOverRemoteBaseHardFails(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	keyPath := wrongKeyFile(t)
	key, salt, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	readable, err := crypto.EncryptValue("remote-copy", "API_KEY", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	content := fmt.Sprintf("profiles:\n  base:\n    env:\n      API_KEY: %s\n", readable)
	global := fmt.Sprintf("profiles:\n  dev:\n    extends: [llm/base]\n    env:\n      API_KEY: %s\n", encValue(t, "API_KEY", "my-secret"))
	cfgPath := remoteFixture(t, content, global)

	cfg, err := config.LoadStack(cfgPath, false, "")
	if err != nil {
		t.Fatalf("load merged: %v", err)
	}
	pr, err := cfg.Resolve([]string{"dev"})
	if err != nil {
		t.Fatalf("resolve for the provenance premise: %v", err)
	}
	if s := pr.Sources["API_KEY"]; s.Profile != "dev" || config.IsRemoteLayer(s.Layer) {
		t.Fatalf("fixture premise broken: API_KEY winner = %+v, want the user's own entry", s)
	}

	opts := Options{
		ConfigPath:             cfgPath,
		NoLocal:                true,
		KeyPath:                keyPath,
		TolerateMissingKey:     true,
		TolerateRemoteWrongKey: true,
	}
	_, _, err = ResolveProfiles(opts, []string{"dev"})
	if err == nil {
		t.Fatal("the user's own unreadable ciphertext must fail the resolve despite the readable remote copy beneath it")
	}
	// The refusal names the key inside the list of the values that stayed
	// closed; it names that one key alone, since the readable remote copy
	// beneath it did open.
	if got, want := err.Error(), "decryption failed: wrong key, or the values were encrypted for a different key name (encrypted: API_KEY; "; !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("err = %v, want the user-layer decrypt failure naming API_KEY alone, starting with %q", err, got)
	}
	if errors.Is(err, ErrNoKey) {
		t.Fatalf("a wrong key is not a missing key: %v", err)
	}
}

// TestOwnWrongKeyStillHardFails pins the scope of the degradation: a user-layer
// value the key cannot read is a key mismatch about the user's own file, so no
// display tolerance may swallow it.
func TestOwnWrongKeyStillHardFails(t *testing.T) {
	cfgPath := noKeyFixture(t)
	opts := Options{
		ConfigPath:             cfgPath,
		NoLocal:                true,
		KeyPath:                wrongKeyFile(t),
		TolerateMissingKey:     true,
		TolerateRemoteWrongKey: true,
	}
	_, _, err := ResolveProfiles(opts, []string{"work"})
	if err == nil {
		t.Fatal("user-layer ciphertext a wrong key cannot read must stay a hard error")
	}
	if errors.Is(err, ErrNoKey) {
		t.Fatalf("a wrong key is not a missing key: %v", err)
	}
	// The refusal names the key inside the list of the values that stayed
	// closed.
	if got, want := err.Error(), "decryption failed: wrong key, or the values were encrypted for a different key name (encrypted: TOKEN; "; !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("err = %v, want the decrypt failure naming TOKEN, starting with %q", err, got)
	}
}

func TestResolveExpandsAndNoExpand(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"p": {Env: map[string]string{"HOST": "h", "URL": "$HOST/x", "SEC": "$S"}},
	}}
	t.Setenv("S", "sec")

	// default: expanded.
	got, err := resolveCfg(cfg, []string{"p"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["URL"] != "h/x" || got.Env["SEC"] != "sec" {
		t.Errorf("Resolve did not expand: %+v", got.Env)
	}
	// NoExpand: raw templates preserved.
	got, err = resolveCfg(cfg, []string{"p"}, Options{NoExpand: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["URL"] != "$HOST/x" || got.Env["SEC"] != "$S" {
		t.Errorf("NoExpand should keep raw: %+v", got.Env)
	}
}

// TestResolveHidesEnverVarsFromInterpolation pins that enver's own variables,
// the decryption key above all, never reach a profile through $VAR: a layer
// could otherwise copy ENVER_KEY into a plain child variable even though the
// child never receives ENVER_KEY itself. The rest of the shell stays visible,
// and a profile's own ENVER_-prefixed key is still referable.
func TestResolveHidesEnverVarsFromInterpolation(t *testing.T) {
	t.Setenv("ENVER_KEY", "sk-hidden-key")
	t.Setenv("ENVER_FORWARD_KEY", "1")
	t.Setenv("ENVER_ANYTHING", "hidden")
	t.Setenv("ENVER_SELF", "hidden")
	t.Setenv("SELF", "s")
	t.Setenv("HOME", "/home/u")

	cfg := config.Config{Profiles: map[string]config.Profile{
		"p": {Env: map[string]string{
			"K":          "a${ENVER_KEY}b",
			"F":          "a${ENVER_FORWARD_KEY}b",
			"A":          "a${ENVER_ANYTHING}b",
			"ENVER_SELF": "a${ENVER_SELF}b",
			// A value naming its own key reads the process value of that
			// name: allowed for the rest of the shell.
			"SELF":      "$SELF!",
			"H":         "${HOME}/x",
			"ENVER_OWN": "mine",
			"OWN":       "${ENVER_OWN}",
		}},
	}}
	got, err := resolveCfg(cfg, []string{"p"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"K": "ab", "F": "ab", "A": "ab", "ENVER_SELF": "ab", "SELF": "s!", "H": "/home/u/x", "OWN": "mine"} {
		if got.Env[k] != want {
			t.Errorf("%s = %q, want %q", k, got.Env[k], want)
		}
	}

	// Unreadable ciphertext elsewhere in the profile takes the other
	// expansion path; it must hide the same variables.
	r, err := expand(config.Resolved{Env: map[string]string{"K": "a${ENVER_KEY}b", "H": "${HOME}", "S": "enc:v3:x"}}, map[string]bool{"S": true}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if out := r.Env; out["K"] != "ab" || out["H"] != "/home/u" || out["S"] != "enc:v3:x" {
		t.Errorf("expand = %v", out)
	}
}

func TestResolveExpansionSeesShellThroughUnset(t *testing.T) {
	// An unset key is simply absent from the resolved env, so the shell value
	// passes through: expansion sees the same shell env the child will get.
	// The name avoids the ENVER_ prefix: those variables are hidden from
	// interpolation altogether.
	t.Setenv("TEST_TOKEN_SRC", "live-value")

	fenced := config.Config{Profiles: map[string]config.Profile{
		"p": {Env: map[string]string{"DERIVED": "${TEST_TOKEN_SRC}"}, Unset: config.Unsets{"TEST_TOKEN_SRC"}},
	}}
	got, err := resolveCfg(fenced, []string{"p"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["DERIVED"] != "live-value" {
		t.Fatalf("DERIVED = %q, want live-value: the shell value passes through an unset", got.Env["DERIVED"])
	}
	if _, ok := got.Env["TEST_TOKEN_SRC"]; ok {
		t.Fatalf("unset key leaked into the resolved env: %v", got.Env)
	}
}

func TestRunNoProfileNoDefault(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfg := "profiles:\n  dev:\n    env:\n      FOO: bar\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true}
	err := Run([]string{"--", "echo", "hi"}, 0, opts)
	if err == nil {
		t.Fatal("Run returned nil, want an error")
	}
	// The refusal states the fact alone; the command that sets the default is
	// its next step, apart from the text.
	typed, ok := errors.AsType[*apperr.Error](err)
	if !ok || typed.Msg != "no profile specified and no default set in config" {
		t.Fatalf("err = %v, want the fact alone", err)
	}
	if typed.Hint.Text != "" || typed.Hint.Run == nil || typed.Hint.Run.Verb != "default" || strings.Join(typed.Hint.Run.Args, " ") != "<profile>" {
		t.Fatalf("the next step must be one command, got %+v", typed.Hint)
	}
}

func TestResolveKeyFromCache(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "key")
	salt := []byte("0123456789abcdef")
	key := make([]byte, 32)
	if err := store.WriteKeyCache(cachePath, crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatalf("write cache: %v", err)
	}
	got, err := resolveKey(Options{KeyPath: cachePath})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	gotKey, gotSalt := got.Bytes, got.Salt
	if !bytes.Equal(gotKey, key) || !bytes.Equal(gotSalt, salt) {
		t.Fatalf("key=%x salt=%x, want %x/%x", gotKey, gotSalt, key, salt)
	}
}

// TestKeyAvailable pins the no-prompt key probe the add gate reads: only a key
// that actually resolves counts, from the key file or ENVER_KEY, and a broken key
// source answers false rather than passing for a usable key.
func TestKeyAvailable(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	keyFile := store.KeyPath()

	if KeyAvailable(Options{}) {
		t.Fatal("no key file and no ENVER_KEY must report false")
	}
	if err := store.GenerateKey(keyFile, true); err != nil {
		t.Fatal(err)
	}
	if !KeyAvailable(Options{}) {
		t.Fatal("a keygen'd key file must report true")
	}
	key, _, err := store.LoadKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENVER_KEY", crypto.EncodeKey(key))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if !KeyAvailable(Options{}) {
		t.Fatal("ENVER_KEY must report true")
	}
	t.Setenv("ENVER_KEY", "not-a-key")
	if KeyAvailable(Options{}) {
		t.Fatal("a key that fails to decode must report false")
	}
}

func TestResolveKeyOrPromptSkipsSourceWhenKeyResolves(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "key")
	salt := []byte("0123456789abcdef")
	key := make([]byte, 32)
	if err := store.WriteKeyCache(cachePath, crypto.NewKeyCache(salt, key)); err != nil {
		t.Fatalf("write cache: %v", err)
	}
	called := false
	got, gotSalt, err := ResolveKeyOrPrompt(Options{KeyPath: cachePath}, func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		called = true
		return nil, crypto.Argon2Params{}, crypto.Sample{}, nil
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if called {
		t.Fatal("salt source must stay idle when a key resolves")
	}
	if !bytes.Equal(got, key) || !bytes.Equal(gotSalt, salt) {
		t.Fatalf("key=%x salt=%x, want %x/%x", got, gotSalt, key, salt)
	}
}

func TestResolveKeyOrPromptNoSaltErrors(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	_, _, err := ResolveKeyOrPrompt(Options{}, func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		return nil, crypto.Argon2Params{}, crypto.Sample{}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "no key found") {
		t.Fatalf("expected no-key-found error, got: %v", err)
	}
}

func TestResolveRecovery(t *testing.T) {
	h := &testHooks{}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")

	salt := []byte("0123456789abcdef")
	pass := "hunter2"
	key, err := crypto.DeriveKey(pass, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	enc, err := crypto.EncryptValue("secret", "API_KEY", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	cfg := config.Config{Profiles: map[string]config.Profile{
		"e": {Env: map[string]string{"API_KEY": enc}},
	}}
	h.prompt = func(prompt string) (string, error) { return pass, nil }
	h.interactive = true

	r, err := resolveCfg(cfg, []string{"e"}, h.apply(Options{}))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Env["API_KEY"] != "secret" {
		t.Fatalf("decrypted = %q, want secret", r.Env["API_KEY"])
	}
	if _, err := os.Stat(store.KeyPath()); err != nil {
		t.Fatalf("cache not written: %v", err)
	}
}

// TestResolveRecoveryNotifiesKeyCache pins that a successful recovery tells
// the user where the derived key was cached, and a failed one says nothing.
func TestResolveRecoveryNotifiesKeyCache(t *testing.T) {
	h := &testHooks{}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")

	salt := []byte("0123456789abcdef")
	key, err := crypto.DeriveKey("hunter2", salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "API_KEY", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Profiles: map[string]config.Profile{"e": {Env: map[string]string{"API_KEY": enc}}}}

	var notices []string
	h.interactive = true
	h.notices = func(msg string) { notices = append(notices, msg) }

	h.prompt = func(string) (string, error) { return "wrong", nil }
	if _, err := resolveCfg(cfg, []string{"e"}, h.apply(Options{})); err == nil {
		t.Fatal("a wrong passphrase must fail")
	}
	if len(notices) != 0 {
		t.Fatalf("a failed recovery must not notify, got %q", notices)
	}

	h.prompt = func(string) (string, error) { return "hunter2", nil }
	if _, err := resolveCfg(cfg, []string{"e"}, h.apply(Options{})); err != nil {
		t.Fatal(err)
	}
	want := "key cached at " + store.KeyPath() + " (mode 0600); delete it to forget the key"
	if len(notices) != 1 || notices[0] != want {
		t.Fatalf("notices = %q, want [%q]", notices, want)
	}
}

func TestResolveRecoveryWrongPassphrase(t *testing.T) {
	h := &testHooks{}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")

	salt := []byte("0123456789abcdef")
	key, _ := crypto.DeriveKey("right", salt, crypto.CurrentParams)
	enc, _ := crypto.EncryptValue("secret", "K", key, salt, crypto.CurrentParams)
	cfg := config.Config{Profiles: map[string]config.Profile{
		"e": {Env: map[string]string{"API_KEY": enc}},
	}}
	h.prompt = func(prompt string) (string, error) { return "wrong", nil }
	h.interactive = true

	if _, err := resolveCfg(cfg, []string{"e"}, h.apply(Options{})); err == nil || !strings.Contains(err.Error(), "wrong passphrase") {
		t.Fatalf("expected wrong-passphrase error, got: %v", err)
	}
}

func TestResolveRecoveryNonInteractive(t *testing.T) {
	h := &testHooks{}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")

	salt := []byte("0123456789abcdef")
	key, _ := crypto.DeriveKey("hunter2", salt, crypto.CurrentParams)
	enc, _ := crypto.EncryptValue("secret", "K", key, salt, crypto.CurrentParams)
	cfg := config.Config{Profiles: map[string]config.Profile{
		"e": {Env: map[string]string{"API_KEY": enc}},
	}}
	h.interactive = false

	if _, err := resolveCfg(cfg, []string{"e"}, h.apply(Options{})); err == nil || !strings.Contains(err.Error(), "no key found") {
		t.Fatalf("expected no-key-found error, got: %v", err)
	}
}

func TestResolveForeignEncFailsLoudly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfgContent := "profiles:\n  p:\n    env:\n      TOKEN: enc:v2:YWJj\n"
	if err := os.WriteFile(path, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCfg(cfg, []string{"p"}, Options{}); err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Fatalf("err = %v, want unsupported encrypted value", err)
	}
}

func TestResolveRecoveryUsesEmbeddedParams(t *testing.T) {
	h := &testHooks{}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")

	salt := make([]byte, crypto.SaltSize)
	custom := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	key, err := crypto.DeriveKey("hunter2", salt, custom)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.EncryptValue("secret", "TOKEN", key, salt, custom)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Profiles: map[string]config.Profile{
		"p": {Env: map[string]string{"TOKEN": enc}},
	}}
	h.prompt = func(string) (string, error) { return "hunter2", nil }
	h.interactive = true

	r, err := resolveCfg(cfg, []string{"p"}, h.apply(Options{}))
	if err != nil {
		t.Fatalf("recovery must derive with embedded params: %v", err)
	}
	if r.Env["TOKEN"] != "secret" {
		t.Fatalf("TOKEN = %q, want secret", r.Env["TOKEN"])
	}
}

func TestResolveDefaultAppliesDefaultAndResolves(t *testing.T) {
	// Create a fixture config with a default profile and a shared value.
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgContent := `default: dev
profiles:
  dev:
    env:
      SHARED: dev-value
  prod:
    env:
      SHARED: prod-value
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	// Empty profile name should resolve to the default profile.
	opts := Options{ConfigPath: cfgPath, NoLocal: true}
	name, r, err := ResolveProfiles(opts, nil)
	if err != nil {
		t.Fatalf("ResolveDefault with empty profile: %v", err)
	}
	if name != "dev" {
		t.Fatalf("profile = %q, want dev", name)
	}
	if r.Env["SHARED"] != "dev-value" {
		t.Fatalf("env[SHARED] = %q, want dev-value", r.Env["SHARED"])
	}

	// Named profile should resolve directly.
	name, r, err = ResolveProfiles(opts, []string{"prod"})
	if err != nil {
		t.Fatalf("ResolveDefault with named profile: %v", err)
	}
	if name != "prod" {
		t.Fatalf("profile = %q, want prod", name)
	}
	if r.Env["SHARED"] != "prod-value" {
		t.Fatalf("env[SHARED] = %q, want prod-value", r.Env["SHARED"])
	}

	// Unknown profile must error.
	if _, _, err := ResolveProfiles(opts, []string{"missing"}); err == nil {
		t.Fatal("ResolveDefault on unknown profile must error")
	}
}

func TestResolveRecoveryConflictingEras(t *testing.T) {
	h := &testHooks{}
	// Two eras in one profile cannot share a passphrase-derived key; picking a
	// salt by map order would flip recovery between working and failing per
	// run, so Resolve must report the conflict instead.
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ENVER_KEY", "")

	saltA := []byte("0123456789abcdef")
	saltB := []byte("fedcba9876543210")
	keyA, _ := crypto.DeriveKey("hunter2", saltA, crypto.CurrentParams)
	keyB, _ := crypto.DeriveKey("hunter2", saltB, crypto.CurrentParams)
	encA, _ := crypto.EncryptValue("a", "K", keyA, saltA, crypto.CurrentParams)
	encB, _ := crypto.EncryptValue("b", "K", keyB, saltB, crypto.CurrentParams)
	h.prompt = func(prompt string) (string, error) { return "hunter2", nil }
	h.interactive = true

	cfg := config.Config{Profiles: map[string]config.Profile{
		"e": {Env: map[string]string{"A": encA, "B": encB}},
	}}
	if _, err := resolveCfg(cfg, []string{"e"}, h.apply(Options{})); err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("expected era-conflict error, got: %v", err)
	}
}

// TestChildSeesShellValueThroughUnset pins the headline contract end to end:
// the profile suppresses the key, yet the child inherits the shell's live
// value because suppression merely omits it from the overlay.
func TestChildSeesShellValueThroughUnset(t *testing.T) {
	const k = "ENVER_TEST_PASS_THROUGH"
	t.Setenv(k, "shell-live")
	cfg := config.Config{Profiles: map[string]config.Profile{"p": {
		Env:   map[string]string{"OTHER": "x"},
		Unset: config.Unsets{k},
	}}}
	r, err := resolveCfg(cfg, []string{"p"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Env[k]; ok {
		t.Fatalf("resolved env carries the unset key: %v", r.Env)
	}
	seen := 0
	for _, kv := range runner.MergedEnv(osEnvMap(), r.Env) {
		if strings.HasPrefix(kv, k+"=") {
			seen++
			if kv != k+"=shell-live" {
				t.Fatalf("child got %q, want the shell value", kv)
			}
		}
	}
	if seen != 1 {
		t.Fatalf("child env mentions %s %d times, want exactly once with the shell value", k, seen)
	}
}

func TestChdir(t *testing.T) {
	// Anchor a restorable cwd first: t.Chdir undoes any move the test makes.
	t.Chdir(t.TempDir())

	if err := Chdir(""); err != nil {
		t.Fatalf(`Chdir("") = %v, want nil`, err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	if err := Chdir(missing); err == nil {
		t.Fatalf("Chdir(%q) = nil, want an error", missing)
	}
	dir := t.TempDir()
	if err := Chdir(dir); err != nil {
		t.Fatalf("Chdir(%q) = %v, want nil", dir, err)
	}
	// SameFile, not string equality: Getwd returns the OS-canonical path,
	// which differs from t.TempDir() on hosts whose temp root is a symlink
	// (macOS: /var -> /private/var) even though Chdir landed correctly.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() = %v, want nil", err)
	}
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	wi, err := os.Stat(wd)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(di, wi) {
		t.Fatalf("cwd = %q, want %q", wd, dir)
	}
}

func TestMatchingProfiles(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgContent := "profiles:\n  alpha:\n    env:\n      A: \"1\"\n  beta:\n    env:\n      B: \"2\"\n  delta:\n    extends: [alpha]\n"
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true}

	if got := MatchingProfiles(opts, ""); !slices.Equal(got, []string{"alpha", "beta", "delta"}) {
		t.Fatalf(`MatchingProfiles("") = %v, want all three`, got)
	}
	if got := MatchingProfiles(opts, "be"); !slices.Equal(got, []string{"beta"}) {
		t.Fatalf(`MatchingProfiles("be") = %v, want [beta]`, got)
	}
	// No match: the pre-allocated result slice comes back empty but non-nil;
	// only a load error yields a true nil.
	if got := MatchingProfiles(opts, "zz"); got == nil || len(got) != 0 {
		t.Fatalf(`MatchingProfiles("zz") = %v, want empty non-nil`, got)
	}
	missing := Options{ConfigPath: filepath.Join(dir, "missing.yaml"), NoLocal: true}
	// A missing config file is not an error: load yields an empty Config, so
	// completion comes back empty, not nil.
	if got := MatchingProfiles(missing, ""); got == nil || len(got) != 0 {
		t.Fatalf("MatchingProfiles(missing config) = %v, want empty non-nil", got)
	}
	broken := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(broken, []byte("["), 0o600); err != nil {
		t.Fatal(err)
	}
	// Only a real load error (here: unparseable YAML) yields nil.
	if got := MatchingProfiles(Options{ConfigPath: broken, NoLocal: true}, ""); got != nil {
		t.Fatalf("MatchingProfiles(unparseable config) = %v, want nil", got)
	}
}

// TestMatchingRemoteProfiles pins the variant add and edit use: it narrows the
// merged view to names a remote projects, so a user layer's own name never
// reaches a list that already refuses it.
func TestMatchingRemoteProfiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Root(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rs.ContentPath("llm"), []byte("profiles:\n  ollama:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgContent := "profiles:\n  alpha:\n    env:\n      A: \"1\"\nremotes:\n  llm:\n    url: https://example.com/llm.yaml\n"
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true}

	if got := MatchingRemoteProfiles(opts, ""); !slices.Equal(got, []string{"llm/ollama"}) {
		t.Fatalf(`MatchingRemoteProfiles("") = %v, want [llm/ollama]`, got)
	}
	if got := MatchingRemoteProfiles(opts, "llm/"); !slices.Equal(got, []string{"llm/ollama"}) {
		t.Fatalf(`MatchingRemoteProfiles("llm/") = %v, want [llm/ollama]`, got)
	}
	if got := MatchingRemoteProfiles(opts, "al"); got == nil || len(got) != 0 {
		t.Fatalf(`MatchingRemoteProfiles("al") = %v, want the own name filtered out`, got)
	}
}

// TestMatchingRemoteProfilesForTarget pins the -g variant: the write target
// narrows the remote-projected names to the records it declares itself, so a
// global bootstrap is never offered a name only the local layer's record
// projects.
func TestMatchingRemoteProfilesForTarget(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Root(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rs.ContentPath("llm"), []byte("profiles:\n  ollama:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "llm", config.RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgContent := "profiles:\n  alpha:\n    env:\n      A: \"1\"\nremotes:\n  llm:\n    url: https://example.com/llm.yaml\n"
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: cfgPath, NoLocal: true}

	declaring := config.Config{Remotes: map[string]config.RemoteRecord{
		"llm": {URL: "https://example.com/llm.yaml"},
	}}
	if got := MatchingRemoteProfilesForTarget(opts, "", declaring); !slices.Equal(got, []string{"llm/ollama"}) {
		t.Fatalf(`MatchingRemoteProfilesForTarget("", llm declared) = %v, want [llm/ollama]`, got)
	}
	if got := MatchingRemoteProfilesForTarget(opts, "", config.Config{}); got == nil || len(got) != 0 {
		t.Fatalf(`MatchingRemoteProfilesForTarget("", no record) = %v, want the invisible name filtered out`, got)
	}
	other := config.Config{Remotes: map[string]config.RemoteRecord{
		"llm": {URL: "https://example.com/other.yaml"},
	}}
	if got := MatchingRemoteProfilesForTarget(opts, "", other); got == nil || len(got) != 0 {
		t.Fatalf(`MatchingRemoteProfilesForTarget("", other source) = %v, want the record pointing elsewhere filtered out`, got)
	}
}

func TestChildEnvDropsEnverKey(t *testing.T) {
	t.Setenv("ENVER_KEY", "sk-decrypt-master")
	env, _, err := childEnv(Options{}, map[string]string{"ENVER_INJECTED": "yes"})
	if err != nil {
		t.Fatalf("stripping must not error: %v", err)
	}
	sawKey, sawInjected := false, false
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case envname.Equal(k, "ENVER_KEY"):
			sawKey = true
		case k == "ENVER_INJECTED":
			sawInjected = true
		}
	}
	if sawKey {
		t.Fatal("ENVER_KEY leaked into the child environment")
	}
	if !sawInjected {
		t.Fatal("profile env missing from the child environment")
	}
}

func TestChildEnvForwardKeepsEnverKey(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	t.Setenv("ENVER_KEY", key)
	t.Setenv("ENVER_FORWARD_KEY", "1")
	env, notice, err := childEnv(Options{}, map[string]string{"ENVER_INJECTED": "yes"})
	if err != nil {
		t.Fatalf("forwarding must not error: %v", err)
	}
	if notice != "" {
		t.Fatalf("an explicit opt-in must not warn, got notice %q", notice)
	}
	sawKey, sawInjected := false, false
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case envname.Equal(k, "ENVER_KEY"):
			sawKey = true
			if v != key {
				t.Fatalf("child ENVER_KEY = %q, want the forwarded key %q", v, key)
			}
		case k == "ENVER_INJECTED":
			sawInjected = true
		}
	}
	if !sawKey {
		t.Fatal("ENVER_FORWARD_KEY must keep ENVER_KEY in the child environment")
	}
	if !sawInjected {
		t.Fatal("profile env missing from the child environment")
	}
}

func TestChildEnvNoticeWhenKeyStripped(t *testing.T) {
	t.Setenv("ENVER_KEY", "sk-decrypt-master")
	_, notice, err := childEnv(Options{}, nil)
	if err != nil {
		t.Fatalf("stripping must not error: %v", err)
	}
	if !strings.Contains(notice, "ENVER_FORWARD_KEY=1") {
		t.Fatalf("stripping a set key must point at ENVER_FORWARD_KEY, got %q", notice)
	}

	t.Setenv("ENVER_KEY", "")
	_, notice, err = childEnv(Options{}, nil)
	if err != nil {
		t.Fatalf("stripping must not error: %v", err)
	}
	if notice != "" {
		t.Fatalf("an unset ENVER_KEY needs no notice, got %q", notice)
	}
}

func TestChildEnvForwardMaterializesKeyFileKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := store.GenerateKey(path, false); err != nil {
		t.Fatal(err)
	}
	fileKey, _, err := store.LoadKey(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENVER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("ENVER_FORWARD_KEY", "1")
	env, notice, err := childEnv(Options{KeyPath: path}, nil)
	if err != nil {
		t.Fatalf("forwarding a key-file key must not error: %v", err)
	}
	if notice != "" {
		t.Fatalf("an explicit opt-in must not warn, got notice %q", notice)
	}
	want := base64.StdEncoding.EncodeToString(fileKey)
	sawKey := false
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if !envname.Equal(k, "ENVER_KEY") {
			continue
		}
		sawKey = true
		if v != want {
			t.Fatalf("child ENVER_KEY = %q, want the --key file key %q", v, want)
		}
	}
	if !sawKey {
		t.Fatal("the resolved --key key must be materialized as the child's ENVER_KEY")
	}
}

func TestChildEnvForwardWithoutKeyLeavesNone(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	t.Setenv("ENVER_FORWARD_KEY", "1")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	env, notice, err := childEnv(Options{}, map[string]string{"ENVER_INJECTED": "yes"})
	if err != nil {
		t.Fatalf("forwarding with no key anywhere must not error: %v", err)
	}
	if notice != "" {
		t.Fatalf("nothing was dropped, so no notice, got %q", notice)
	}
	sawInjected := false
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if envname.Equal(k, "ENVER_KEY") {
			t.Fatalf("no key to forward, yet the child env still carries %q", kv)
		}
		if k == "ENVER_INJECTED" {
			sawInjected = true
		}
	}
	if !sawInjected {
		t.Fatal("profile env missing from the child environment")
	}
}

func TestChildEnvForwardInvalidKeyFails(t *testing.T) {
	t.Setenv("ENVER_KEY", "not-base64!!!")
	t.Setenv("ENVER_FORWARD_KEY", "1")
	_, _, err := childEnv(Options{}, nil)
	if err == nil {
		t.Fatal("forwarding undecodable key material must fail loudly, not silently drop the key")
	}
}

// TestLoadUnderViewIsSilent pins the loader's two promises: the advisories the
// merged load already reported are not replayed, and the view itself carries
// none, while the remote under the name shows through.
func TestWithProfileVarReplacesProfileValue(t *testing.T) {
	in := map[string]string{"A": "1", "ENVER_PROFILE": "mine"}
	out := withProfileVar(in, "a+b")
	if out["ENVER_PROFILE"] != "a+b" || out["A"] != "1" || in["ENVER_PROFILE"] != "mine" {
		t.Fatalf("withProfileVar = %v (input %v)", out, in)
	}
	if runtime.GOOS == "windows" {
		out = withProfileVar(map[string]string{"enver_profile": "mine"}, "p")
		if len(out) != 1 || out["ENVER_PROFILE"] != "p" {
			t.Fatalf("a case variant must be replaced on Windows: %v", out)
		}
	}
}

// testHooks stands in for the terminal and the output sinks the CLI hands the
// use cases. A test sets the fields it drives, then passes h.apply(opts).
type testHooks struct {
	interactive bool
	prompt      func(string) (string, error)
	ask         func(string, bool) (bool, error)
	notices     func(string)
	warn        func([]config.Warning)
}

func (h *testHooks) apply(o Options) Options {
	o.Interactive = func() bool { return h.interactive }
	o.Prompt = func(p string) (string, error) {
		if h.prompt == nil {
			return "", errors.New("no prompt in this test")
		}
		return h.prompt(p)
	}
	// Pressing Enter takes the default: recovery keeps the key unless the
	// test answers the question itself.
	o.Ask = func(msg string, def bool) (bool, error) {
		if h.ask != nil {
			return h.ask(msg, def)
		}
		return def, nil
	}
	o.Notice = func(m string) {
		if h.notices != nil {
			h.notices(m)
		}
	}
	o.Warn = func(w []config.Warning) {
		if h.warn != nil {
			h.warn(w)
		}
	}
	return o
}

func (h *testHooks) keygen(o KeygenOptions) KeygenOptions {
	full := h.apply(Options{})
	o.Interactive, o.Prompt = full.Interactive, full.Prompt
	return o
}

// resolveCfg resolves profiles of cfg, stood up as the one layer of a view,
// through the read commands' decryption seam.
func resolveCfg(cfg config.Config, profiles []string, opts Options) (config.Resolved, error) {
	view := config.StackView{Stack: resolve.Stack{{Kind: resolve.Global, Doc: cfg.Model()}}}
	return ResolveView(view, profiles, opts)
}

// TestRemoteValueYourKeyOpensWarns: a remote's author seals with their own
// key, so remote ciphertext your key opens is most likely yours, copied out
// of a config you published. It still resolves, with a warning naming it.
func TestRemoteValueYourKeyOpensWarns(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	keyPath := wrongKeyFile(t)
	key, salt, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	mine, err := crypto.EncryptValue("my-secret", "OTEL_HEADERS", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	content := "profiles:\n  base:\n    env:\n      OTEL_HEADERS: " + mine + "\n"
	cfgPath := remoteFixture(t, content, "profiles:\n  dev:\n    extends: [llm/base]\n")
	var warned []config.Warning
	opts := Options{ConfigPath: cfgPath, NoLocal: true, KeyPath: keyPath, Warn: func(w []config.Warning) { warned = append(warned, w...) }}
	_, r, err := ResolveProfiles(opts, []string{"dev"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Env["OTEL_HEADERS"] != "my-secret" {
		t.Fatal("the value must still resolve")
	}
	// One advisory, the fact alone: what to do about it is to look into where
	// the value came from, which is not a command.
	if len(warned) != 1 || warned[0].Text != "remote value decrypts with your key: OTEL_HEADERS; a remote should not carry your own ciphertext, check where it came from" || !warned[0].Hint.IsZero() {
		t.Fatalf("want the remote-ciphertext warning as the fact alone, got %+v", warned)
	}
	if strings.Contains(warned[0].Text+warned[0].Hint.Text, "my-secret") {
		t.Fatal("the warning leaks the value")
	}
}

// TestOwnValueYourKeyOpensIsQuiet: your own layer's ciphertext opening with
// your key is the normal case and draws no warning.
func TestOwnValueYourKeyOpensIsQuiet(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	keyPath := wrongKeyFile(t)
	key, salt, err := store.LoadKey(keyPath)
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	mine, err := crypto.EncryptValue("my-secret", "TOKEN", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := remoteFixture(t, "profiles:\n  base:\n    env:\n      A: \"1\"\n", "profiles:\n  dev:\n    extends: [llm/base]\n    env:\n      TOKEN: "+mine+"\n")
	var warned []config.Warning
	opts := Options{ConfigPath: cfgPath, NoLocal: true, KeyPath: keyPath, Warn: func(w []config.Warning) { warned = append(warned, w...) }}
	if _, _, err := ResolveProfiles(opts, []string{"dev"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(warned) != 0 {
		t.Fatalf("own ciphertext must not warn: %+v", warned)
	}
}

// TestLaunchAdvisoriesReachTheShell: what the run path has to say before the
// child starts reaches the function the shell hands in, as plain text with
// no prefix — the shell names the command and prints the lines. A profile
// that sets enver's own variable for the child is a warning; a key the
// environment holds and the child does not get is a notice. The run stops
// at the launch, which the test replaces, so nothing is started.
func TestLaunchAdvisoriesReachTheShell(t *testing.T) {
	cfg := "profiles:\n  p:\n    env:\n      ENVER_PROFILE: mine\n"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENVER_KEY", "not-a-real-key")
	var said []string
	var areWarnings []bool
	var sessionWarnings []config.Warning
	var sessionNotices []string
	launched := false
	opts := Options{ConfigPath: path, NoLocal: true}
	opts.Launch = func([]string, []string, []string, string, io.Writer) (int, error) { launched = true; return 0, nil }
	opts.LaunchNote = func(warning bool, text string) { said, areWarnings = append(said, text), append(areWarnings, warning) }
	opts.Warn = func(lines []config.Warning) { sessionWarnings = append(sessionWarnings, lines...) }
	opts.Notice = func(msg string) { sessionNotices = append(sessionNotices, msg) }
	if err := Run([]string{"p", "--", "true"}, 1, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !launched {
		t.Fatal("the child was not launched")
	}
	wantSaid := []string{
		`profile sets ENVER_PROFILE; enver sets it to "p" for the child`,
		"ENVER_KEY is not passed to the child and is not available to $VAR interpolation; set ENVER_FORWARD_KEY=1 to forward it",
	}
	if !slices.Equal(said, wantSaid) {
		t.Fatalf("the launch said %q, want %q", said, wantSaid)
	}
	if !slices.Equal(areWarnings, []bool{true, false}) {
		t.Fatalf("which of them are warnings = %v, want [true false]", areWarnings)
	}
	if len(sessionWarnings) != 0 || len(sessionNotices) != 0 {
		t.Fatalf("the sinks of the session got warnings %v and notices %q, want neither: the run must not borrow them", sessionWarnings, sessionNotices)
	}
}

// TestLaunchAdvisoriesStaySilentWhenThereIsNothingToSay: a profile that
// leaves enver's variable alone and an environment without a key to withhold
// say nothing before the child starts, with no sink set at all.
func TestLaunchAdvisoriesStaySilentWhenThereIsNothingToSay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: path, NoLocal: true}
	opts.Launch = func([]string, []string, []string, string, io.Writer) (int, error) { return 0, nil }
	opts.LaunchNote = func(bool, string) { t.Error("nothing to say, but the launch said something") }
	if err := Run([]string{"p", "--", "true"}, 1, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// TestTheNotesOfTheLoadStayOnTheSinkOfTheSession: a note the load raises,
// about an untrusted local file, reaches the sink of the session and never
// the sink of the launch. Replacing the sinks of the session for one command
// moved the load's notes under that command's name once. The note has a next
// step, so it goes to the sink for a note with a next step, as the fact and
// the step apart.
func TestTheNotesOfTheLoadStayOnTheSinkOfTheSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	untrusted := "profiles:\n  q:\n    env:\n      B: \"2\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".enver.yaml"), []byte(untrusted), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	var launchNotes, sessionNotices, sessionNotes []string
	var steps []apperr.Hint
	opts := Options{ConfigPath: path}
	// The note about an untrusted file rides with the load advisories, so the
	// load is given the sink it reports them on.
	opts.Warn = func([]config.Warning) {}
	opts.Launch = func([]string, []string, []string, string, io.Writer) (int, error) { return 0, nil }
	opts.LaunchNote = func(bool, string) { launchNotes = append(launchNotes, "a note") }
	opts.Notice = func(msg string) { sessionNotices = append(sessionNotices, msg) }
	opts.NoticeWithHint = func(msg string, hint apperr.Hint) {
		sessionNotes, steps = append(sessionNotes, msg), append(steps, hint)
	}
	if err := Run([]string{"p", "--", "true"}, 1, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(sessionNotes) != 1 || sessionNotes[0] != "ignoring untrusted ./.enver.yaml (never allowed)" {
		t.Fatalf("the notes of the session = %q, want the one about the untrusted file", sessionNotes)
	}
	if len(steps) != 1 || steps[0].Run == nil || steps[0].Run.Verb != "allow" {
		t.Fatalf("the next steps of the session = %+v, want the one command allow", steps)
	}
	if len(sessionNotices) != 0 {
		t.Fatalf("a note with a next step reached the sink of a note without one: %q", sessionNotices)
	}
	if len(launchNotes) != 0 {
		t.Fatalf("a note of the load reached the sink of the launch: %q", launchNotes)
	}
}

// TestANoteWithoutANextStepKeepsItsSink pins that a note with no next step,
// such as the one about a key that was cached, still goes to the plain sink.
func TestANoteWithoutANextStepKeepsItsSink(t *testing.T) {
	var notes []string
	var withHint []string
	opts := Options{}
	opts.notice("key cached at /k")
	opts.noticeWithHint("ignored", apperr.Hint{Run: &apperr.Command{Verb: "allow"}})
	if len(notes) != 0 || len(withHint) != 0 {
		t.Fatalf("a note reached a sink nobody set: %q %q", notes, withHint)
	}
	opts.Notice = func(msg string) { notes = append(notes, msg) }
	opts.NoticeWithHint = func(msg string, _ apperr.Hint) { withHint = append(withHint, msg) }
	opts.notice("key cached at /k")
	opts.noticeWithHint("ignored", apperr.Hint{})
	if len(notes) != 1 || notes[0] != "key cached at /k" {
		t.Fatalf("notes = %q", notes)
	}
	if len(withHint) != 1 || withHint[0] != "ignored" {
		t.Fatalf("notes with a next step = %q", withHint)
	}
}

// TestRunReturnsTheRefusalOfTheLaunch: a start that did not happen comes
// back from Run as the launcher's refusal, untouched, so the shell prints it
// with the exit class it carries.
func TestRunReturnsTheRefusalOfTheLaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refusal := &runner.NotFound{Command: "no-such-tool"}
	opts := Options{ConfigPath: path, NoLocal: true}
	opts.Launch = func([]string, []string, []string, string, io.Writer) (int, error) { return 127, refusal }
	err := Run([]string{"p", "--", "no-such-tool"}, 1, opts)
	if !errors.Is(err, refusal) || err.Error() != "command not found: no-such-tool" {
		t.Fatalf("Run = %v, want the launcher's refusal as it is", err)
	}
	if apperr.CodeOf(err) != 127 {
		t.Fatalf("exit class = %d, want 127", apperr.CodeOf(err))
	}
	if _, ok := errors.AsType[*LaunchRefusal](err); !ok {
		t.Fatalf("Run = %T, want a refusal marked as the launch's: the shell cannot tell it from a refusal that came before the launch", err)
	}
}

// TestRunDoesNotMarkARefusalBeforeTheLaunch: a refusal raised before the
// child was to start — a profile that is not there — carries no mark of the
// launch, so the shell keeps printing it the way it printed it before.
func TestRunDoesNotMarkARefusalBeforeTheLaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ConfigPath: path, NoLocal: true}
	opts.Launch = func([]string, []string, []string, string, io.Writer) (int, error) { return 0, nil }
	err := Run([]string{"nosuch", "--", "true"}, 1, opts)
	if _, marked := errors.AsType[*LaunchRefusal](err); err == nil || marked {
		t.Fatalf("Run = %v, want a plain refusal before the launch", err)
	}
}

// TestRunHandsTheLauncherTheShellWriter: the writer the shell gives for a
// start that fails for good reaches the launcher as it is.
func TestRunHandsTheLauncherTheShellWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var shell bytes.Buffer
	var got io.Writer
	opts := Options{ConfigPath: path, NoLocal: true, LaunchErr: &shell}
	opts.Launch = func(_ []string, _ []string, _ []string, _ string, execErr io.Writer) (int, error) {
		got = execErr
		return 0, nil
	}
	if err := Run([]string{"p", "--", "true"}, 1, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got != io.Writer(&shell) {
		t.Fatalf("the launcher got %v, want the writer the shell handed in", got)
	}
}

// The refusal about a missing key states the fact alone and carries its next
// step apart: the two-line form is built by the shell, not spelled here. The
// next step is a sentence, not one command, because it names three ways.
func TestNoKeyCarriesItsNextStep(t *testing.T) {
	err := WithEncryptedKeys(ErrNoKey, []string{"DB_PASS", "API_KEY"})
	if got, want := err.Error(), "no key found (encrypted: API_KEY, DB_PASS)"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	var typed *apperr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("the refusal is not typed: %T", err)
	}
	if typed.Code != apperr.Key {
		t.Fatalf("Code = %d, want %d", typed.Code, apperr.Key)
	}
	if typed.Hint.Run != nil {
		t.Fatalf("the next step is not one command: %#v", typed.Hint.Run)
	}
	if got, want := typed.Hint.Text, "enver keygen, or pass --key <file>, or set ENVER_KEY"; got != want {
		t.Fatalf("Hint.Text = %q, want %q", got, want)
	}
	if !errors.Is(err, ErrNoKey) {
		t.Fatal("the annotated refusal must still match ErrNoKey")
	}
}

// A key that does not open the values carries a next step that names both
// ways out: the key the values were written for, or a new one, and what a
// new one costs. The fact names every value that stayed closed, in order:
// which one a run meets first is up to the layout of a map, and naming one
// of them sent the user to fix it and straight back for the next.
func TestWrongKeyCarriesItsNextStep(t *testing.T) {
	t.Setenv("ENVER_KEY", "")
	// A fresh user config directory holds no key cache.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := fmt.Sprintf("profiles:\n  work:\n    env:\n      THIRD_ONE: %s\n      API_KEY: %s\n      PLAIN: kept\n      DB_PASS: %s\n",
		encValue(t, "THIRD_ONE", "one"), encValue(t, "API_KEY", "two"), encValue(t, "DB_PASS", "three"))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	_, _, err := ResolveProfiles(Options{ConfigPath: path, NoLocal: true, KeyPath: wrongKeyFile(t)}, []string{"work"})
	if err == nil {
		t.Fatal("a wrong key must fail")
	}
	const head = "decryption failed: wrong key, or the values were encrypted for a different key name (encrypted: API_KEY, DB_PASS, THIRD_ONE; cipher: "
	if got := err.Error(); !strings.HasPrefix(got, head) || !strings.HasSuffix(got, ")") {
		t.Fatalf("Error() = %q, want it to start with %q and to end with a bracket", got, head)
	}
	var typed *apperr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("the refusal is not typed: %T", err)
	}
	if typed.Code != apperr.Key {
		t.Fatalf("Code = %d, want %d", typed.Code, apperr.Key)
	}
	if got, want := typed.Hint.Text, crypto.WrongKeyHint; got != want {
		t.Fatalf("Hint.Text = %q, want %q", got, want)
	}
	if strings.Contains(err.Error(), "PLAIN") {
		t.Fatalf("the fact must name only the values that stayed closed: %v", err)
	}
}

// A key that cannot be read at all, one of the wrong length or one that is
// not the form a key is written in, states its fact alone: the next step
// would have to guess which of the three ways fits.
func TestUnusableKeyStatesItsFactAlone(t *testing.T) {
	for _, c := range []struct{ what, key, fact string }{
		{"too short", base64.StdEncoding.EncodeToString([]byte("sixteen byte key")), "invalid key length: got 16 bytes, want 32"},
		{"not base64", "not base64!", "invalid key (expected base64):"},
	} {
		t.Run(c.what, func(t *testing.T) {
			// The fixture clears every key source; the unusable key goes after it.
			cfgPath := noKeyFixture(t)
			t.Setenv("ENVER_KEY", c.key)
			_, _, err := ResolveProfiles(Options{ConfigPath: cfgPath, NoLocal: true}, []string{"work"})
			if err == nil {
				t.Fatal("an unusable key must fail")
			}
			if !strings.HasPrefix(err.Error(), c.fact) {
				t.Fatalf("Error() = %q, want it to start with %q", err.Error(), c.fact)
			}
			var typed *apperr.Error
			if errors.As(err, &typed) && !typed.Hint.IsZero() {
				t.Fatalf("this refusal names no next step, got %q", typed.Hint.Text)
			}
		})
	}
}
