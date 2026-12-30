package config

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

func TestUpsertRejectsInvalidCandidate(t *testing.T) {
	for mode, write := range map[string]func(string, string, Profile, bool, bool) error{
		"merge": UpsertProfile, "replace": WriteProfile,
	} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			before := []byte("profiles:\n  p: {env: &shared {X: old}}\n  q: {env: {<<: *shared}, unset: [A]}\n")
			if err := os.WriteFile(path, before, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadStack("", false, path); err != nil {
				t.Fatal(err)
			}
			err := write(path, "p", Profile{Env: map[string]string{"A": "one"}}, false, false)
			after, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if err == nil || !strings.Contains(err.Error(), `profile "q" both sets and unsets "A"`) || !bytes.Equal(before, after) {
				t.Fatal("expected rejection of the conflict in q without changing the file")
			}
		})
	}
}

func TestUpsertRejectsSharedUnsetSource(t *testing.T) {
	for name, fields := range map[string]string{
		"list":    "p: {unset: &list [~A, B]}\n  q: {unset: *list}",
		"profile": "p: &shared {unset: [~A, B]}\n  q: {<<: *shared}",
		"item":    "first: {unset: [&key C]}\n  p: {unset: [&key ~A, B]}\n  q: {unset: [*key]}",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			before := []byte("profiles:\n  " + fields + "\n")
			if err := os.WriteFile(path, before, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadStack("", false, path); err != nil {
				t.Fatal(err)
			}
			err := UpsertProfile(path, "p", Profile{Env: map[string]string{"A": "one"}}, false, false)
			after, readErr := os.ReadFile(path)
			if readErr != nil || err == nil || !bytes.Equal(before, after) {
				t.Fatal("expected rejection without changing shared unset")
			}
		})
	}
}

func TestUpsertMatchesDecodedUnset(t *testing.T) {
	for _, tc := range []struct{ field, key, keep string }{
		{"[!!binary QUJD, B]", "ABC", "unset: [B]"},
		{"[!!binary QUJD, B]", "QUJD", "unset: [!!binary QUJD, B]"},
		{"!!binary QUJD", "QUJD", ""},
		{"!!binary QUJD", "ABC", "unset: !!binary QUJD"},
	} {
		t.Run(tc.field+"/"+tc.key, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte("profiles:\n  p:\n    unset: "+tc.field+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := UpsertProfile(path, "p", Profile{Env: map[string]string{tc.key: "one"}}, false, false); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Contains(data, []byte(tc.keep)) || tc.keep == "" && bytes.Contains(data, []byte("unset:")) {
				t.Fatal("wrong unset retained")
			}
		})
	}
}

func TestUpsertDetachesShadowedUnsetItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	before := `profiles:
  first: {unset: [&k 'B']}
  src:
    unset: &list
      - A
      - *k # keep this
  next: {unset: [&k C]}
  p: {unset: *list}
`
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "p", Profile{Env: map[string]string{"A": "one"}}, false, false); err != nil {
		t.Fatal(err)
	}
	view, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	profiles := flat(view).Profiles
	if !slices.Equal(profiles["p"].Unset, Unsets{"B"}) || !slices.Equal(profiles["src"].Unset, Unsets{"A", "B"}) {
		t.Fatal("detached list no longer refers to the original unset name")
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Count(data, []byte("&k")) != 2 || bytes.Count(data, []byte("# keep this")) != 2 {
		t.Fatal("detached item duplicated an anchor or lost its comment")
	}
}

func TestUpsertDetachesAliasedUnset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	before := `profiles:
  source:
    unset: &list
      - &first ~A
      - &second 'B' # keep this
  p:
    unset: *list
  other:
    unset: [*first, C]
`
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"p", "other"} {
		if err := UpsertProfile(path, name, Profile{Env: map[string]string{"A": "one"}}, false, false); err != nil {
			t.Fatal(err)
		}
	}
	view, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	profiles := flat(view).Profiles
	if !slices.Equal(profiles["source"].Unset, Unsets{"A", "B"}) || !slices.Equal(profiles["p"].Unset, Unsets{"B"}) || !slices.Equal(profiles["other"].Unset, Unsets{"C"}) {
		t.Fatal("only imported profiles should lose the matching unset")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte("&second")) != 1 || bytes.Count(data, []byte("'B' # keep this")) != 2 || !bytes.Contains(data, []byte("unset: [C]")) {
		t.Fatal("surviving sequence items lost their style or comments")
	}
}

func TestUpsertPreservesComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `# top-level comment
default: anth

profiles:
  # endpoint for anthropic
  anth:
    env:
      ANTHROPIC_API_KEY: sk-ant-xxx
      ANTHROPIC_MODEL: claude-sonnet-5
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	p := Profile{Env: map[string]string{"ANTHROPIC_BASE_URL": "https://api.anthropic.com"}}
	if err := UpsertProfile(path, "anth", p, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, "# top-level comment") {
		t.Error("top-level comment lost")
	}
	if !strings.Contains(s, "# endpoint for anthropic") {
		t.Error("inline profile comment lost")
	}
	if !strings.Contains(s, "ANTHROPIC_BASE_URL: https://api.anthropic.com") {
		t.Error("new env key not written")
	}
	if !strings.Contains(s, "ANTHROPIC_API_KEY: sk-ant-xxx") {
		t.Error("existing env key lost")
	}
}

func TestUpsertCreatesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.yaml")
	p := Profile{Extends: Extends{"anth"}, Env: map[string]string{"K": "v"}}
	if err := UpsertProfile(path, "new", p, true, false); err != nil {
		t.Fatalf("upsert into missing file: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.Contains(s, "new:") || !strings.Contains(s, "extends: anth") {
		t.Fatalf("created file missing expected content:\n%s", s)
	}
	if !strings.Contains(s, "default: new") {
		t.Fatalf("default not set when requested:\n%s", s)
	}
}

func TestEncryptDecryptFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `default: anth
profiles:
  anth:
    env:
      ~ANTHROPIC_API_KEY: sk-ant-secret-1234567890
      ANTHROPIC_MODEL: claude-sonnet-5
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}

	salt := []byte("0123456789abcdef")
	n, err := EncryptFile(path, key, salt, "", false)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if n != 1 {
		t.Fatalf("encrypted %d values, want 1 (only the marked value is a candidate)", n)
	}
	enc, _ := os.ReadFile(path)
	if !strings.Contains(string(enc), "enc:v4:") {
		t.Fatal("encrypted value not found in file or lacks enc:v4: prefix")
	}
	if !strings.Contains(string(enc), "claude-sonnet-5") {
		t.Fatal("non-secret value got encrypted")
	}

	// idempotent
	n2, err := EncryptFile(path, key, salt, "", false)
	if err != nil {
		t.Fatalf("re-encrypt: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("re-encrypt encrypted %d, want 0 (idempotent)", n2)
	}

	// decrypt restores plaintext
	n3, err := DecryptFile(path, key, "")
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if n3 != 1 {
		t.Fatalf("decrypted %d, want 1", n3)
	}
	dec, _ := os.ReadFile(path)
	if !strings.Contains(string(dec), "sk-ant-secret-1234567890") {
		t.Fatal("decrypted plaintext not restored")
	}
}

func TestEncryptFileEncodesURLSecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	// The fixture intentionally carries URL credentials to prove they encrypt.
	//nolint:gosec
	original := `profiles:
  prod:
    env:
      DATABASE_URL: postgres://user:pass@db.internal:5432/app
      ANTHROPIC_BASE_URL: https://api.anthropic.com
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	salt := []byte("0123456789abcdef")

	n, err := EncryptFile(path, key, salt, "", false)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if n != 1 {
		t.Fatalf("encrypted %d values, want 1 (only DATABASE_URL carries credentials)", n)
	}
	enc, _ := os.ReadFile(path)
	if !strings.Contains(string(enc), "enc:v4:") {
		t.Fatal("DATABASE_URL not encrypted")
	}
	if strings.Contains(string(enc), "user:pass@db.internal") {
		t.Fatal("URL credentials leaked into the encrypted file")
	}
	if !strings.Contains(string(enc), "https://api.anthropic.com") {
		t.Fatal("plain URL without credentials got encrypted")
	}

	n3, err := DecryptFile(path, key, "")
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if n3 != 1 {
		t.Fatalf("decrypted %d, want 1", n3)
	}
	dec, _ := os.ReadFile(path)
	if !strings.Contains(string(dec), "postgres://user:pass@db.internal:5432/app") {
		t.Fatal("URL credentials not restored on decrypt")
	}
}

func TestEncryptFileWrongKeyFailsDecrypt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      ~API_KEY: secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	keyA := make([]byte, 32)
	keyB := make([]byte, 32)
	keyB[0] = 1
	if _, err := EncryptFile(path, keyA, []byte("0123456789abcdef"), "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptFile(path, keyB, ""); err == nil {
		t.Fatal("decrypt with wrong key should fail")
	}
}

func TestCryptoPrefixMatch(t *testing.T) {
	if crypto.IsEncrypted("enc:v2:YWJj") {
		t.Fatal("IsEncrypted must not match foreign enc: prefixes")
	}
}

func TestUpsertWritesEnvCommentAboveEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	p := Profile{Env: map[string]string{"API_KEY": "sk-xxx"}, Comments: map[string]string{"API_KEY": "get this token from vault X"}}
	if err := UpsertProfile(path, "anth", p, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	s := string(mustRead(t, path))
	// Comment renders, indented, on its own line immediately above the entry,
	// regardless of yaml.v3's indent width or key-vs-value attachment.
	re := regexp.MustCompile(`(?m)^[ \t]*# get this token from vault X[ \t]*\n[ \t]*API_KEY:`)
	if !re.MatchString(s) {
		t.Fatalf("comment not rendered above API_KEY entry:\n%s", s)
	}
}

func TestUpsertKeepsCommentWhenValueUpdatedWithoutComment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := UpsertProfile(path, "anth",
		Profile{Env: map[string]string{"API_KEY": "v1"}, Comments: map[string]string{"API_KEY": "from vault"}},
		false, false); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	// Re-upsert the same key with a new value but no comment: value changes,
	// the existing comment must survive.
	if err := UpsertProfile(path, "anth",
		Profile{Env: map[string]string{"API_KEY": "v2"}},
		false, false); err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	s := string(mustRead(t, path))
	if !strings.Contains(s, "API_KEY: v2") {
		t.Fatalf("value not updated:\n%s", s)
	}
	if !strings.Contains(s, "from vault") {
		t.Fatalf("existing comment wiped on re-upsert:\n%s", s)
	}
}

func TestEnvCommentSurvivesEncryptDecrypt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := UpsertProfile(path, "anth",
		Profile{Env: map[string]string{"API_KEY": "sk-secret"}, Comments: map[string]string{"API_KEY": "from vault"}},
		false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	if _, err := EncryptFile(path, key, []byte("0123456789abcdef"), "", false); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	enc := string(mustRead(t, path))
	if !strings.Contains(enc, "from vault") {
		t.Fatalf("comment lost after encrypt:\n%s", enc)
	}
	if _, err := DecryptFile(path, key, ""); err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	dec := string(mustRead(t, path))
	if !strings.Contains(dec, "from vault") {
		t.Fatalf("comment lost after decrypt:\n%s", dec)
	}
}

func TestUpsertForceExtendsClearsExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := UpsertProfile(path, "p", Profile{Extends: Extends{"base"}, Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := UpsertProfile(path, "p", Profile{Env: map[string]string{"B": "2"}}, false, true); err != nil {
		t.Fatalf("forceExtends clear: %v", err)
	}
	prof, _, _, err := ReadProfile(path, "p")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(prof.Extends) > 0 {
		t.Errorf("Extends = %q, want empty (forceExtends cleared it)", prof.Extends)
	}
	if prof.Env["A"] != "1" || prof.Env["B"] != "2" {
		t.Errorf("env should merge to {A:1, B:2}, got %+v", prof.Env)
	}
}

func TestUpsertPreserveExtendsKeepsExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := UpsertProfile(path, "p", Profile{Extends: Extends{"base"}, Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := UpsertProfile(path, "p", Profile{Env: map[string]string{"B": "2"}}, false, false); err != nil {
		t.Fatalf("preserve: %v", err)
	}
	prof, _, _, err := ReadProfile(path, "p")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !prof.Extends.Has("base") {
		t.Errorf("Extends = %q, want base (forceExtends=false preserves it)", prof.Extends)
	}
	if prof.Env["A"] != "1" || prof.Env["B"] != "2" {
		t.Errorf("env should merge to {A:1, B:2}, got %+v", prof.Env)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFirstSaltAndSample(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	key := make([]byte, 32)
	salt := []byte("0123456789abcdef")
	enc, err := crypto.EncryptValue("secret", "K", key, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	// No encrypted values.
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      A: \"1\"\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	gotSalt, _, gotSample, err := FirstSaltAndSample(path)
	if err != nil || gotSalt != nil || gotSample != (crypto.Sample{}) {
		t.Fatalf("plain config: salt=%v sample=%q err=%v, want none", gotSalt, gotSample, err)
	}
	// One encrypted value.
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      A: \""+enc+"\"\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	gotSalt, _, gotSample, err = FirstSaltAndSample(path)
	if err != nil || string(gotSalt) != string(salt) || gotSample != (crypto.Sample{Name: "A", Value: enc}) {
		t.Fatalf("encrypted config: salt=%q sample=%q err=%v, want %q/%q", gotSalt, gotSample, err, salt, enc)
	}
	// Missing file reads as an empty config: no salt, no error.
	gotSalt, _, gotSample, err = FirstSaltAndSample(filepath.Join(dir, "nope.yaml"))
	if err != nil || gotSalt != nil || gotSample != (crypto.Sample{}) {
		t.Fatalf("missing file: salt=%v sample=%q err=%v, want none", gotSalt, gotSample, err)
	}
}

func TestEncryptFileSharesOneSaltPerRun(t *testing.T) {
	// F3 regression: every value encrypted in one EncryptFile run shares the
	// caller salt; per-value salts would strand all but the first value for
	// passphrase recovery.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := "default: anth\nprofiles:\n  anth:\n    env:\n      SECRET_1: value-one\n      SECRET_2: value-two\n      SECRET_3: value-three\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	salt := []byte("0123456789abcdef")
	n, err := EncryptFile(path, key, salt, "", true)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if n != 3 {
		t.Fatalf("encrypted %d values, want 3", n)
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range c.Profiles["anth"].Env {
		got, _, err := crypto.SaltFromValue(v)
		if err != nil {
			t.Fatalf("%s: SaltFromValue: %v", k, err)
		}
		if !bytes.Equal(got, salt) {
			t.Errorf("%s has salt %x, want %x (all values must share one salt)", k, got, salt)
		}
	}
}

func TestEncryptFileSaltStableAcrossRuns(t *testing.T) {
	// F3 regression across runs: the CLI passes the key-cache salt, which is
	// stable between invocations; a second run must reuse it, not mint a new
	// one per value.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := "default: anth\nprofiles:\n  anth:\n    env:\n      ~EXISTING_SECRET: existing-value\n      OTHER_VALUE: new-value-to-encrypt\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	salt := []byte("0123456789abcdef")
	n1, err := EncryptFile(path, key, salt, "", false)
	if err != nil {
		t.Fatalf("first encrypt: %v", err)
	}
	if n1 != 1 {
		t.Fatalf("first encrypt encrypted %d values, want 1 (only the marked key is a candidate)", n1)
	}
	n2, err := EncryptFile(path, key, salt, "", true)
	if err != nil {
		t.Fatalf("second encrypt: %v", err)
	}
	if n2 != 1 {
		t.Fatalf("second encrypt encrypted %d values, want 1", n2)
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range c.Profiles["anth"].Env {
		got, _, err := crypto.SaltFromValue(v)
		if err != nil {
			t.Fatalf("%s: SaltFromValue: %v", k, err)
		}
		if !bytes.Equal(got, salt) {
			t.Errorf("%s has salt %x, want %x (runs must share the caller salt)", k, got, salt)
		}
	}
}

func TestEncryptFileReusesFileKDFParams(t *testing.T) {
	// Recovery derives the key from any value's header, so a new value must
	// carry the params of the era its key actually came from, not what the
	// current build would mint.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	key := make([]byte, 32)
	salt := []byte("0123456789abcdef")
	custom := crypto.Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	enc, err := crypto.EncryptValue("existing", "K", key, salt, custom)
	if err != nil {
		t.Fatal(err)
	}
	cfg := "profiles:\n  p:\n    env:\n      TOKEN: \"" + enc + "\"\n      SECRET: new-secret\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := EncryptFile(path, key, salt, "", true)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if n != 1 {
		t.Fatalf("encrypted %d values, want 1", n)
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := crypto.SaltFromValue(c.Profiles["p"].Env["SECRET"])
	if err != nil {
		t.Fatalf("SaltFromValue: %v", err)
	}
	if params != custom {
		t.Fatalf("new value params = %+v, want the file's %+v", params, custom)
	}

	// A run with a different salt is refused: it would mix two keys and
	// strand the value already encrypted under the file's key.
	other := filepath.Join(dir, "other.yaml")
	if err := os.WriteFile(other, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EncryptFile(other, key, []byte("fedcba9876543210"), "", true); err == nil ||
		!strings.Contains(err.Error(), "different key") {
		t.Fatalf("encrypt with other salt: err = %v, want refusal", err)
	}
}

func TestEncryptDecryptFileForeignEncAnyProfile(t *testing.T) {
	// Foreign enc: values fail loudly even when the command targets another
	// profile: the file as a whole is unreadable by this build, and a scoped
	// success would leave the impression it was handled.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfg := "profiles:\n  a:\n    env:\n      TOKEN: enc:v2:YWJj\n  b:\n    env:\n      PLAIN: value\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	salt := []byte("0123456789abcdef")
	if _, err := EncryptFile(path, key, salt, "b", true); err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Fatalf("EncryptFile(b) must reject foreign enc: in profile a, got: %v", err)
	}
	if _, err := DecryptFile(path, key, "b"); err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Fatalf("DecryptFile(b) must reject foreign enc: in profile a, got: %v", err)
	}
}

func TestEncryptFileMalformedEncValueFails(t *testing.T) {
	// A truncated encrypted value must not ride the idempotence branch: encrypt
	// reports the parse error instead of a silent success that leaves the file
	// broken for the next resolve.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      TOKEN: \"enc:v4:\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	salt := []byte("0123456789abcdef")
	if _, err := EncryptFile(path, key, salt, "", true); err == nil || !strings.Contains(err.Error(), "malformed encrypted value header") {
		t.Fatalf("EncryptFile must reject a malformed encrypted value, got: %v", err)
	}
}

func TestFirstSaltAndSampleForeignEnc(t *testing.T) {
	// A v2-only config must surface the unsupported-value error, not "no key
	// found": the keygen advice would be a dead end.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      TOKEN: enc:v2:YWJj\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := FirstSaltAndSample(path); err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Fatalf("FirstSaltAndSample must reject foreign enc: values, got: %v", err)
	}
}

func TestFirstSaltAndSampleConflictingSalts(t *testing.T) {
	// Two eras in one file cannot share one passphrase-derived key; sampling
	// one at random would make recovery nondeterministic, so it is an error.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	key := make([]byte, 32)
	a, err := crypto.EncryptValue("a", "K", key, []byte("0123456789abcdef"), crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	b, err := crypto.EncryptValue("b", "K", key, []byte("fedcba9876543210"), crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	cfg := "profiles:\n  p:\n    env:\n      A: \"" + a + "\"\n      B: \"" + b + "\"\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := FirstSaltAndSample(path); err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("FirstSaltAndSample must reject conflicting salts, got: %v", err)
	}
}

// envMappingNode returns the env mapping node of one profile, the way a writer
// reaches it, so a test can assert on the entry count a rewrite left behind.
func envMappingNode(t *testing.T, path, profile string) *yaml.Node {
	t.Helper()
	root, err := loadOrInitRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	body := root.Content[0]
	pi := yamldoc.FindIndex(body, "profiles")
	if pi < 0 {
		t.Fatalf("no profiles mapping in %s", path)
	}
	pm := body.Content[pi]
	si := yamldoc.FindIndex(pm, profile)
	if si < 0 {
		t.Fatalf("profile %q missing from %s", profile, path)
	}
	prof := pm.Content[si]
	ei := yamldoc.FindIndex(prof, "env")
	if ei < 0 {
		t.Fatalf("profile %q has no env mapping", profile)
	}
	return prof.Content[ei]
}

func TestUpsertKeepsMarkOnPlainRewrite(t *testing.T) {
	// A writer told nothing about marks rewrites the marked entry it finds
	// instead of adding a plain sibling the decoder would reject as a duplicate.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  work:\n    env:\n      ~GH_TOKEN: enc:v4:x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "work", Profile{Env: map[string]string{"GH_TOKEN": "y"}}, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("reload after upsert: %v", err)
	}
	p := cfg.Profiles["work"]
	if len(p.Env) != 1 || p.Env["GH_TOKEN"] != "y" {
		t.Fatalf("env = %#v, want exactly {GH_TOKEN: y}", p.Env)
	}
	if !p.Marked["GH_TOKEN"] {
		t.Fatalf("mark dropped on rewrite: %#v", p.Marked)
	}
}

func TestUpsertNeverAppendsPlainSibling(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  work:\n    env:\n      ~GH_TOKEN: enc:v4:x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "work", Profile{Env: map[string]string{"GH_TOKEN": "y"}}, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if got := len(envMappingNode(t, path, "work").Content); got != 2 {
		t.Fatalf("env mapping has %d content nodes, want 2 (one key/value pair)", got)
	}
}

func TestUpsertCommentLandsOnMarkedEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      ~K: v\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "p",
		Profile{Env: map[string]string{"K": "v"}, Comments: map[string]string{"K": "from vault"}},
		false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("reload after upsert: %v", err)
	}
	p := cfg.Profiles["p"]
	if p.Comments["K"] != "from vault" {
		t.Fatalf("comment = %q, want it attached to the marked entry", p.Comments["K"])
	}
	if !p.Marked["K"] {
		t.Fatalf("mark lost while writing the comment: env=%#v marked=%#v", p.Env, p.Marked)
	}
}

func TestUpsertNilMarkedFallsBackToChainInFile(t *testing.T) {
	// The mark lives on an ancestor in the same file, so a writer told nothing
	// about marks must still write the override marked.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := "profiles:\n  base:\n    env:\n      ~K: v\n  work:\n    extends: base\n    env: {}\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "work", Profile{Env: map[string]string{"K": "y"}}, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("reload after upsert: %v", err)
	}
	work := cfg.Profiles["work"]
	if work.Env["K"] != "y" {
		t.Fatalf("work env = %#v, want K: y", work.Env)
	}
	if !work.Marked["K"] {
		t.Fatalf("inherited mark not written on the override: env=%#v marked=%#v", work.Env, work.Marked)
	}
	if base := cfg.Profiles["base"]; base.Env["K"] != "v" || !base.Marked["K"] {
		t.Fatalf("ancestor entry disturbed: env=%#v marked=%#v", base.Env, base.Marked)
	}
}

func TestUpsertAuthoritativeMarkedSetsMark(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    env:\n      K: v\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "p", Profile{Env: map[string]string{"K": "w"}, Marked: map[string]bool{"K": true}}, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("reload after upsert: %v", err)
	}
	p := cfg.Profiles["p"]
	if p.Env["K"] != "w" || !p.Marked["K"] {
		t.Fatalf("entry = env %#v marked %#v, want K: w marked", p.Env, p.Marked)
	}
}

func TestUpsertOwnPlainEntryClearsInheritedMark(t *testing.T) {
	// The nearest mention decides: the profile's own plain entry outranks the
	// ancestor's mark, so the rewrite stays plain even though the chain marks K.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := "profiles:\n  base:\n    env:\n      ~K: v\n  work:\n    extends: base\n    env:\n      K: old\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "work", Profile{Env: map[string]string{"K": "y"}}, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("reload after upsert: %v", err)
	}
	work := cfg.Profiles["work"]
	if work.Env["K"] != "y" || work.Marked != nil {
		t.Fatalf("entry = env %#v marked %#v, want a plain own entry", work.Env, work.Marked)
	}
}

func TestUpsertForcedExtendsClearedKeepsInheritedMark(t *testing.T) {
	// forceExtends with an empty p.Extends removes the ancestor that carried the
	// mark before the marks are resolved; the pre-write chain still knows it.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := "profiles:\n  base:\n    env:\n      ~K: v\n  work:\n    extends: base\n    env: {}\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "work", Profile{Env: map[string]string{"K": "y"}}, false, true); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("reload after upsert: %v", err)
	}
	work := cfg.Profiles["work"]
	if len(work.Extends) != 0 {
		t.Fatalf("extends = %v, want cleared", work.Extends)
	}
	if work.Env["K"] != "y" || !work.Marked["K"] {
		t.Fatalf("entry = env %#v marked %#v, want the inherited mark kept", work.Env, work.Marked)
	}
}

func TestUpsertProfileBoolSpelledEnvKey(t *testing.T) {
	// A hand-authored TRUE: env key decodes with a !!bool tag but a literal
	// string value, and envname.Valid accepts it: the write path must find the
	// existing entry instead of appending a duplicate mapping key.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := "profiles:\n  p:\n    env:\n      TRUE: old\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "p", Profile{Env: map[string]string{"TRUE": "new"}}, false, false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("reload after upsert: %v", err)
	}
	if got := cfg.Profiles["p"].Env["TRUE"]; got != "new" {
		t.Fatalf("TRUE = %q, want new (duplicate key or lost update)", got)
	}
}

// TestUpsertFoldsEnvKeyCaseOnWindows pins the writer to the loader's key
// semantics: on Windows a case variant is the same variable, so writing PATH
// over an entry spelled Path must rewrite it — one entry, the written value —
// instead of appending a second spelling the decoder rejects as a duplicate.
func TestUpsertFoldsEnvKeyCaseOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("env names are case-sensitive elsewhere")
	}
	write := func(t *testing.T, original string, p Profile) (cfg Config) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := UpsertProfile(path, "work", p, false, false); err != nil {
			t.Fatalf("upsert: %v", err)
		}
		if got := len(envMappingNode(t, path, "work").Content); got != 2 {
			t.Fatalf("env mapping has %d content nodes, want 2 (one key/value pair)", got)
		}
		cfg, err := LoadFile(path)
		if err != nil {
			t.Fatalf("reload after upsert: %v", err)
		}
		return cfg
	}

	t.Run("own entry", func(t *testing.T) {
		work := write(t, "profiles:\n  work:\n    env:\n      Path: old\n",
			Profile{Env: map[string]string{"PATH": "new"}}).Profiles["work"]
		if len(work.Env) != 1 || work.Env["PATH"] != "new" {
			t.Fatalf("env = %#v, want exactly {PATH: new}", work.Env)
		}
		if work.Marked != nil {
			t.Fatalf("a plain rewrite must not mark the key: %#v", work.Marked)
		}
	})

	t.Run("own marked entry", func(t *testing.T) {
		work := write(t, "profiles:\n  work:\n    env:\n      ~Path: old\n",
			Profile{Env: map[string]string{"PATH": "new"}}).Profiles["work"]
		if len(work.Env) != 1 || work.Env["PATH"] != "new" {
			t.Fatalf("env = %#v, want exactly {PATH: new}", work.Env)
		}
		if !work.Marked["PATH"] {
			t.Fatalf("mark dropped on a case-variant rewrite: %#v", work.Marked)
		}
	})

	t.Run("ancestor mark", func(t *testing.T) {
		// The mark lives on an ancestor in the same file and is spelled there
		// as Path: the resolver must still hand it to the PATH being written,
		// or the override silently declassifies the variable.
		cfg := write(t, "profiles:\n  base:\n    env:\n      ~Path: old\n  work:\n    extends: base\n    env: {}\n",
			Profile{Env: map[string]string{"PATH": "new"}})
		work := cfg.Profiles["work"]
		if len(work.Env) != 1 || work.Env["PATH"] != "new" || !work.Marked["PATH"] {
			t.Fatalf("work = env %#v marked %#v, want a marked PATH override", work.Env, work.Marked)
		}
		base := cfg.Profiles["base"]
		if len(base.Env) != 1 || base.Env["Path"] != "old" || !base.Marked["Path"] {
			t.Fatalf("ancestor disturbed: env %#v marked %#v", base.Env, base.Marked)
		}
	})
}

// TestUpsertLiftsTheOwnUnsetOfASetKey pins the write-side half of the rule
// that one copy may not both set and unset a key: setting a key drops it from
// the profile's own unset list, the rest of the list stays, and an emptied
// list goes away, so the file still loads.
func TestUpsertLiftsTheOwnUnsetOfASetKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("profiles:\n  p:\n    unset: [A, B]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, "p", Profile{Env: map[string]string{"A": "1"}}, false, false); err != nil {
		t.Fatal(err)
	}
	view, err := LoadStack("", false, path)
	if err != nil {
		t.Fatalf("the written file must load: %v", err)
	}
	got := flat(view).Profiles["p"]
	if got.Env["A"] != "1" || !slices.Equal([]string(got.Unset), []string{"B"}) {
		t.Fatalf("profile = env %v unset %v, want A=1 and unset [B]", got.Env, got.Unset)
	}

	if err := UpsertProfile(path, "p", Profile{Env: map[string]string{"B": "2"}}, false, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "unset") {
		t.Fatalf("an emptied unset list must go away:\n%s", data)
	}
}
