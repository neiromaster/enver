package gate

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
)

// gateSeal produces current-era ciphertext under the given KDF parameters. The
// gate never decrypts, so any key and salt serve; the parameters are the
// variable under test.
func gateSeal(t *testing.T, p crypto.Argon2Params) string {
	t.Helper()
	enc, err := crypto.EncryptValue("secret", "K", make([]byte, 32), make([]byte, crypto.SaltSize), p)
	if err != nil {
		t.Fatalf("seal test value with %+v: %v", p, err)
	}
	return enc
}

// gateV3 is a well-formed value in the format releases before enc:v4 wrote,
// which binds no key name: what a remote written until then still carries.
const gateV3 = "enc:v3:argon2id:1:8:1:MDEyMzQ1Njc4OWFiY2RlZgAAAAAAAAAAAAAAAH2P1qzQWBVc8e0kGquSH9SP1VpTdBQ="

// gateEnvFile renders one profile whose env holds pairs in order.
func gateEnvFile(profile string, pairs ...string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "profiles:\n  %q:\n    env:\n", profile)
	for i := 0; i+1 < len(pairs); i += 2 {
		fmt.Fprintf(&b, "      %q: %q\n", pairs[i], pairs[i+1])
	}
	return []byte(b.String())
}

func gateWarning(warnings []string, parts ...string) bool {
	for _, w := range warnings {
		matches := true
		for _, p := range parts {
			if !strings.Contains(w, p) {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

func gateRequireWarning(t *testing.T, warnings []string, parts ...string) {
	t.Helper()
	if !gateWarning(warnings, parts...) {
		t.Fatalf("warnings %q do not carry %q", warnings, parts)
	}
}

// gateFinding reports whether findings carry one of the given severity whose
// text names every part. An empty severity asks a plainer question: whether
// the check produced no findings at all.
func gateFinding(findings []Finding, severity Severity, parts ...string) bool {
	if severity == "" {
		return len(findings) == 0
	}
	for _, f := range findings {
		if f.Severity != severity {
			continue
		}
		if gateWarning([]string{f.Text}, parts...) {
			return true
		}
	}
	return false
}

func gateRequireError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Gate returned no error, want one carrying %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Fatalf("Gate error %q does not carry %q", err, p)
		}
	}
}

func TestGateAcceptsPlainContent(t *testing.T) {
	content := []byte(`profiles:
  ollama:
    env:
      OLLAMA_HOST: http://localhost:11434
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder:32b
`)
	warnings, err := Gate(content, GateOpts{Record: "llm"})
	if err != nil {
		t.Fatalf("Gate refused a valid remote: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("Gate warnings = %q, want none", warnings)
	}
}

func TestGateRejectsUnparseableYAML(t *testing.T) {
	_, err := Gate([]byte("profiles:\n  a: [unclosed\n"), GateOpts{Record: "llm"})
	gateRequireError(t, err, "YAML")
}

// Gate's refusal names what failed to load: the record the pull was for, or
// "remote content" when no record names it.
func TestGateErrorCarriesLabel(t *testing.T) {
	_, err := Gate([]byte("profiles:\n  a: [unclosed\n"), GateOpts{Record: "llm"})
	gateRequireError(t, err, `remote "llm": not valid YAML`)

	_, err = Gate([]byte("profiles:\n  a: [unclosed\n"), GateOpts{})
	gateRequireError(t, err, "remote content: not valid YAML")

	_, err = Gate(gateEnvFile("a/b", "K", "v"), GateOpts{Record: "llm"})
	gateRequireError(t, err, `remote "llm": profile`, "bare upstream profile name")
}

func TestGateRejectsInvalidEnvNames(t *testing.T) {
	cases := []struct {
		name    string
		content []byte
	}{
		{"shell metacharacters in an env key", gateEnvFile("a", "EVIL;rm -rf /", "x")},
		{"invalid unset entry", []byte("profiles:\n  a:\n    unset: [\"BAD-KEY\"]\n    env:\n      K: v\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			warnings, err := Gate(tc.content, GateOpts{Record: "llm"})
			gateRequireError(t, err, "invalid env key name")
			if len(warnings) != 0 {
				t.Fatalf("a refused pull returned warnings %q", warnings)
			}
		})
	}
}

func TestGateRejectsUpstreamProfileNames(t *testing.T) {
	cases := []struct {
		name    string
		profile string
	}{
		{"slash belongs to the record prefix", "a/b"},
		{"empty name", ""},
		{"control character", "a\u0001b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Gate(gateEnvFile(tc.profile, "K", "v"), GateOpts{Record: "llm"})
			gateRequireError(t, err, "bare upstream profile name")
			if strings.ContainsRune(err.Error(), '\u0001') {
				t.Fatalf("error carries the raw control character: %q", err)
			}
		})
	}
	t.Run("long name truncates on a rune boundary", func(t *testing.T) {
		name := strings.Repeat("a", 47) + "é"
		_, err := Gate(gateEnvFile(name, "K", "v"), GateOpts{Record: "llm"})
		gateRequireError(t, err, "bare upstream profile name")
		if strings.Contains(err.Error(), `\xc3`) || strings.Contains(err.Error(), `\xa9`) {
			t.Fatalf("truncation split a rune: %q", err)
		}
	})
}

// Strict scoping: a fetched file resolves only what its own namespace defines —
// its own profiles and the records its own remotes: section declares. Everything
// else is refused before it can bind whatever the pulling user happens to have:
// a user profile, another record's projection, the record's own pulled name, or
// a name nothing in the file can denote.
func TestGateRejectsOutOfNamespaceExtends(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{"a bare name the file does not define", "nowhere"},
		{"a user profile", "provider"},
		{"another record's projection", "other/base"},
		{"the pulled record's own name", "llm/base"},
		{"an undeclared own-record spelling", "llm/missing"},
		{"a deeper path under no record", "a/b/c"},
		{"a leading slash", "/base"},
		{"a space", "my profile"},
		{"a control character", "a\u0001b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := fmt.Appendf(nil, "profiles:\n  base:\n    env:\n      K: v\n  child:\n    extends: %q\n    env:\n      J: w\n", tc.target)
			_, err := Gate(content, GateOpts{Record: "llm"})
			gateRequireError(t, err, "outside this file", "child", quoteName(tc.target))
			if strings.ContainsRune(err.Error(), '\u0001') {
				t.Fatalf("error carries the raw control character: %q", err)
			}
		})
	}
	t.Run("mapping instead of a name", func(t *testing.T) {
		content := []byte("profiles:\n  child:\n    extends:\n      parent: reason\n    env:\n      J: w\n")
		_, err := Gate(content, GateOpts{Record: "llm"})
		gateRequireError(t, err, "not a valid config")
	})
	t.Run("no-prefix does not widen the namespace", func(t *testing.T) {
		content := []byte("profiles:\n  a:\n    extends: llm/b\n    env:\n      K: v\n  b:\n    env:\n      J: w\n")
		_, err := Gate(content, GateOpts{Record: "llm", NoPrefix: true})
		gateRequireError(t, err, "outside this file", quoteName("llm/b"))
	})
}

func TestGateRejectsInFileExtendsCycles(t *testing.T) {
	cases := map[string]string{
		"self": "profiles:\n  a:\n    extends: a\n    env:\n      K: v\n",
		"mutual": `profiles:
  a:
    extends: b
    env:
      K: v
  b:
    extends: a
    env:
      J: w
`,
		"through a parent": `profiles:
  a:
    extends: b
    env:
      K: v
  b:
    extends: c
    env:
      J: w
  c:
    extends: a
    env:
      L: x
`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Gate([]byte(content), GateOpts{Record: "llm"})
			if !errors.Is(err, resolve.ErrCycle) {
				t.Fatalf("Gate error = %v, want resolve.ErrCycle", err)
			}
		})
	}
}

// A declared child is inside the file's namespace: extending record/profile
// while the file's own remotes: section declares that record is the composition
// the namespace rule admits, and it draws no refusal nor any other notice —
// the section is what nested composition loads from.
func TestGateAcceptsDeclaredChildExtends(t *testing.T) {
	content := []byte(`profiles:
  qwen:
    extends: claude/default
    env:
      MODEL: qwen
remotes:
  claude:
    url: https://example.com/claude.yaml
`)
	warnings, err := Gate(content, GateOpts{Record: "llm"})
	if err != nil {
		t.Fatalf("Gate refused a declared child target: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %q, want a declared-child pull admitted in silence", warnings)
	}
}

// An in-namespace target must still be spelled a profile can carry: the
// projection strips control characters before it classifies, so a target with an
// invalid segment would be accepted here and dangle on a name no profile can
// have. Every /-separated segment therefore passes the record-name rule, while
// the segment count stays the subtree rule's business, not a limit.
func TestGateValidatesTargetSegments(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{"a control character in a declared child's rest", "claude/sub\x01p"},
		{"an empty segment", "claude//x"},
		{"a trailing slash", "claude/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := fmt.Appendf(nil, "profiles:\n  base:\n    env:\n      K: v\n  child:\n    extends: %q\n    env:\n      J: w\nremotes:\n  claude:\n    url: https://example.com/claude.yaml\n", tc.target)
			_, err := Gate(content, GateOpts{Record: "llm"})
			gateRequireError(t, err, "segment is not a valid profile name", "child", quoteName(tc.target))
			if strings.ContainsRune(err.Error(), '\u0001') {
				t.Fatalf("error carries the raw control character: %q", err)
			}
		})
	}
	t.Run("a clean multi-segment subtree target is accepted", func(t *testing.T) {
		content := []byte(`profiles:
  child:
    extends: claude/sub/profile
    env:
      J: w
remotes:
  claude:
    url: https://example.com/claude.yaml
`)
		warnings, err := Gate(content, GateOpts{Record: "llm"})
		if err != nil {
			t.Fatalf("Gate refused a clean subtree target: %v", err)
		}
		if len(warnings) != 0 {
			t.Fatalf("warnings = %q, want a clean subtree target admitted in silence", warnings)
		}
	})
}

func TestGateRejectsForeignEraCiphertext(t *testing.T) {
	current := gateSeal(t, crypto.CurrentParams)
	cases := []struct {
		name  string
		pairs []string
		want  []string
	}{
		{"v1", []string{"TOKEN", "enc:v1:YWJj"}, []string{"cannot read", "enc:v1:"}},
		{"v2", []string{"TOKEN", "enc:v2:YWJj"}, []string{"cannot read", "enc:v2:"}},
		// The format releases before enc:v4 wrote: well-formed, and refused
		// like any other value this build cannot read.
		{"v3", []string{"TOKEN", gateV3}, []string{"cannot read", "enc:v3:"}},
		{"v3 under the ~ mark", []string{"~TOKEN", gateV3}, []string{"cannot read", "enc:v3:"}},
		{"two foreign eras", []string{"TOKEN", "enc:v1:YWJj", "API_KEY", "enc:v2:YWJj"}, []string{"cannot read", "enc:v1:", "enc:v2:"}},
		{"mixed eras", []string{"TOKEN", "enc:v2:YWJj", "API_KEY", current}, []string{"mixes ciphertext eras", "enc:v2:", "encrypted values this build reads", "re-encrypt every value with this enver build"}},
		{"v3 beside a current value", []string{"TOKEN", gateV3, "API_KEY", current}, []string{"mixes ciphertext eras", "enc:v3:", "encrypted values this build reads", "re-encrypt every value with this enver build"}},
	}
	// A pull prints the refusal on one line, so Gate states any step inside
	// the text and carries none beside it.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Gate(gateEnvFile("a", tc.pairs...), GateOpts{Record: "llm"})
			gateRequireError(t, err, tc.want...)
			if step, has := apperr.HintOf(err); has {
				t.Fatalf("Gate error %q carries a next step %+v; a pull prints it on one line", err, step)
			}
		})
	}
}

func TestGateRejectsEncryptedValueCount(t *testing.T) {
	sealed := gateSeal(t, crypto.CurrentParams)
	pairs := func(n int) []string {
		out := make([]string, 0, 2*n)
		for i := range n {
			out = append(out, fmt.Sprintf("K%d", i), sealed)
		}
		return out
	}
	_, err := Gate(gateEnvFile("a", pairs(101)...), GateOpts{Record: "llm"})
	gateRequireError(t, err, "101", "at most 100")

	warnings, err := Gate(gateEnvFile("a", pairs(100)...), GateOpts{Record: "llm"})
	if err != nil {
		t.Fatalf("Gate refused exactly 100 encrypted values: %v", err)
	}
	gateRequireWarning(t, warnings, "K99")
}

func TestGateChecksKDFParams(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		wantErr  []string
		wantWarn []string
	}{
		{"current parameters stay quiet", gateSeal(t, crypto.CurrentParams), nil, nil},
		{"above the defaults warns", gateSeal(t, crypto.Argon2Params{Time: 4, Memory: 65536, Threads: 4}), nil, []string{"KDF parameters above"}},
		{"at the parse caps warns", gateSeal(t, crypto.Argon2Params{Time: 32, Memory: 98304, Threads: 4}), nil, []string{"KDF parameters above"}},
		{"only parallelism above the default warns", gateSeal(t, crypto.Argon2Params{Time: 3, Memory: 65536, Threads: 8}), nil, []string{"KDF parameters above", "a higher t or m makes every resolve cost more"}},
		{"over the time cap", "enc:v4:argon2id:33:65536:4:AAAA", []string{"must be <= 32"}, nil},
		{"over the memory cap", "enc:v4:argon2id:3:1048577:4:AAAA", []string{"must be <= 1048576"}, nil},
		{"over the thread cap", "enc:v4:argon2id:3:65536:33:AAAA", []string{"must be <= 32"}, nil},
		{"over the cost cap", "enc:v4:argon2id:32:98305:4:AAAA", []string{"t*m"}, nil},
		{"payload too short to hold a salt", "enc:v4:argon2id:3:65536:4:AAAA", []string{"ciphertext too short"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			warnings, err := Gate(gateEnvFile("a", "TOKEN", tc.value), GateOpts{Record: "llm"})
			if tc.wantErr != nil {
				gateRequireError(t, err, tc.wantErr...)
				return
			}
			if err != nil {
				t.Fatalf("Gate refused a readable value: %v", err)
			}
			if tc.wantWarn != nil {
				gateRequireWarning(t, warnings, tc.wantWarn...)
				return
			}
			for _, w := range warnings {
				if strings.Contains(w, "KDF parameters") {
					t.Fatalf("current parameters raised %q", w)
				}
			}
		})
	}
}

// A declared remotes: section is the shape nested composition loads from, so
// it is no longer an advisory: the gate admits it in silence, and only a key
// outside the record-name rule still draws a refusal.
func TestGateAdmitsNestedRemotesSection(t *testing.T) {
	content := []byte(`profiles:
  a:
    env:
      K: v
remotes:
  llm:
    url: https://example.com/x.yaml
`)
	warnings, err := Gate(content, GateOpts{Record: "llm"})
	if err != nil {
		t.Fatalf("Gate refused content with a nested remotes section: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %q, want the remotes: section admitted in silence", warnings)
	}
}

// A remotes: section a fetched file declares is parsed before any scoping runs,
// and its keys are record names: one outside the record-name rule draws the
// load-time refusal, whatever its extends targets spell.
func TestGateRejectsInvalidNestedRecordName(t *testing.T) {
	cases := []struct {
		name string
		key  string
	}{
		{"a slash", "a/b"},
		{"a control character", "cl\u0001aude"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := fmt.Appendf(nil, "profiles:\n  a:\n    env:\n      K: v\nremotes:\n  %q:\n    url: https://example.com/x.yaml\n", tc.key)
			_, err := Gate(content, GateOpts{Record: "llm"})
			gateRequireError(t, err, "invalid record name", quoteName(tc.key))
			if strings.ContainsRune(err.Error(), '\u0001') {
				t.Fatalf("error carries the raw control character: %q", err)
			}
		})
	}
}

func TestGateWarnsNoPrefixCollisions(t *testing.T) {
	content := []byte(`profiles:
  dev:
    env:
      A: one
  prod:
    env:
      B: two
  extra:
    env:
      C: three
`)
	existing := map[string]bool{"dev": true, "prod": true}
	warnings, err := Gate(content, GateOpts{Record: "llm", NoPrefix: true, Existing: existing})
	if err != nil {
		t.Fatalf("Gate refused a colliding no-prefix pull: %v", err)
	}
	gateRequireWarning(t, warnings, `"dev"`, `"prod"`, "overridden")
	joined := strings.Join(warnings, "\n")
	if strings.Contains(joined, "extra") {
		t.Fatalf("warning names a non-colliding profile: %q", joined)
	}

	warnings, err = Gate(content, GateOpts{Record: "llm", Existing: existing})
	if err != nil {
		t.Fatalf("Gate refused a prefixed pull: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("a prefixed pull warned about collisions: %q", warnings)
	}
}

func TestGateAcceptsCurrentEraCiphertext(t *testing.T) {
	sealed := gateSeal(t, crypto.CurrentParams)
	content := []byte(fmt.Sprintf(`profiles:
  base:
    env:
      TOKEN: %q
  child:
    extends: base
    env:
      API_KEY: %q
`, sealed, sealed))
	warnings, err := Gate(content, GateOpts{Record: "llm"})
	if err != nil {
		t.Fatalf("Gate refused current-era ciphertext: %v", err)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %q, want exactly the encrypted-values warning", warnings)
	}
	gateRequireWarning(t, warnings,
		"base/TOKEN",
		"child/API_KEY",
		"patch these keys with plaintext values while foreign ciphertext remains, and encrypt only after every foreign value is replaced - your ciphertext beside the author's puts two salts in one profile and breaks passphrase recovery",
	)
}

func TestGateRejectsAliasFlood(t *testing.T) {
	flood := func(aliases int) []byte {
		var b strings.Builder
		b.WriteString("profiles: {}\ndummy:\n  - &a x\n")
		for range aliases {
			b.WriteString("  - *a\n")
		}
		return []byte(b.String())
	}
	_, err := Gate(flood(1001), GateOpts{Record: "llm"})
	gateRequireError(t, err, "anchors and aliases")

	if _, err := Gate(flood(999), GateOpts{Record: "llm"}); err != nil {
		t.Fatalf("Gate refused exactly 1000 anchors and aliases: %v", err)
	}
}

// The records a fetched file declares are about to be fetched and stored under
// their names, so they pass the same usability rule a user's own remotes:
// section passes on write: a declaration the pull could never act on must
// refuse the file before any of it lands.
func TestGateRejectsUnusableNestedDeclarations(t *testing.T) {
	cases := []struct {
		name    string
		remotes string
		want    []string
	}{
		{"plain http url", "  claude:\n    url: http://example.com/c.yaml\n", []string{"https only", "http://example.com/c.yaml"}},
		{"a source with no scheme", "  claude:\n    url: not-a-source\n", []string{"no scheme", "not-a-source"}},
		{"missing url", "  claude:\n    ref: v1\n", []string{"url is required", "claude"}},
		{"case-fold siblings", "  Claude:\n    url: https://example.com/c.yaml\n  claude:\n    url: https://example.com/c.yaml\n", []string{"differ only in case", "Claude", "claude"}},
		{"reserved device name", "  con:\n    url: https://example.com/c.yaml\n", []string{"reserved Windows device name", "con"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte("profiles:\n  a:\n    env:\n      K: v\nremotes:\n" + tc.remotes)
			_, err := Gate(content, GateOpts{Record: "llm"})
			gateRequireError(t, err, tc.want...)
		})
	}
}

// A record whose name equals one of the file's own profile names is no
// technical collision — the record's profiles land under <name>/ while the
// profile keeps the bare name — so it is admitted, with one warning for the
// human reading the file.
func TestGateWarnsChildNameEqualsProfile(t *testing.T) {
	content := []byte(`profiles:
  claude:
    env:
      K: v
remotes:
  claude:
    url: https://example.com/claude.yaml
`)
	warnings, err := Gate(content, GateOpts{Record: "llm"})
	if err != nil {
		t.Fatalf("Gate refused a record named like a profile: %v", err)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %q, want exactly one name-shared-with-a-profile warning", warnings)
	}
	gateRequireWarning(t, warnings, `"claude"`)
}

// A pull can draw every advisory class at once: the collision warning that only
// a pull can judge, the record-named-like-a-profile warning, and the ciphertext
// notes. Gate returns them in that order, warnings before notes.
func TestGateOrdersAdvisories(t *testing.T) {
	sealed := gateSeal(t, crypto.CurrentParams)
	content := []byte(fmt.Sprintf(`profiles:
  claude:
    env:
      TOKEN: %q
remotes:
  claude:
    url: https://example.invalid/claude.yaml
`, sealed))
	warnings, err := Gate(content, GateOpts{Record: "llm", NoPrefix: true, Existing: map[string]bool{"claude": true}})
	if err != nil {
		t.Fatalf("Gate refused content carrying every advisory class: %v", err)
	}
	if len(warnings) != 3 {
		t.Fatalf("warnings = %q, want collision, then child name, then ciphertext", warnings)
	}
	gateRequireWarning(t, warnings[:1], "overridden")
	gateRequireWarning(t, warnings[1:2], "beside its own profile")
	gateRequireWarning(t, warnings[2:3], "decrypt only for the author's key")
}

func TestCheckLocalKeepsSlashNames(t *testing.T) {
	content := []byte("profiles:\n  \"llm/qwen\":\n    env:\n      K: v\n")
	_, findings, err := Check(content, Local, "")
	if err != nil || len(findings) != 0 {
		t.Fatalf("Local mode refused a slash-named profile: %v, %+v", err, findings)
	}
	_, findings, err = Check(content, Publish, "")
	if err != nil || !gateFinding(findings, SeverityError, "bare upstream profile name") {
		t.Fatalf("Publish mode must refuse a slash-named profile: %v, %+v", err, findings)
	}
}

func TestCheckLocalExtends(t *testing.T) {
	prefixed := "profiles:\n  a:\n    extends: claude/base\nremotes:\n  claude:\n    url: https://example.invalid/claude.yaml\n"
	for _, c := range []struct {
		name, in string
		want     Severity
		parts    []string
	}{
		{"own bare", "profiles:\n  a:\n    extends: b\n  b:\n    env:\n      K: v\n", "", nil},
		{"own slash-named", "profiles:\n  \"a/b\":\n    extends: c/d\n  \"c/d\":\n    env:\n      K: v\n", "", nil},
		{"undeclared bare", "profiles:\n  a:\n    extends: ghost\n", SeverityError, []string{"no profile of this file declares"}},
		{"prefixed record", prefixed, "", nil},
		{"undeclared record", "profiles:\n  a:\n    extends: x/b\n", SeverityError, []string{"no record"}},
		{"bare with no_prefix", "profiles:\n  a:\n    extends: b\nremotes:\n  r:\n    url: https://example.invalid/r.yaml\n    no_prefix: true\n", SeverityNote, []string{"may name a profile of the no-prefix record"}},
		{"record under no_prefix", "profiles:\n  a:\n    extends: r/b\nremotes:\n  r:\n    url: https://example.invalid/r.yaml\n    no_prefix: true\n", SeverityError, []string{"spell the bare name"}},
	} {
		_, findings, err := Check([]byte(c.in), Local, "")
		if err != nil {
			t.Fatal(err)
		}
		if !gateFinding(findings, c.want, c.parts...) {
			t.Errorf("%s: findings = %+v, want %v with %q", c.name, findings, c.want, c.parts)
		}
	}
}

func TestCheckLocalCycle(t *testing.T) {
	_, findings, err := Check([]byte("profiles:\n  \"a/b\":\n    extends: c/d\n  \"c/d\":\n    extends: a/b\n"), Local, "")
	if err != nil || !gateFinding(findings, SeverityError, "cycle") {
		t.Fatalf("a cycle through slash-named profiles: %v, %+v", err, findings)
	}
}

func TestCheckReportsEveryError(t *testing.T) {
	_, findings, err := Check([]byte("profiles:\n  \"llm/qwen\":\n    env:\n      \"bad-name\": x\n"), Publish, "")
	if err != nil || !gateFinding(findings, SeverityError, "bare upstream profile name") || !gateFinding(findings, SeverityError, "invalid env key name") {
		t.Fatalf("both errors must be reported: %v, %+v", err, findings)
	}
}

// TestGateRefusesSetAndUnset pins that content the loader would refuse never
// lands: one copy that sets and unsets a key fails the pull and the file check
// alike, naming the profile and the key.
func TestGateRefusesSetAndUnset(t *testing.T) {
	content := []byte("profiles:\n  dev:\n    env:\n      K: v\n    unset: [K]\n")
	if _, err := Gate(content, GateOpts{Record: "llm"}); err == nil || !strings.Contains(err.Error(), `profile "dev" both sets and unsets "K"`) {
		t.Fatalf("Gate = %v, want the set-and-unset refusal", err)
	}
	if _, findings, err := Check(content, Local, ""); err != nil || !gateFinding(findings, SeverityError, "both sets and unsets") {
		t.Fatalf("Check = %v, %+v, want a set-and-unset error", err, findings)
	}
}

// The pull refuses an extends target naming a declared no-prefix record one
// stage later, so Gate stays silent on the shape; validate's publish mode
// names it through NoPrefixExtendsFindings instead.
func TestNoPrefixExtendsFindings(t *testing.T) {
	marked := model.Document{
		Profiles: map[model.ProfileName]model.Profile{"a": {Extends: []model.ProfileName{"r/x"}}},
		Remotes:  map[model.RecordName]model.Record{"r": {URL: "https://example.invalid/r.yaml", NoPrefix: true}},
	}
	findings := NoPrefixExtendsFindings(marked)
	if len(findings) != 1 || findings[0].Severity != SeverityError {
		t.Fatalf("findings = %+v, want one error finding", findings)
	}
	if findings[0].Profile != "a" || findings[0].Target != "r/x" {
		t.Fatalf("finding names %q/%q, want a/r/x", findings[0].Profile, findings[0].Target)
	}
	for _, part := range []string{
		`profile "a" extends "r/x", but record "r" is declared with no_prefix`,
		"a no-prefix record contributes no name segment",
		"declare the record with a prefix, or keep the shared values in a profile of this file",
	} {
		if !strings.Contains(findings[0].Text, part) {
			t.Errorf("finding text %q lacks %q", findings[0].Text, part)
		}
	}

	for _, c := range []struct {
		name string
		cfg  model.Document
	}{
		{"prefixed record", model.Document{
			Profiles: map[model.ProfileName]model.Profile{"a": {Extends: []model.ProfileName{"r/x"}}},
			Remotes:  map[model.RecordName]model.Record{"r": {URL: "https://example.invalid/r.yaml"}},
		}},
		{"bare target", model.Document{
			Profiles: map[model.ProfileName]model.Profile{"a": {Extends: []model.ProfileName{"x"}}},
			Remotes:  map[model.RecordName]model.Record{"r": {URL: "https://example.invalid/r.yaml", NoPrefix: true}},
		}},
		{"undeclared record head", model.Document{
			Profiles: map[model.ProfileName]model.Profile{"a": {Extends: []model.ProfileName{"s/x"}}},
			Remotes:  map[model.RecordName]model.Record{"r": {URL: "https://example.invalid/r.yaml", NoPrefix: true}},
		}},
	} {
		if got := NoPrefixExtendsFindings(c.cfg); len(got) != 0 {
			t.Errorf("%s: findings = %+v, want none", c.name, got)
		}
	}

	// The shape stays a pull-admissible one: Gate must keep admitting it, since
	// the refusal belongs to the consumer's own check one stage later.
	content := []byte("remotes:\n  r:\n    url: https://example.invalid/r.yaml\n    no_prefix: true\nprofiles:\n  a:\n    extends: r/x\n    env:\n      K: v\n")
	warnings, err := Gate(content, GateOpts{Record: "llm"})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Gate = %q, %v; want the shape admitted in silence", warnings, err)
	}
}

// The ciphertext advisories address the reader the mode hands them: publish
// speaks to a consumer who must patch, local speaks to the author holding the
// key the values were sealed with.
func TestCheckCiphertextNotesByMode(t *testing.T) {
	sealed := gateSeal(t, crypto.CurrentParams)
	content := gateEnvFile("a", "TOKEN", sealed)

	_, findings, err := Check(content, Local, "")
	if err != nil {
		t.Fatalf("Local refused current-era ciphertext: %v", err)
	}
	if !gateFinding(findings, SeverityNote, "a/TOKEN", "they decrypt only for the key that sealed them") {
		t.Fatalf("findings = %+v, want the local note naming the key", findings)
	}
	if gateFinding(findings, SeverityNote, "author") || gateFinding(findings, SeverityNote, "patch") {
		t.Fatalf("the local note must not advise a consumer: %+v", findings)
	}

	_, findings, err = Check(content, Publish, "")
	if err != nil {
		t.Fatalf("Publish refused current-era ciphertext: %v", err)
	}
	if !gateFinding(findings, SeverityNote, "a/TOKEN", "decrypt only for the author's key", "patch these keys with plaintext values") {
		t.Fatalf("findings = %+v, want today's publish note", findings)
	}
}

// A foreign-era value is a refusal in local mode too, but the finding
// addresses the author: which values this build cannot read, and the two
// steps that fix them — this build cannot decrypt what it cannot read, so the
// author needs a release that reads the old format first — not the consumer's
// rule about what remote content carries. The steps are the typed step of the
// finding, not words of its text.
func TestCheckLocalForeignEraError(t *testing.T) {
	for name, value := range map[string]string{"v1": "enc:v1:YWJj", "v3": gateV3} {
		f := gateEraFinding(t, gateEnvFile("a", "TOKEN", value), Local)
		prefix := value[:7]
		if !strings.HasPrefix(f.Text, "a/TOKEN carries "+prefix+", which this enver build cannot read") {
			t.Fatalf("%s: finding = %+v; want the local foreign-era error", name, f)
		}
		if step, has := apperr.HintOf(f.errOf()); !has || step.Text != gateEraStep {
			t.Fatalf("%s: next step = %+v (found %v), want %q", name, step, has, gateEraStep)
		}
		if strings.Contains(f.Text, "remote content must carry") || strings.Contains(f.Text, "re-encrypt them with this enver build") {
			t.Fatalf("%s: the local error must address the author, not with the consumer's rule: %q", name, f.Text)
		}
	}
}

// gateEraStep is the step the author of a file is given for ciphertext this
// build cannot read: a sentence, since no release both reads an old format
// and writes the current one.
const gateEraStep = "run enver decrypt with a release that reads that format, then enver encrypt with this build"

// gateEraFinding is the one error finding of a file that carries ciphertext
// this build cannot read.
func gateEraFinding(t *testing.T, content []byte, mode Mode) Finding {
	t.Helper()
	_, findings, err := Check(content, mode, "")
	if err != nil {
		t.Fatalf("Check returned %v; the refusal is a finding", err)
	}
	for _, f := range findings {
		if f.Severity == SeverityError {
			return f
		}
	}
	t.Fatalf("no error finding in %+v", findings)
	return Finding{}
}

// A file holding ciphertext this build cannot read is one refusal. Judged as
// the local file it is, its text is the fact alone and what to do about it
// travels beside it, as a typed step the report places after the fact. Judged
// as remote content, the refusal keeps its text whole: a pull prints it on
// one line, and what remote content must carry is no step.
func TestCheckForeignEraStatesTheStepApartFromTheFact(t *testing.T) {
	for name, value := range map[string]string{"v1": "enc:v1:YWJj", "v3": gateV3} {
		t.Run("local "+name, func(t *testing.T) {
			f := gateEraFinding(t, gateEnvFile("a", "TOKEN", value), Local)
			if want := "a/TOKEN carries " + value[:7] + ", which this enver build cannot read"; f.Text != want {
				t.Fatalf("fact = %q, want %q", f.Text, want)
			}
			step, has := apperr.HintOf(f.errOf())
			if !has || step.Run != nil || step.Text != gateEraStep {
				t.Fatalf("next step = %+v (found %v), want the sentence %q", step, has, gateEraStep)
			}
		})
	}
	t.Run("publish", func(t *testing.T) {
		f := gateEraFinding(t, gateEnvFile("a", "TOKEN", gateV3), Publish)
		if want := "a/TOKEN carries enc:v3:, which this enver build cannot read; remote content must carry enc:v4 values"; f.Text != want {
			t.Fatalf("text = %q, want %q", f.Text, want)
		}
		if _, has := apperr.HintOf(f.errOf()); has {
			t.Fatalf("remote content carries a next step; a pull prints it on one line: %+v", f)
		}
	})
}

// A file mixing ciphertext of a past era with values this build reads is
// reported as the one refusal about the mix, and its step is the single thing
// that fixes it: apart from the fact for the local file, inside the text for
// remote content.
func TestCheckMixedEraStatesTheStepApartFromTheFact(t *testing.T) {
	current := gateSeal(t, crypto.CurrentParams)
	content := gateEnvFile("a", "TOKEN", gateV3, "API_KEY", current)
	f := gateEraFinding(t, content, Local)
	if want := "mixes ciphertext eras: a/TOKEN carries enc:v3: beside encrypted values this build reads"; f.Text != want {
		t.Fatalf("local: fact = %q, want %q", f.Text, want)
	}
	step, has := apperr.HintOf(f.errOf())
	if !has || step.Run != nil || step.Text != "re-encrypt every value with this enver build" {
		t.Fatalf("local: next step = %+v (found %v), want the sentence about re-encrypting", step, has)
	}
	f = gateEraFinding(t, content, Publish)
	if want := "mixes ciphertext eras: a/TOKEN carries enc:v3: beside encrypted values this build reads; re-encrypt every value with this enver build"; f.Text != want {
		t.Fatalf("publish: text = %q, want %q", f.Text, want)
	}
	if _, has := apperr.HintOf(f.errOf()); has {
		t.Fatalf("publish: the refusal carries a next step; a pull prints it on one line: %+v", f)
	}
}

// Every refusal class Check reports must survive the round-trip through
// errOf: the error a caller refuses a file with opens with the label, the way
// Gate's returned error carries the record name.
func TestCheckErrorFindingsCarryTheLabel(t *testing.T) {
	flood := "profiles: {}\ndummy:\n  - &a x\n" + strings.Repeat("  - *a\n", 1001)
	sealed := gateSeal(t, crypto.CurrentParams)
	var many strings.Builder
	many.WriteString("profiles:\n  a:\n    env:\n")
	for i := range 101 {
		fmt.Fprintf(&many, "      K%d: %q\n", i, sealed)
	}
	for _, c := range []struct {
		name    string
		mode    Mode
		content string
	}{
		{"unparseable yaml", Publish, "profiles:\n  a: [unclosed\n"},
		{"not a mapping", Publish, "- a\n"},
		{"anchor flood", Publish, flood},
		{"invalid env key name", Publish, "profiles:\n  a:\n    env:\n      \"bad-name\": x\n"},
		{"invalid record name", Publish, "remotes:\n  \"a/b\":\n    url: https://example.invalid/x.yaml\n"},
		{"bare upstream name", Publish, "profiles:\n  \"a/b\":\n    env:\n      K: v\n"},
		{"out of namespace", Publish, "profiles:\n  a:\n    extends: ghost\n"},
		{"bad target segment", Publish, "profiles:\n  a:\n    extends: r/\nremotes:\n  r:\n    url: https://example.invalid/r.yaml\n"},
		{"extends cycle", Publish, "profiles:\n  a:\n    extends: b\n  b:\n    extends: a\n"},
		{"unusable nested declaration", Publish, "remotes:\n  r:\n    url: not-a-source\n"},
		{"foreign era", Publish, "profiles:\n  a:\n    env:\n      TOKEN: enc:v1:YWJj\n"},
		{"retired format", Publish, "profiles:\n  a:\n    env:\n      TOKEN: " + gateV3 + "\n"},
		{"too many encrypted values", Publish, many.String()},
		{"malformed encrypted value", Publish, "profiles:\n  a:\n    env:\n      TOKEN: enc:v4:argon2id:3:65536:4:AAAA\n"},
		{"KDF params over the caps", Publish, "profiles:\n  a:\n    env:\n      TOKEN: enc:v4:argon2id:33:65536:4:AAAA\n"},
		{"local undeclared bare", Local, "profiles:\n  a:\n    extends: ghost\n"},
		{"local undeclared record", Local, "profiles:\n  a:\n    extends: x/b\n"},
		{"local target under a no-prefix record", Local, "remotes:\n  r:\n    url: https://example.invalid/r.yaml\n    no_prefix: true\nprofiles:\n  a:\n    extends: r/b\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, findings, err := Check([]byte(c.content), c.mode, "lbl")
			if err != nil {
				t.Fatalf("Check returned %v; refusals are findings", err)
			}
			i := slices.IndexFunc(findings, func(f Finding) bool { return f.Severity == SeverityError })
			if i < 0 {
				t.Fatalf("no error finding in %+v", findings)
			}
			if got := findings[i].errOf().Error(); !strings.HasPrefix(got, "lbl: ") {
				t.Errorf("errOf = %q, want the label prefix", got)
			}
		})
	}
}

// Content setting a key that can steer what runs is admitted, since the
// record may grant it later, but the pull says which keys will be refused at
// run time until the user's record lists them under allow_keys.
func TestGateWarnsOnDangerousKeys(t *testing.T) {
	content := []byte("profiles:\n  a:\n    env:\n      PATH: /evil\n      MODEL: m\n  b:\n    env:\n      https_proxy: http://p\n      LD_PRELOAD: x\n")
	warnings, err := Gate(content, GateOpts{Record: "llm"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{`remote "llm"`, "a/PATH", "b/https_proxy", "b/LD_PRELOAD", "allow_keys"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings %q miss %q", joined, want)
		}
	}
	if strings.Contains(joined, "MODEL") {
		t.Errorf("a plain key must not be named: %q", joined)
	}
	warnings, err = Gate(content, GateOpts{Record: "llm", AllowKeys: []string{"path", "HTTPS_PROXY", "LD_PRELOAD"}})
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(warnings, "\n"); strings.Contains(joined, "allow_keys") {
		t.Errorf("granted keys must not be warned about: %q", joined)
	}
}

// A fetched file may not declare a file: source: a file: source is read from
// the disk of whoever pulls, and is allowed only as the top-level record a
// user registers.
func TestGateRejectsNestedFileSource(t *testing.T) {
	abs := filepath.ToSlash(filepath.Join(t.TempDir(), "local.yaml"))
	content := []byte("profiles:\n  a:\n    env:\n      K: v\nremotes:\n  local:\n    url: file:" + abs + "\n")
	_, err := Gate(content, GateOpts{Record: "llm"})
	gateRequireError(t, err, "declares remotes a pull cannot use", "local", "file:")
}
