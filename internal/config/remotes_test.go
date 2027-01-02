package config

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/store"
)

func TestRemoteConfigCollisionEmptyDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "cache")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, "probe")
	if err := os.Mkdir(probe, 0700); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	want := err == nil
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(parent)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(parent, info.Mode().Perm()&^0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(parent, info.Mode().Perm()); err != nil {
				t.Error(err)
			}
		})
	}
	guard, err := ProtectConfigs(filepath.Join(dir, "TEAM.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := guard.overlaps(filepath.Join(dir, "team.yaml"))
	if err != nil || got != want {
		t.Fatalf("empty cache overlap = %v, %v; want %v", got, err, want)
	}

	numeric := filepath.Join(dir, "123")
	if err := os.Mkdir(numeric, 0700); err != nil {
		t.Fatal(err)
	}
	if folded, err := foldsCase(numeric); err != nil || folded != want {
		t.Fatalf("numeric cache folds case = %v, %v; want %v", folded, err, want)
	}

	// Only the existing directory differs in case, not the missing filename.
	alias := filepath.Join(parent, "CACHE")
	_, err = os.Stat(alias)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	want = err == nil
	got, err = guard.overlaps(filepath.Join(alias, "TEAM.yaml"))
	if err != nil || got != want {
		t.Fatalf("parent alias overlap = %v, %v; want %v", got, err, want)
	}
}

// wantStep fails the test unless got is the next step want names: one command,
// verb, arguments and the file it is about, a choice of two commands, or one
// sentence.
func wantStep(t *testing.T, got, want apperr.Hint) {
	t.Helper()
	if got.Text != want.Text || (got.Run == nil) != (want.Run == nil) || (got.Or == nil) != (want.Or == nil) {
		t.Fatalf("next step = %+v, want %+v", got, want)
	}
	if want.Run != nil && !sameCommand(got.Run, want.Run) {
		t.Fatalf("next step = %+v, want %+v", got, want)
	}
	if want.Or != nil && !sameCommand(got.Or, want.Or) {
		t.Fatalf("next step = %+v, want %+v", got, want)
	}
}

func sameCommand(got, want *apperr.Command) bool {
	return got.Program == want.Program && got.Verb == want.Verb && got.File == want.File && slices.Equal(got.Args, want.Args)
}

// TestRemotesRecordsFoldByName pins how the user files' records combine: the
// record is the unit, so a higher file's record of a name replaces the lower
// one whole — URL, ref and prefix mode — while a record no higher file
// redeclares survives.
func TestRemotesRecordsFoldByName(t *testing.T) {
	base := Config{Remotes: map[string]RemoteRecord{
		"llm":    {URL: "github:someone/llm-profiles", Ref: "v1", NoPrefix: true},
		"legacy": {URL: "https://example.com/old.yaml"},
	}}
	over := Config{Remotes: map[string]RemoteRecord{
		"llm": {URL: "https://example.com/llm.yaml"},
	}}
	got := stackOfConfigs(base, over).Records()
	if r := got["llm"]; !r.Equal(RemoteRecord{URL: "https://example.com/llm.yaml"}) {
		t.Fatalf("llm = %+v, want the local record whole, no inherited ref or prefix mode", r)
	}
	if r := got["legacy"]; !r.Equal(RemoteRecord{URL: "https://example.com/old.yaml"}) {
		t.Fatalf("legacy = %+v, want the global-only record kept", r)
	}
	if r := stackOfConfigs(Config{}, Config{}).Records(); len(r) != 0 {
		t.Fatalf("records = %v, want none when no file declares any", r)
	}
}

// TestRemoteRecordVisible pins the question a global patch asks: does the write
// target declare the very record the merged view resolves a remote-projected name
// through? The whole record is the comparison, so a target that points the same
// name at another URL, ref or prefix mode does not count as declaring it.
func TestRemoteRecordVisible(t *testing.T) {
	merged := remoteUnder("llm", "llm/ollama", map[string]RemoteRecord{"llm": {URL: "B"}})
	const name = "llm/ollama"
	cases := []struct {
		what   string
		target map[string]RemoteRecord
		want   bool
	}{
		{"the target declares the same record", map[string]RemoteRecord{"llm": {URL: "B"}}, true},
		{"the target declares no llm record", nil, false},
		{"the target points llm at another URL", map[string]RemoteRecord{"llm": {URL: "A"}}, false},
		{"the target pins another ref", map[string]RemoteRecord{"llm": {URL: "B", Ref: "v2"}}, false},
	}
	for _, c := range cases {
		if got := merged.RecordVisible(Config{Remotes: c.target}, name); got != c.want {
			t.Errorf("%s: visible = %t, want %t", c.what, got, c.want)
		}
	}
	if !merged.RecordVisible(Config{}, "plain") {
		t.Error("a name no remote provides is not the guard's concern")
	}
}

// remoteUnder is a view whose remote record supplies name, under a global file
// declaring records.
func remoteUnder(record, name string, records map[string]RemoteRecord) StackView {
	return StackView{Stack: resolve.Stack{
		{Kind: resolve.Remote, Record: record, Doc: Config{Profiles: map[string]Profile{name: {}}}.Model()},
		{Kind: resolve.Global, Doc: Config{Remotes: records}.Model()},
	}}
}

// TestRemoteRecordVisibleNestedTopLevel pins the top-level segment as the record
// the comparison is made on: a name under the nested record team/llm is declared
// by the user layer's team record, and the nested path is a record inside the
// pulled content, which no user file declares.
func TestRemoteRecordVisibleNestedTopLevel(t *testing.T) {
	merged := remoteUnder("team/llm", "team/llm/profile", map[string]RemoteRecord{"team": {URL: "A"}})
	const name = "team/llm/profile"
	if !merged.RecordVisible(Config{Remotes: map[string]RemoteRecord{"team": {URL: "A"}}}, name) {
		t.Fatal("a target declaring the top-level team record must see the nested name")
	}
	if merged.RecordVisible(Config{}, name) {
		t.Fatal("a target declaring no team record must not see the nested name")
	}
}

func TestRemotesYAMLParse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "remotes:\n" +
		"  llm:\n" +
		"    url: github:someone/llm-profiles\n" +
		"    ref: v2\n" +
		"  bare:\n" +
		"    url: https://example.com/team.yaml\n" +
		"    no_prefix: true\n" +
		"  plain:\n" +
		"    url: https://example.com/profiles.yaml\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if r := cfg.Remotes["llm"]; !r.Equal(RemoteRecord{URL: "github:someone/llm-profiles", Ref: "v2"}) {
		t.Fatalf("llm = %+v, want url and ref", r)
	}
	if r := cfg.Remotes["bare"]; !r.Equal(RemoteRecord{URL: "https://example.com/team.yaml", NoPrefix: true}) {
		t.Fatalf("bare = %+v, want the pull mode persisted", r)
	}
	if r := cfg.Remotes["plain"]; !r.Equal(RemoteRecord{URL: "https://example.com/profiles.yaml"}) {
		t.Fatalf("plain = %+v, want url with an empty ref", r)
	}
}

func TestRemotesInvalidRecordName(t *testing.T) {
	for _, name := range []string{"llm", "llm-2", "LLM_1", "0"} {
		if !ValidRecordName(name) {
			t.Errorf("ValidRecordName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "a/b", "/x", "llm/", "a b", "-x", "llm.profiles"} {
		if ValidRecordName(name) {
			t.Errorf("ValidRecordName(%q) = true, want false", name)
		}
	}

	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "remotes:\n  a/b:\n    url: https://example.com/x.yaml\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadFile(path)
	if err == nil {
		t.Fatal("load must reject a record name the prefix rule forbids")
	}
	if !strings.Contains(err.Error(), `"a/b"`) {
		t.Fatalf("err = %v, want it to name the record", err)
	}
}

func TestRemoteStateRoundtrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if _, ok := ReadRemoteState(rs, "llm"); ok {
		t.Fatal("ReadRemoteState reported state for a remote never pulled")
	}

	st := RemoteState{
		URL:              "https://raw.githubusercontent.com/me/llm/v2/enver.yaml",
		Ref:              "v2",
		Commit:           "9f2c1ab000000000000000000000000000000000",
		RevisionVerified: true,
		PulledAt:         time.Date(2026, 11, 15, 10, 30, 0, 0, time.UTC),
	}
	if err := WriteRemoteState(rs, "llm", st); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rs.StatePath("llm")); err != nil {
		t.Fatalf("sidecar not written next to the content: %v", err)
	}
	got, ok := ReadRemoteState(rs, "llm")
	if !ok {
		t.Fatal("ReadRemoteState reported no state after a write")
	}
	if got.URL != st.URL || got.Ref != st.Ref || got.Commit != st.Commit || !got.PulledAt.Equal(st.PulledAt) {
		t.Fatalf("state = %+v, want %+v", got, st)
	}
}

// A sidecar that parses but names no source is not state: trusting it would
// report content as fetched from nowhere.
func TestPinRemoteTagRollback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	path := rs.StatePath("presets")
	for _, before := range []string{"", "# existing metadata\nurl: https://example.com/presets\n", "tag_url: https://raw.githubusercontent.com/other/presets/v1/enver.yaml\ntag_ref: v1\n"} {
		if before != "" {
			if err := rs.Write(path, []byte(before)); err != nil {
				t.Fatal(err)
			}
		}
		called := false
		err := PinRemoteTag(rs, "presets", "https://raw.githubusercontent.com/team/presets/stable/enver.yaml", "stable", func() error { called = true; return os.ErrPermission })
		if err == nil || !called {
			t.Fatal("expected declaration write failure")
		}
		data, err := os.ReadFile(path)
		if before == "" && !os.IsNotExist(err) || before != "" && (err != nil || string(data) != before) {
			t.Fatal("failed pin changed sidecar")
		}
	}
}

func TestRemoteStateWithoutSourceIsNotState(t *testing.T) {
	cases := []struct{ name, body string }{
		{"empty file", ""},
		{"empty mapping", "{}\n"},
		{"ref only", "ref: v2\n"},
		{"empty url", "url: \"\"\nref: v2\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			rs := store.DefaultRemotes()
			if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(rs.StatePath("llm"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, ok := ReadRemoteState(rs, "llm"); ok {
				t.Fatalf("ReadRemoteState trusted a sidecar holding %q", tc.body)
			}
		})
	}
}

// The exported content and state writers are all a pull needs, so internal/app
// never re-derives the file names or the atomic-write idiom.
func TestRemoteContentWriteAndRemoval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "remotes")
	rs := store.Remotes{Dir: dir}

	content := "profiles:\n  base:\n    env:\n      K: pulled\n"
	if err := WriteRemoteContent(rs, "llm", []byte(content)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "llm.yaml"))
	if err != nil {
		t.Fatalf("content not written where the remotes dir promises it: %v", err)
	}
	if string(got) != content {
		t.Fatalf("content = %q, want %q", got, content)
	}

	st := RemoteState{URL: "https://example.com/llm.yaml", Ref: "v2"}
	if err := WriteRemoteState(rs, "llm", st); err != nil {
		t.Fatal(err)
	}

	if err := RemoveRemoteContent(rs, "llm"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "llm.yaml")); !os.IsNotExist(err) {
		t.Fatalf("content survived removal: %v", err)
	}
	if err := RemoveRemoteContent(rs, "llm"); err != nil {
		t.Fatalf("removing absent content must be done, not an error: %v", err)
	}

	if err := RemoveRemoteState(rs, "llm"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadRemoteState(rs, "llm"); ok {
		t.Fatal("state survived removal")
	}
	if err := RemoveRemoteState(rs, "llm"); err != nil {
		t.Fatalf("removing absent state must be done, not an error: %v", err)
	}

	for _, name := range []string{"", "../escape"} {
		if err := WriteRemoteContent(rs, name, nil); err == nil {
			t.Errorf("WriteRemoteContent(rs, %q) accepted an unusable record name", name)
		}
		if err := RemoveRemoteContent(rs, name); err == nil {
			t.Errorf("RemoveRemoteContent(rs, %q) accepted an unusable record name", name)
		}
		if err := RemoveRemoteState(rs, name); err == nil {
			t.Errorf("RemoveRemoteState(rs, %q) accepted an unusable record name", name)
		}
	}

	if err := RemoveRemoteContent(rs, "a/b"); err != nil {
		t.Errorf("RemoveRemoteContent(rs, a/b) on absent content = %v, want done", err)
	}
}

func TestValidRecordPath(t *testing.T) {
	for _, path := range []string{"ollama", "ollama/claude", "a/b/c"} {
		if !ValidRecordPath(path) {
			t.Errorf("ValidRecordPath(%q) = false, want true", path)
		}
	}
	for _, path := range []string{"", "/x", "x/", "a//b", "a/.", "..", "a/../b", "a/b.profiles"} {
		if ValidRecordPath(path) {
			t.Errorf("ValidRecordPath(%q) = true, want false", path)
		}
	}
}

func TestRemoteContentNestedRoundtrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := rs.Dir

	content := "profiles:\n  base:\n    env:\n      K: pulled\n"
	if err := WriteRemoteContent(rs, "ollama/claude", []byte(content)); err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(dir, "ollama", "claude.yaml")
	if rs.ContentPath("ollama/claude") != wantPath {
		t.Fatalf("RemoteContentPath = %q, want %q", rs.ContentPath("ollama/claude"), wantPath)
	}
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("content not written where the path function promises it: %v", err)
	}
	if string(got) != content {
		t.Fatalf("content = %q, want %q", got, content)
	}

	st := RemoteState{URL: "https://example.com/claude.yaml", Ref: "v2", Commit: "9f2c1ab"}
	if err := WriteRemoteState(rs, "ollama/claude", st); err != nil {
		t.Fatal(err)
	}
	gotState, ok := ReadRemoteState(rs, "ollama/claude")
	if !ok {
		t.Fatal("ReadRemoteState reported no state after a write")
	}
	if gotState.URL != st.URL || gotState.Ref != st.Ref || gotState.Commit != st.Commit {
		t.Fatalf("state = %+v, want %+v", gotState, st)
	}

	for _, name := range []string{"a//b", ""} {
		err := WriteRemoteState(rs, name, st)
		if err == nil {
			t.Errorf("WriteRemoteState(rs, %q) accepted an unusable record path", name)
			continue
		}
		if !strings.Contains(err.Error(), "not a valid record path") {
			t.Errorf("WriteRemoteState(rs, %q) err = %v, want it to name the record-path rule", name, err)
		}
	}
}

func TestRemoveRemoteContentRemovesSubtree(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := rs.Dir

	if err := WriteRemoteContent(rs, "ollama", []byte("profiles:\n  base:\n    env:\n      K: flat\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteContent(rs, "ollama/claude", []byte("profiles:\n  base:\n    env:\n      K: nested\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteState(rs, "ollama", RemoteState{URL: "https://example.com/ollama.yaml"}); err != nil {
		t.Fatal(err)
	}

	if err := RemoveRemoteContent(rs, "ollama"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(dir, "ollama.yaml"),
		filepath.Join(dir, "ollama", "claude.yaml"),
		filepath.Join(dir, "ollama"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s survived RemoveRemoteContent: %v", path, err)
		}
	}

	if err := RemoveRemoteState(rs, "ollama"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ollama.meta")); !os.IsNotExist(err) {
		t.Errorf(".meta survived RemoveRemoteState: %v", err)
	}
}

// A record name that escapes the remotes directory never reaches the filesystem:
// the writers validate it, and a reader facing such a name reports no state.
func TestRemoteStateRefusesUnsafeName(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := rs.Dir

	if err := WriteRemoteState(rs, "../escape", RemoteState{URL: "https://example.com/x.yaml"}); err == nil {
		t.Fatal("WriteRemoteState accepted a name outside the record-name rule")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("remotes dir holds %d entries after a refused write, want none", len(entries))
	}
	if _, ok := ReadRemoteState(rs, "../escape"); ok {
		t.Fatal("ReadRemoteState accepted a name outside the record-name rule")
	}
}

// TestDivergenceWarning reads each divergence advisory as what it now is: the
// fact in Text, with the re-pull it suggests carried as a command in Hint, so
// the one who prints gives the step its own line with the flags of the session.
func TestDivergenceWarning(t *testing.T) {
	tests := []struct {
		name    string
		record  string
		local   string // .enver.yaml in cwd; empty loads the global layer only
		content bool
		state   *RemoteState
		want    []string // substrings the single warning's fact must carry; nil wants no warning
		notWant []string // substrings the fact must not carry
		step    string   // the sentence the step is, when it is not the re-pull command
	}{
		{
			name:    "record re-pointed at another source",
			record:  "remotes:\n  llm:\n    url: https://example.com/b.yaml\n    ref: v3\n",
			content: true,
			state:   &RemoteState{URL: "https://example.com/a.yaml", Ref: "v2"},
			want:    []string{"llm", "https://example.com/a.yaml", "v2", "https://example.com/b.yaml", "v3"},
		},
		{
			name:    "unpinned record reports the commit its content came from",
			record:  "remotes:\n  llm:\n    url: https://example.com/b.yaml\n",
			content: true,
			state:   &RemoteState{URL: "https://example.com/a.yaml", Commit: "9f2c1ab"},
			want:    []string{"https://example.com/a.yaml", "https://example.com/b.yaml", "pins no ref", "9f2c1ab"},
		},
		{
			name:    "pinned record needs no commit in the divergence warning",
			record:  "remotes:\n  llm:\n    url: https://example.com/b.yaml\n    ref: v2\n",
			content: true,
			state:   &RemoteState{URL: "https://example.com/a.yaml", Ref: "v1", Commit: "9f2c1ab"},
			want:    []string{"https://example.com/a.yaml", "https://example.com/b.yaml"},
			notWant: []string{"9f2c1ab"},
		},
		{
			name:    "github ref bumped in the record",
			record:  "remotes:\n  llm:\n    url: github:me/llm@v3\n",
			content: true,
			state:   &RemoteState{URL: "https://raw.githubusercontent.com/me/llm/v2/enver.yaml", Ref: "v2"},
			want:    []string{"https://raw.githubusercontent.com/me/llm/v2/enver.yaml", "https://raw.githubusercontent.com/me/llm/v3/enver.yaml"},
		},
		{
			name:    "content fetched for the source the record still points at",
			record:  "remotes:\n  llm:\n    url: github:me/llm@v2\n",
			content: true,
			state:   &RemoteState{URL: "https://raw.githubusercontent.com/me/llm/v2/enver.yaml", Ref: "v2", SHA256: RemoteChecksum([]byte("profiles:\n  base:\n    env:\n      K: pulled\n"))},
		},
		{
			name:    "plain https ref label is compared even though it never enters the URL",
			record:  "remotes:\n  llm:\n    url: https://example.com/c.yaml\n    ref: v3\n",
			content: true,
			state:   &RemoteState{URL: "https://example.com/c.yaml", Ref: "v2"},
			want:    []string{"https://example.com/c.yaml", "v2", "v3"},
		},
		{
			name:    "content with no pull state to compare asks for a re-pull",
			record:  "remotes:\n  llm:\n    url: https://example.com/c.yaml\n",
			content: true,
			want:    []string{"llm", "https://example.com/c.yaml"},
		},
		{
			name:    "sidecar without a source URL counts as no pull state",
			record:  "remotes:\n  llm:\n    url: https://example.com/c.yaml\n",
			content: true,
			state:   &RemoteState{},
			want:    []string{"no pull state to compare", "https://example.com/c.yaml"},
		},
		{
			name:   "state without content has nothing to disagree with",
			record: "remotes:\n  llm:\n    url: https://example.com/c.yaml\n",
			state:  &RemoteState{URL: "https://example.com/other.yaml", Ref: "v2"},
		},
		{
			name:    "record the resolver cannot read still gets a warning",
			record:  "remotes:\n  llm:\n    url: gitlab:me/llm\n",
			content: true,
			state:   &RemoteState{URL: "https://example.com/a.yaml", Ref: "v2"},
			want:    []string{"llm", "gitlab:me/llm"},
			// The pull cannot help until the record itself is fixed, so the
			// step is a sentence that says so.
			step: "fix the record, then run enver pull llm",
		},
		{
			name:    "the merged record is what the sidecar is compared against",
			record:  "remotes:\n  llm:\n    url: https://example.com/a.yaml\n    ref: v2\n",
			local:   "remotes:\n  llm:\n    url: https://example.com/b.yaml\n    ref: v3\n",
			content: true,
			state:   &RemoteState{URL: "https://example.com/a.yaml", Ref: "v2"},
			want:    []string{"https://example.com/a.yaml", "https://example.com/b.yaml", "v3"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			remotes := filepath.Join(xdg, "enver", "remotes")
			if err := os.MkdirAll(remotes, 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.MkdirAll(filepath.Join(xdg, "enver"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(xdg, "enver", "config.yaml"), []byte(tc.record), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.content {
				body := "profiles:\n  base:\n    env:\n      K: pulled\n"
				if err := os.WriteFile(filepath.Join(remotes, "llm.yaml"), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.state != nil {
				if err := WriteRemoteState(store.DefaultRemotes(), "llm", *tc.state); err != nil {
					t.Fatal(err)
				}
			}
			useLocal := tc.local != ""
			if useLocal {
				proj := t.TempDir()
				if err := os.WriteFile(filepath.Join(proj, store.LocalFilename), []byte(tc.local), 0o644); err != nil {
					t.Fatal(err)
				}
				allowLocal(t, filepath.Join(proj, store.LocalFilename))
				defer chdir(t, proj)()
			}

			cfg, err := LoadStack("", useLocal, "")
			if err != nil {
				t.Fatalf("LoadMerged err = %v, want warnings, not an error", err)
			}
			if tc.want == nil {
				if len(cfg.Warnings) != 0 {
					t.Fatalf("warnings = %v, want none", cfg.Warnings)
				}
				return
			}
			if len(cfg.Warnings) != 1 {
				t.Fatalf("warnings = %v, want exactly one", cfg.Warnings)
			}
			got := cfg.Warnings[0]
			for _, want := range tc.want {
				if !strings.Contains(got.Text, want) {
					t.Fatalf("warning %q does not mention %q", got.Text, want)
				}
			}
			for _, unwanted := range tc.notWant {
				if strings.Contains(got.Text, unwanted) {
					t.Fatalf("warning %q should not mention %q", got.Text, unwanted)
				}
			}
			if tc.step != "" {
				wantStep(t, got.Hint, apperr.Hint{Text: tc.step})
				return
			}
			wantStep(t, got.Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}})
		})
	}
}

// A stat failure other than not-exist must not silently disable the check: the
// content may be there and unverifiable, so the load warns. A remotes dir that
// is a regular file makes the content path stat fail with ENOTDIR — a
// permission failure takes the same branch.
func TestDivergenceUninspectableContentWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a path component that is a file maps to not-exist on Windows")
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := os.MkdirAll(filepath.Join(xdg, "enver"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The store directory is a regular file, so nothing under it can be read.
	if err := os.WriteFile(filepath.Join(xdg, "enver", "remotes"), []byte("not a directory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := "remotes:\n  llm:\n    url: https://example.com/c.yaml\n"
	if err := os.WriteFile(filepath.Join(xdg, "enver", "config.yaml"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadStack("", false, "")
	if err != nil {
		t.Fatalf("LoadMerged err = %v, want a warning, not an error", err)
	}
	if len(cfg.Warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly one", cfg.Warnings)
	}
	if !strings.Contains(cfg.Warnings[0].Text, "cannot be inspected") {
		t.Fatalf("warning %q does not say the content cannot be inspected", cfg.Warnings[0].Text)
	}
	wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}})
}

// loadProjectFixture parses content the way a pull lands it, so projection is
// exercised against a decoded file, marks and comments included.
func loadProjectFixture(t *testing.T, body string) Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "content.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile err = %v", err)
	}
	return cfg
}

// Projection is the whole namespace story for remote content: profiles move
// under the record's prefix, and every extends target inside the file's own
// namespace — the file's own profiles and the records its own remotes: section
// declares — moves with them. A target outside that namespace is an error: the
// file may not bind the pulling user's profiles or another record's projection.
// The two sections a remote author must never own — default and remotes — are
// dropped.
func TestProject(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Run("rename, rewrite and drops", func(t *testing.T) {
		cfg := loadProjectFixture(t, `default: ollama
remotes:
  injected:
    url: https://attacker.example/evil.yaml
  claude:
    url: https://example.com/claude.yaml
profiles:
  ollama:
    unset: [LEGACY_HOST]
    env:
      OLLAMA_HOST: http://localhost:11434
      ~OLLAMA_TOKEN: s3cret
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder:32b
  opus:
    extends: claude/default
    env:
      ROLE: opus
`)
		proj, err := Project(cfg, "llm", false)
		if err != nil {
			t.Fatalf("Project err = %v, want a projection", err)
		}

		if got, want := slices.Sorted(maps.Keys(proj.Profiles)), []string{"llm/ollama", "llm/opus", "llm/qwen"}; !slices.Equal(got, want) {
			t.Fatalf("projected profiles = %v, want %v", got, want)
		}
		wantExtends := Extends{"llm/ollama"}
		if got := proj.Profiles["llm/qwen"].Extends; !slices.Equal(got, wantExtends) {
			t.Fatalf("llm/qwen extends = %v, want %v (same-file target rewritten)", got, wantExtends)
		}
		if got, want := proj.Profiles["llm/opus"].Extends, (Extends{"llm/claude/default"}); !slices.Equal(got, want) {
			t.Fatalf("llm/opus extends = %v, want %v (declared child rewritten)", got, want)
		}

		ollama := proj.Profiles["llm/ollama"]
		// An unset entry names an env key, never a profile: it stays as authored.
		wantUnset := Unsets{"LEGACY_HOST"}
		if !slices.Equal(ollama.Unset, wantUnset) {
			t.Fatalf("llm/ollama unset = %v, want %v", ollama.Unset, wantUnset)
		}
		if want := map[string]string{"OLLAMA_HOST": "http://localhost:11434", "OLLAMA_TOKEN": "s3cret"}; !maps.Equal(ollama.Env, want) {
			t.Fatalf("llm/ollama env = %v, want %v", ollama.Env, want)
		}
		// The mark is not a secret: it rides through so a patch written over the
		// remote value stays masked and remains an encrypt candidate.
		if !ollama.Marked["OLLAMA_TOKEN"] || len(ollama.Marked) != 1 {
			t.Fatalf("llm/ollama marked = %v, want only OLLAMA_TOKEN", ollama.Marked)
		}

		if proj.Default != "" {
			t.Fatalf("projected default = %q, want dropped", proj.Default)
		}
		if len(proj.Remotes) != 0 {
			t.Fatalf("projected remotes = %v, want dropped: a remote can never register a fetch", proj.Remotes)
		}

		// The input is the pulled file's parsed view; projection never edits it.
		if _, ok := cfg.Profiles["ollama"]; !ok {
			t.Fatal("projection removed the source profile from its input")
		}
		if _, ok := cfg.Remotes["injected"]; !ok {
			t.Fatal("projection removed the source remotes section from its input")
		}
	})

	t.Run("out-of-namespace targets are an error", func(t *testing.T) {
		cases := []struct {
			name   string
			target string
		}{
			{"a user profile", "provider"},
			{"another record's projection", "other/base"},
			{"the pulled record's own name", "llm/base"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := Config{Profiles: map[string]Profile{
					"child": {Extends: Extends{tc.target}, Env: map[string]string{"J": "w"}},
				}}
				proj, err := Project(cfg, "llam", false)
				if err == nil || !strings.Contains(err.Error(), "outside this file") || !strings.Contains(err.Error(), tc.target) {
					t.Fatalf("Project = %+v, %v; want an error naming the out-of-namespace target %q", proj, err, tc.target)
				}
			})
		}
	})

	t.Run("control characters", func(t *testing.T) {
		content := Config{
			Remotes: map[string]RemoteRecord{"claude": {URL: "https://example.com/claude.yaml"}},
			Profiles: map[string]Profile{
				"ol\x1blama\n": {
					Extends:  Extends{"ol\x1blama2\r\n", "cl\x01aude/def\rault"},
					Unset:    Unsets{"LEG\x07ACY"},
					Env:      map[string]string{"HOST\x1b": "http://x\x07y", "TLS\x1b": "line1\nline2"},
					Comments: map[string]string{"HOST\x1b": "hi\x1b[31mred\x07\n# second line"},
					Marked:   map[string]bool{"HOST\x1b": true},
				},
				"ol\x1blama2": {Env: map[string]string{"K": "v"}},
			},
		}
		proj, err := Project(content, "llm", false)
		if err != nil {
			t.Fatalf("Project err = %v, want a projection", err)
		}

		p, ok := proj.Profiles["llm/ollama"]
		if !ok {
			t.Fatalf("projected profiles = %v, want a cleaned llm/ollama", slices.Sorted(maps.Keys(proj.Profiles)))
		}
		// A name never carries a line break: it reaches list rendering,
		// completions and the TUI, where an embedded newline is line injection.
		wantExtends := Extends{"llm/ollama2", "llm/claude/default"}
		if !slices.Equal(p.Extends, wantExtends) {
			t.Fatalf("extends = %v, want %v", p.Extends, wantExtends)
		}
		wantUnset := Unsets{"LEGACY"}
		if !slices.Equal(p.Unset, wantUnset) {
			t.Fatalf("unset = %v, want %v", p.Unset, wantUnset)
		}
		// Value and comment text is data, so its newlines survive: a multi-line
		// value (a PEM bundle) and a multi-line comment are structure, not
		// terminal escapes.
		if want := map[string]string{"HOST": "http://xy", "TLS": "line1\nline2"}; !maps.Equal(p.Env, want) {
			t.Fatalf("env = %v, want %v", p.Env, want)
		}
		if got, want := p.Comments["HOST"], "hi[31mred\n# second line"; got != want {
			t.Fatalf("comment = %q, want %q", got, want)
		}
		if !p.Marked["HOST"] || len(p.Marked) != 1 {
			t.Fatalf("marked = %v, want only HOST", p.Marked)
		}
	})

	t.Run("no prefix keeps upstream names bare", func(t *testing.T) {
		cfg := loadProjectFixture(t, `default: ollama
remotes:
  claude:
    url: https://example.com/claude.yaml
profiles:
  ollama:
    env:
      OLLAMA_HOST: http://localhost:11434
  qwen:
    extends: ollama
    env:
      MODEL: qwen2.5-coder:32b
  opus:
    extends: claude/default
    env:
      ROLE: opus
`)
		proj, err := Project(cfg, "llm", true)
		if err != nil {
			t.Fatalf("Project err = %v, want a projection", err)
		}

		if got, want := slices.Sorted(maps.Keys(proj.Profiles)), []string{"ollama", "opus", "qwen"}; !slices.Equal(got, want) {
			t.Fatalf("projected profiles = %v, want bare upstream names %v", got, want)
		}
		if got, want := proj.Profiles["qwen"].Extends, (Extends{"ollama"}); !slices.Equal(got, want) {
			t.Fatalf("qwen extends = %v, want %v (bare target passes through)", got, want)
		}
		if got, want := proj.Profiles["opus"].Extends, (Extends{"claude/default"}); !slices.Equal(got, want) {
			t.Fatalf("opus extends = %v, want %v (child-prefixed target passes through)", got, want)
		}
		if proj.Default != "" || len(proj.Remotes) != 0 {
			t.Fatalf("projected default/remotes = %q/%v, want both dropped", proj.Default, proj.Remotes)
		}
	})

	t.Run("names that clean to one profile resolve deterministically", func(t *testing.T) {
		// Two upstream names differing only by a control character clean to one
		// projected name. The fold must not depend on map iteration order, so the
		// later name in sorted order wins, as a later entry does everywhere else.
		content := Config{Profiles: map[string]Profile{
			"shar\x1bed": {Env: map[string]string{"K": "injected"}},
			"shared":     {Env: map[string]string{"K": "honest"}},
		}}
		for range 16 {
			proj, err := Project(content, "llm", false)
			if err != nil {
				t.Fatalf("Project err = %v", err)
			}
			if got, want := proj.Profiles["llm/shared"].Env["K"], "honest"; got != want {
				t.Fatalf("llm/shared K = %q, want %q (the later sorted name must win every run)", got, want)
			}
		}
	})
}

// storeContent lands one record's content the way a pull writes it, so subtree
// fixtures speak the real storage layout.
func storeContent(t *testing.T, name, body string) {
	t.Helper()
	if err := WriteRemoteContent(store.DefaultRemotes(), name, []byte(body)); err != nil {
		t.Fatal(err)
	}
}

// diskContentOf is the reader RemoteLayers hands ComposeTree, for tests that
// drive ComposeTree directly against stored fixtures.
func diskContentOf() func(string) ([]byte, bool) {
	return func(path string) ([]byte, bool) {
		data, err := os.ReadFile(store.DefaultRemotes().ContentPath(path))
		if err != nil {
			return nil, false
		}
		return data, true
	}
}

// layerLabels lists the provenance labels of a composition, so order tests read
// as the fold they produce.
func layerLabels(layers resolve.Stack) []string {
	out := make([]string, len(layers))
	for i, l := range layers {
		out[i] = RemoteLayer(l.Record)
	}
	return out
}

// profileOf reads one composed layer's copy of name in the writers' shape.
func profileOf(l resolve.Layer, name string) Profile {
	return profileFromModel(l.Doc.Profiles[model.ProfileName(name)])
}

// foldLayers stands composed layers up as a view, so a test asserts what
// resolution actually sees rather than per-layer shapes alone.
func foldLayers(layers resolve.Stack) StackView {
	return StackView{Stack: layers}
}

// A record declares a child whose stored content lives under the record's own
// directory: the parent composes first, the child lands on the composed path,
// and the parent's extends target lands on the child's projection.
func TestComposeTreeTwoLevels(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	storeContent(t, "ollama", `profiles:
  glm-models:
    extends: claude/default
    env:
      OLLAMA_HOST: http://localhost:11434
remotes:
  claude:
    url: https://example.com/claude.yaml
`)
	storeContent(t, "ollama/claude", `profiles:
  default:
    env:
      MODEL: claude-sonnet-4-5
`)

	layers, warnings, err := ComposeTree("ollama", false, diskContentOf())
	if err != nil {
		t.Fatalf("ComposeTree err = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
	if got, want := layerLabels(layers), []string{"remote:ollama", "remote:ollama/claude"}; !slices.Equal(got, want) {
		t.Fatalf("layer labels = %v, want %v (parent first, then the child)", got, want)
	}
	if got, want := profileOf(layers[0], "ollama/glm-models").Extends, (Extends{"ollama/claude/default"}); !slices.Equal(got, want) {
		t.Fatalf("glm-models extends = %v, want %v (the child target composes)", got, want)
	}
	if got := profileOf(layers[1], "ollama/claude/default").Env["MODEL"]; got != "claude-sonnet-4-5" {
		t.Fatalf("child MODEL = %q, want the child's own env", got)
	}
	if got := RemoteLayer(layers[1].Record); got != "remote:ollama/claude" {
		t.Fatalf("child layer = %q, want the record path, not the prefix", got)
	}

	r, err := viewOf(foldLayers(layers)).Resolve([]string{"ollama/glm-models"})
	if err != nil {
		t.Fatalf("ResolveProfile err = %v", err)
	}
	if got, want := r.Chain, []string{"ollama/glm-models", "ollama/claude/default"}; !slices.Equal(got, want) {
		t.Fatalf("chain = %v, want %v", got, want)
	}
	if r.Env["MODEL"] != "claude-sonnet-4-5" {
		t.Fatalf("MODEL = %q, want the child's value through the composed extends", r.Env["MODEL"])
	}
}

// The same child content stored under two parents resolves as two independent
// namespaces: each subtree reads its own directory, and neither leaks into the
// other.
func TestComposeTreeSiblingIndependence(t *testing.T) {
	load := useRemoteFixture(t, remoteRecordsYAML("ollama", "zai"), "", map[string]string{
		"ollama": `profiles:
  glm-models:
    extends: claude/default
remotes:
  claude:
    url: https://example.com/ollama/claude.yaml
`,
		"ollama/claude": `profiles:
  default:
    env:
      MODEL: from-ollama
`,
		"zai": `profiles:
  glm4:
    extends: claude/default
remotes:
  claude:
    url: https://example.com/zai/claude.yaml
`,
		"zai/claude": `profiles:
  default:
    env:
      MODEL: from-zai
`,
	})
	cfg := load(false)
	if len(cfg.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none", cfg.Warnings)
	}

	r, err := viewOf(cfg).Resolve([]string{"ollama/glm-models"})
	if err != nil {
		t.Fatalf("ResolveProfile(ollama/glm-models) err = %v", err)
	}
	if r.Env["MODEL"] != "from-ollama" {
		t.Fatalf("ollama MODEL = %q, want ollama's own child content", r.Env["MODEL"])
	}
	if got := r.Sources["MODEL"].Layer; got != "remote:ollama/claude" {
		t.Fatalf("MODEL source = %+v, want the ollama subtree layer", r.Sources["MODEL"])
	}

	r, err = viewOf(cfg).Resolve([]string{"zai/glm4"})
	if err != nil {
		t.Fatalf("ResolveProfile(zai/glm4) err = %v", err)
	}
	if r.Env["MODEL"] != "from-zai" {
		t.Fatalf("zai MODEL = %q, want zai's own child content", r.Env["MODEL"])
	}
	if got := r.Sources["MODEL"].Layer; got != "remote:zai/claude" {
		t.Fatalf("MODEL source = %+v, want the zai subtree layer", r.Sources["MODEL"])
	}
}

// A child a record declares but that was never pulled degrades to an advisory
// naming the record and the re-pull that fetches the subtree: the parent still
// composes, resolution stays offline, and nothing errors.
func TestComposeTreeMissingChild(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Run("compose reports the record and the re-pull", func(t *testing.T) {
		storeContent(t, "ollama", `profiles:
  glm-models:
    extends: claude/default
    env:
      HOST: h
remotes:
  claude:
    url: https://example.com/claude.yaml
`)

		layers, warnings, err := ComposeTree("ollama", false, diskContentOf())
		if err != nil {
			t.Fatalf("ComposeTree err = %v, want an advisory, not an error", err)
		}
		if got, want := layerLabels(layers), []string{"remote:ollama"}; !slices.Equal(got, want) {
			t.Fatalf("layer labels = %v, want %v (only the parent composes)", got, want)
		}
		if len(warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the missing-child advisory", warnings)
		}
		if !strings.Contains(warnings[0].Text, "ollama/claude") {
			t.Fatalf("warning %q does not mention %q", warnings[0].Text, "ollama/claude")
		}
		wantStep(t, warnings[0].Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"ollama"}}})
	})

	t.Run("load keeps the parent and surfaces the advisory", func(t *testing.T) {
		load := useRemoteFixture(t, remoteRecordsYAML("ollama"), "", map[string]string{
			"ollama": `profiles:
  glm-models:
    extends: claude/default
    env:
      HOST: h
remotes:
  claude:
    url: https://example.com/claude.yaml
`,
		})
		cfg := load(false)
		if _, ok := flat(cfg).Profiles["ollama/glm-models"]; !ok {
			t.Fatalf("profiles = %v, want the parent to compose despite the missing child", cfg.ProfileNames())
		}
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the missing-child advisory", cfg.Warnings)
		}
		if !strings.Contains(cfg.Warnings[0].Text, "ollama/claude") {
			t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, "ollama/claude")
		}
		wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"ollama"}}})
	})
}

// TestPullHintVerbatimPaths pins what a dangling parent of an unpulled record
// carries: the fact says the record is declared but not pulled, and the pull
// that would supply the parent is the finding's step, as data. This layer
// spells no command line: the shell prints the step on a line of its own with
// the flags of the invocation, and the record name reaches it verbatim — it is
// an argument, not a word inside a sentence, so nothing quotes or escapes it.
func TestPullHintVerbatimPaths(t *testing.T) {
	cfg := Config{
		Profiles: map[string]Profile{"p": {Extends: Extends{"llm/base"}}},
		Remotes:  map[string]RemoteRecord{"llm": {URL: "https://example.com/llm.yaml"}},
	}
	issues := Validate(cfg)
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want one dangling error", issues)
	}
	if got, want := issues[0].Reason(), `extends "llm/base" which does not exist (remote "llm" is declared but its content is not pulled)`; got != want {
		t.Fatalf("fact = %q, want %q", got, want)
	}
	wantStep(t, issues[0].Step, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}})
}

// Prefix math across the no_prefix rule: a no-prefix child of a prefixed parent
// lands under the parent prefix with no segment of its own, so a name the
// parent already defines collides and the fold hands it to the child; a
// prefixed child of a no-prefix parent composes from the bare child name.
func TestComposeTreeNoPrefixChild(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	storeContent(t, "ollama", `profiles:
  shared:
    env:
      WHO: parent
  base:
    env:
      B: parent-b
remotes:
  claude:
    url: https://example.com/claude.yaml
    no_prefix: true
`)
	storeContent(t, "ollama/claude", `profiles:
  shared:
    env:
      WHO: child
  extra:
    env:
      E: child-e
`)

	layers, warnings, err := ComposeTree("ollama", false, diskContentOf())
	if err != nil {
		t.Fatalf("ComposeTree err = %v", err)
	}
	if got, want := layerLabels(layers), []string{"remote:ollama", "remote:ollama/claude"}; !slices.Equal(got, want) {
		t.Fatalf("layer labels = %v, want %v", got, want)
	}
	child := flat(StackView{Stack: layers[1:]})
	for _, name := range []string{"ollama/shared", "ollama/extra"} {
		if _, ok := child.Profiles[name]; !ok {
			t.Fatalf("child profiles = %v, want %s under the parent prefix", child.ProfileNames(), name)
		}
	}
	if got := RemoteLayer(layers[1].Record); got != "remote:ollama/claude" {
		t.Fatalf("child layer = %q, want the record path despite the shared prefix", got)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly the duplicate-name warning", warnings)
	}
	for _, want := range []string{"ollama/claude", `"ollama/shared"`, "wins"} {
		if !strings.Contains(warnings[0].Text, want) {
			t.Fatalf("warning %q does not mention %q", warnings[0].Text, want)
		}
	}
	if !warnings[0].Hint.IsZero() {
		t.Fatalf("next step = %+v, want none: which record wins is all the advisory has to say", warnings[0].Hint)
	}

	cfg := foldLayers(layers)
	if flat(cfg).Profiles["ollama/shared"].Env["WHO"] != "child" {
		t.Fatalf("shared WHO = %q, want the child's copy (the later layer wins)", flat(cfg).Profiles["ollama/shared"].Env["WHO"])
	}
	if flat(cfg).Profiles["ollama/base"].Env["B"] != "parent-b" {
		t.Fatalf("base B = %q, want the parent's untouched copy", flat(cfg).Profiles["ollama/base"].Env["B"])
	}
	if got := cfg.Layer("ollama/shared"); got != "remote:ollama/claude" {
		t.Fatalf("shared layer = %q, want the winning record", got)
	}

	t.Run("prefixed child of a no-prefix parent uses the bare child name", func(t *testing.T) {
		storeContent(t, "alpha", `profiles:
  bare:
    env:
      A: 1
remotes:
  claude:
    url: https://example.com/claude.yaml
`)
		storeContent(t, "alpha/claude", `profiles:
  default:
    env:
      M: 2
`)
		layers, warnings, err := ComposeTree("alpha", true, diskContentOf())
		if err != nil {
			t.Fatalf("ComposeTree err = %v", err)
		}
		if got, want := layerLabels(layers), []string{"remote:alpha", "remote:alpha/claude"}; !slices.Equal(got, want) {
			t.Fatalf("layer labels = %v, want %v", got, want)
		}
		if _, ok := layers[0].Doc.Profiles["bare"]; !ok {
			t.Fatalf("parent profiles = %v, want the no-prefix root to stay bare", slices.Collect(maps.Keys(layers[0].Doc.Profiles)))
		}
		if _, ok := layers[1].Doc.Profiles["claude/default"]; !ok {
			t.Fatalf("child profiles = %v, want claude/default from the bare child name", slices.Collect(maps.Keys(layers[1].Doc.Profiles)))
		}
		if got := RemoteLayer(layers[1].Record); got != "remote:alpha/claude" {
			t.Fatalf("child layer = %q, want the record path, not the prefix", got)
		}
		if len(warnings) != 0 {
			t.Fatalf("warnings = %v, want none", warnings)
		}
	})
}

// Composition walks a contentOf, not the disk: a chain at the cap composes
// whole, and one deeper fails loudly naming the chain and the cap.
func TestComposeTreeDepthCap(t *testing.T) {
	chainContent := func(depth int) map[string][]byte {
		out := make(map[string][]byte, depth)
		path := ""
		for i := range depth {
			if i > 0 {
				path += "/"
			}
			path += "nest"
			body := "profiles:\n  p:\n    env:\n      D: d\n"
			if i < depth-1 {
				body += "remotes:\n  nest:\n    url: https://example.com/nest.yaml\n"
			}
			out[path] = []byte(body)
		}
		return out
	}
	from := func(m map[string][]byte) func(string) ([]byte, bool) {
		return func(path string) ([]byte, bool) {
			data, ok := m[path]
			return data, ok
		}
	}

	layers, _, err := ComposeTree("nest", false, from(chainContent(MaxRemoteDepth)))
	if err != nil {
		t.Fatalf("ComposeTree err = %v, want a chain at the cap to compose", err)
	}
	if len(layers) != MaxRemoteDepth {
		t.Fatalf("layers = %d, want one per record in the chain", len(layers))
	}

	deepest := strings.Repeat("nest/", MaxRemoteDepth) + "nest"
	_, _, err = ComposeTree("nest", false, from(chainContent(MaxRemoteDepth+1)))
	if err == nil {
		t.Fatal("ComposeTree accepted a chain deeper than the cap")
	}
	for _, want := range []string{deepest, " -> ", "16"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want it to carry %q", err, want)
		}
	}
}

// A user patch written over one key of a nested remote profile wins that key
// while every other key of the remote profile survives, and the parent chain
// resolves through the patched projection.
func TestLocalPatchOverNestedProfile(t *testing.T) {
	load := useRemoteFixture(t, remoteRecordsYAML("ollama"), `profiles:
  "ollama/claude/default":
    env:
      TOKEN: local-patch
`, map[string]string{
		"ollama": `profiles:
  glm-models:
    extends: claude/default
    env:
      HOST: remote-host
remotes:
  claude:
    url: https://example.com/ollama/claude.yaml
`,
		"ollama/claude": `profiles:
  default:
    env:
      MODEL: remote-model
      TOKEN: remote-token
`,
	})
	cfg := load(true)
	if len(cfg.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none", cfg.Warnings)
	}

	r, err := viewOf(cfg).Resolve([]string{"ollama/claude/default"})
	if err != nil {
		t.Fatalf("ResolveProfile err = %v", err)
	}
	if r.Env["TOKEN"] != "local-patch" {
		t.Fatalf("TOKEN = %q, want the local patch to win its key", r.Env["TOKEN"])
	}
	if r.Env["MODEL"] != "remote-model" {
		t.Fatalf("MODEL = %q, want the untouched remote key to survive", r.Env["MODEL"])
	}
	if got := r.Sources["TOKEN"].Layer; got != LayerLocal {
		t.Fatalf("TOKEN source layer = %q, want %q", got, LayerLocal)
	}
	if got := r.Sources["MODEL"].Layer; got != "remote:ollama/claude" {
		t.Fatalf("MODEL source layer = %q, want the nested record", got)
	}

	r, err = viewOf(cfg).Resolve([]string{"ollama/glm-models"})
	if err != nil {
		t.Fatalf("ResolveProfile(err) = %v", err)
	}
	if r.Env["TOKEN"] != "local-patch" || r.Env["MODEL"] != "remote-model" || r.Env["HOST"] != "remote-host" {
		t.Fatalf("env = %v, want the patch and the remote values through the chain", r.Env)
	}
}

// A v0.11-era flat record keeps loading exactly as it did: composition changes
// how subtrees are walked, nothing about a record with no declared children.
func TestLoadMergedFlatRecordsUntouched(t *testing.T) {
	load := useRemoteFixture(t, remoteRecordsYAML("llm"), "", map[string]string{
		"llm": `profiles:
  base:
    env:
      K: v
  child:
    extends: base
    env:
      K2: v2
`,
	})
	cfg := load(false)
	if got, want := slices.Sorted(maps.Keys(flat(cfg).Profiles)), []string{"llm/base", "llm/child"}; !slices.Equal(got, want) {
		t.Fatalf("profiles = %v, want %v", got, want)
	}
	if got, want := flat(cfg).Profiles["llm/child"].Extends, (Extends{"llm/base"}); !slices.Equal(got, want) {
		t.Fatalf("llm/child extends = %v, want %v", got, want)
	}
	if got := cfg.Layer("llm/base"); got != "remote:llm" {
		t.Fatalf("llm/base layer = %q, want %q", got, "remote:llm")
	}
	if len(cfg.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none", cfg.Warnings)
	}
	r, err := viewOf(cfg).Resolve([]string{"llm/child"})
	if err != nil {
		t.Fatalf("ResolveProfile err = %v", err)
	}
	if got, want := r.Chain, []string{"llm/child", "llm/base"}; !slices.Equal(got, want) {
		t.Fatalf("chain = %v, want %v", got, want)
	}
	if got := r.Sources["K"].Layer; got != "remote:llm" {
		t.Fatalf("K source layer = %q, want %q", got, "remote:llm")
	}
}

// Two bare-name remotes defining one profile name fold in sorted record order,
// so the merged view is the same on every run and every machine. The winner is
// never silent: the load reports the collision, since the losing record's
// version of that profile is unreachable.
func TestNoPrefixFoldDeterminism(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	remotes := filepath.Join(xdg, "enver", "remotes")
	if err := os.MkdirAll(remotes, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(xdg, "enver"), 0o755); err != nil {
		t.Fatal(err)
	}
	record := "remotes:\n" +
		"  zeta:\n    url: https://example.com/zeta.yaml\n    no_prefix: true\n" +
		"  alpha:\n    url: https://example.com/alpha.yaml\n    no_prefix: true\n"
	if err := os.WriteFile(filepath.Join(xdg, "enver", "config.yaml"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"alpha": "from-alpha", "zeta": "from-zeta"} {
		body := "profiles:\n  base:\n    env:\n      K: " + value + "\n"
		if err := os.WriteFile(filepath.Join(remotes, name+".yaml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		// A matching sidecar keeps the fixture to one warning: the collision.
		if err := WriteRemoteState(store.DefaultRemotes(), name, RemoteState{URL: "https://example.com/" + name + ".yaml", SHA256: RemoteChecksum([]byte(body))}); err != nil {
			t.Fatal(err)
		}
	}

	for range 16 {
		cfg, err := LoadStack("", false, "")
		if err != nil {
			t.Fatalf("LoadMerged err = %v", err)
		}
		if got, want := flat(cfg).Profiles["base"].Env["K"], "from-zeta"; got != want {
			t.Fatalf("base.K = %q, want %q (the later record in sorted order wins)", got, want)
		}
		// The layer is the winning record, so provenance names what actually
		// supplied the value rather than merely "a remote".
		if got, want := cfg.Layer("base"), "remote:zeta"; got != want {
			t.Fatalf("base layer = %q, want %q", got, want)
		}
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the collision", cfg.Warnings)
		}
		for _, want := range []string{`"zeta"`, `"alpha"`, `"base"`, "sorted", "wins"} {
			if !strings.Contains(cfg.Warnings[0].Text, want) {
				t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, want)
			}
		}
		if !cfg.Warnings[0].Hint.IsZero() {
			t.Fatalf("next step = %+v, want none: which record wins is all the advisory has to say", cfg.Warnings[0].Hint)
		}
	}
}

// The orphan check sees the whole stored tree: an entry on disk is legitimate
// only when a declared record reaches it through stored declarations, so an
// undeclared child, a stray sidecar and a subtree left behind by a renamed
// record are all named by path — the subtree once, by its root, since the root
// alone tells the story.
func TestOrphanWarningsRecurse(t *testing.T) {
	t.Run("an undeclared child is named by path", func(t *testing.T) {
		load := useRemoteFixture(t, remoteRecordsYAML("ollama"), "", map[string]string{
			"ollama": `profiles:
  glm-models:
    env:
      HOST: h
remotes:
  claude:
    url: https://example.com/ollama/claude.yaml
`,
			"ollama/claude": `profiles:
  default:
    env:
      MODEL: m
`,
			"ollama/ghost": `profiles:
  ghost:
    env:
      K: v
`,
		})
		cfg := load(false)
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the ghost orphan", cfg.Warnings)
		}
		for _, want := range []string{`"ollama/ghost"`, "no record declaring it", "its profiles are not loaded"} {
			if !strings.Contains(cfg.Warnings[0].Text, want) {
				t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, want)
			}
		}
		// Nothing to run: the step names the files to remove or the record to
		// declare, so it is a sentence. Both files of the record are named, so
		// following the step ends the advisory.
		rs := store.DefaultRemotes()
		wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Text: "remove " + rs.StatePath("ollama/ghost") + ", " + rs.ContentPath("ollama/ghost") + " or register the record"})
	})

	t.Run("a tree orphaned by a renamed key is reported whole", func(t *testing.T) {
		load := useRemoteFixture(t, remoteRecordsYAML("llm"), "", map[string]string{
			"ollama": `profiles:
  glm-models:
    env:
      HOST: h
remotes:
  claude:
    url: https://example.com/ollama/claude.yaml
`,
			"ollama/claude": `profiles:
  default:
    env:
      MODEL: m
`,
		})
		cfg := load(false)
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want one warning for the whole orphaned tree", cfg.Warnings)
		}
		w := cfg.Warnings[0]
		for _, want := range []string{`"ollama"`, "no record declaring it", "whole subtree is orphaned"} {
			if !strings.Contains(w.Text, want) {
				t.Fatalf("warning %q does not mention %q", w.Text, want)
			}
		}
		if strings.Contains(w.Text, "ollama/claude") {
			t.Fatalf("warning %q itemizes the tree contents; the root tells the story", w.Text)
		}
		// The record left a directory and, beside it, its own two files: the
		// step names all three, so following it ends the advisory.
		rs := store.DefaultRemotes()
		wantStep(t, w.Hint, apperr.Hint{Text: "remove " + filepath.Join(rs.Root(), "ollama") + ", " + rs.StatePath("ollama") + ", " + rs.ContentPath("ollama") + " or register the record"})
	})

	t.Run("a sidecar outliving its record is named too", func(t *testing.T) {
		load := useRemoteFixture(t, remoteRecordsYAML("ollama"), "", map[string]string{
			"ollama": `profiles:
  glm-models:
    env:
      HOST: h
`,
		})
		if err := WriteRemoteState(store.DefaultRemotes(), "legacy", RemoteState{URL: remoteContentSource("legacy")}); err != nil {
			t.Fatal(err)
		}
		cfg := load(false)
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the stray sidecar", cfg.Warnings)
		}
		for _, want := range []string{`"legacy"`, "no record declaring it"} {
			if !strings.Contains(cfg.Warnings[0].Text, want) {
				t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, want)
			}
		}
		// One file is on disk, so the step names that one.
		wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Text: "remove " + store.DefaultRemotes().StatePath("legacy") + " or register the record"})
	})
}

// The divergence check recurses through stored declarations: each child's
// sidecar is compared against the declaration its parent's stored content
// carries, with the warning naming the child by path and the re-pull hint
// naming the subtree root pull fetches.
func TestDivergenceRecursesIntoChildren(t *testing.T) {
	declaredChildFixture := func(t *testing.T, parentRemotes string) func(bool) StackView {
		t.Helper()
		return useRemoteFixture(t, remoteRecordsYAML("ollama"), "", map[string]string{
			"ollama": `profiles:
  glm-models:
    env:
      HOST: h
` + parentRemotes,
			"ollama/claude": `profiles:
  default:
    env:
      MODEL: m
`,
		})
	}

	t.Run("a child re-declared at another URL is named by path", func(t *testing.T) {
		cfg := declaredChildFixture(t, "remotes:\n  claude:\n    url: https://example.com/claude-v2.yaml\n")(false)
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the child divergence", cfg.Warnings)
		}
		for _, want := range []string{
			`"ollama/claude"`,
			remoteContentSource("ollama/claude"),
			"https://example.com/claude-v2.yaml",
		} {
			if !strings.Contains(cfg.Warnings[0].Text, want) {
				t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, want)
			}
		}
		wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"ollama"}}})
	})

	t.Run("a child re-pinned at another ref is named by path", func(t *testing.T) {
		load := declaredChildFixture(t, "remotes:\n  claude:\n    url: "+remoteContentSource("ollama/claude")+"\n    ref: v2\n")
		if err := WriteRemoteState(store.DefaultRemotes(), "ollama/claude", RemoteState{URL: remoteContentSource("ollama/claude"), Ref: "v1"}); err != nil {
			t.Fatal(err)
		}
		cfg := load(false)
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the child divergence", cfg.Warnings)
		}
		for _, want := range []string{`"ollama/claude"`, "at ref v1", "at ref v2"} {
			if !strings.Contains(cfg.Warnings[0].Text, want) {
				t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, want)
			}
		}
		wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"ollama"}}})
	})

	t.Run("an unpinned child reports the commit its content came from", func(t *testing.T) {
		load := declaredChildFixture(t, "remotes:\n  claude:\n    url: https://example.com/claude-fresh.yaml\n")
		if err := WriteRemoteState(store.DefaultRemotes(), "ollama/claude", RemoteState{URL: remoteContentSource("ollama/claude"), Commit: "9f2c1ab"}); err != nil {
			t.Fatal(err)
		}
		cfg := load(false)
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the child divergence", cfg.Warnings)
		}
		for _, want := range []string{`"ollama/claude"`, "pins no ref", "9f2c1ab"} {
			if !strings.Contains(cfg.Warnings[0].Text, want) {
				t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, want)
			}
		}
		wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"ollama"}}})
	})

	t.Run("a child with no sidecar asks for a re-pull", func(t *testing.T) {
		load := declaredChildFixture(t, "remotes:\n  claude:\n    url: "+remoteContentSource("ollama/claude")+"\n")
		if err := os.Remove(store.DefaultRemotes().StatePath("ollama/claude")); err != nil {
			t.Fatal(err)
		}
		cfg := load(false)
		if len(cfg.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly the missing-sidecar advisory", cfg.Warnings)
		}
		for _, want := range []string{`"ollama/claude"`, "no pull state to compare", remoteContentSource("ollama/claude")} {
			if !strings.Contains(cfg.Warnings[0].Text, want) {
				t.Fatalf("warning %q does not mention %q", cfg.Warnings[0].Text, want)
			}
		}
		wantStep(t, cfg.Warnings[0].Hint, apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"ollama"}}})
	})
}

func TestRemoteUninspectableParentDoesNotOrphanChild(t *testing.T) {
	for _, damage := range []string{"missing state", "pending", "mismatch"} {
		t.Run(damage, func(t *testing.T) {
			load := useRemoteFixture(t, remoteRecordsYAML("root"), "", map[string]string{"root": "remotes:\n  child:\n    url: " + remoteContentSource("root/child") + "\n", "root/child": "profiles:\n  p:\n    env:\n      K: ok\n"})
			rs := store.DefaultRemotes()
			if load(false).Layer("root/child/p") == "" {
				t.Fatal("missing fixture child")
			}
			var err error
			switch damage {
			case "missing state":
				err = os.Remove(rs.StatePath("root"))
			case "pending":
				err = BeginRemoteWrite(rs, "root")
			case "mismatch":
				err = WriteRemoteContent(rs, "root", []byte("profiles: {}\n"))
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg := load(false)
			if cfg.Layer("root/child/p") != "" {
				t.Error("read through unverifiable parent")
			}
			if len(cfg.Warnings) != 1 || cfg.Warnings[0].Hint.Run == nil || cfg.Warnings[0].Hint.Run.Verb != "pull" {
				t.Error("expected only parent repair advice, not orphan removal")
			}
		})
	}
}

func TestDivergenceRedactsUnsafeSources(t *testing.T) {
	const commit = "abc123deadbeef"
	const clean = "https://example.invalid/team.yaml"
	const marker = "private-marker"
	rs := store.Remotes{Dir: t.TempDir()}
	if err := WriteRemoteState(rs, "team", RemoteState{URL: clean, Commit: commit}); err != nil {
		t.Fatal(err)
	}
	warnings := stateDivergenceWarning(rs, "team", RemoteRecord{URL: "https://example.invalid/other.yaml"}, "team")
	if len(warnings) != 1 || !strings.Contains(warnings[0].Text, commit) {
		t.Fatal("missing safe commit")
	}
	for kind, raw := range map[string]string{
		"userinfo":  "https://" + marker + "@example.invalid/a.yaml",
		"query":     clean + "?signature=" + marker,
		"fragment":  clean + "#" + marker,
		"malformed": "https://example.invalid/%zz/" + marker,
	} {
		t.Run(kind, func(t *testing.T) {
			rs := store.Remotes{Dir: t.TempDir()}
			for _, tc := range []struct{ declared, stored string }{{clean, raw}, {raw, clean}, {raw, ""}} {
				if err := WriteRemoteState(rs, "team", RemoteState{URL: tc.stored, Commit: commit}); err != nil {
					t.Fatal("cache fixture failed")
				}
				warnings := stateDivergenceWarning(rs, "team", RemoteRecord{URL: tc.declared}, "team")
				if len(warnings) != 1 || !strings.Contains(warnings[0].Text, "[redacted]") || strings.Contains(warnings[0].Text+warnings[0].Hint.Text, marker) {
					t.Fatal("unsafe source not redacted in advisory")
				}
				if tc.stored != clean && strings.Contains(warnings[0].Text+warnings[0].Hint.Text, commit) {
					t.Fatal("commit visibility does not match stored source")
				}
				if tc.declared == clean && !strings.Contains(warnings[0].Text, clean) {
					t.Fatal("clean declaration lost")
				}
			}
		})
	}
}

func TestRemoteSourceLabelGitHubSlashes(t *testing.T) {
	const raw = "https://raw.githubusercontent.com/team/repo/refs/heads/release/next/enver.yaml"
	const ref = "refs/heads/release/next"
	if label, ok := RemoteSourceLabel(raw, ref); !ok || label != raw+" at ref "+ref {
		t.Fatal("safe ref redacted")
	}
	for _, bad := range []string{"release/next", "refs/heads/../next", ref + "\n", ref + "?x"} {
		if _, safe := RemoteSourceLabel(raw, bad); safe {
			t.Fatal("accepted unsafe or mismatched ref")
		}
	}
}

func TestRemoteStateRevisionEvidence(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rs := store.DefaultRemotes()
	const sha = "1111111111111111111111111111111111111111"
	for _, tc := range []struct{ name, url, ref, want string }{
		{"old pin", "https://raw.githubusercontent.com/u/r/" + sha + "/enver.yaml", sha, ""},
		{"old named ref", "https://raw.githubusercontent.com/u/r/stable/enver.yaml", "stable", ""},
		{"old HEAD", "https://raw.githubusercontent.com/u/r/HEAD/enver.yaml", "HEAD", ""},
		{"gist", "https://gist.githubusercontent.com/u/id/raw/" + sha + "/enver.yaml", sha, sha},
		{"literal", "https://example.com/enver.yaml", "HEAD", sha},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := RemoteState{URL: tc.url, Ref: tc.ref, Commit: sha}
			for range 2 {
				if err := WriteRemoteState(rs, "presets", st); err != nil {
					t.Fatal(err)
				}
				var ok bool
				st, ok = ReadRemoteState(rs, "presets")
				if !ok || st.Commit != tc.want || st.RevisionVerified {
					t.Fatal("metadata write changed revision trust")
				}
			}
		})
	}
}

func TestDivergenceSavedSourceForm(t *testing.T) {
	const raw = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	for _, tc := range []struct{ form, declared, before, after string }{
		{"https", "github:team/repo", "[https]", "[github]"},
		{"github", raw, "[github]", "[https]"},
		{"private-marker", raw, "[unknown]", "[https]"},
	} {
		rs := store.Remotes{Dir: t.TempDir()}
		if err := WriteRemoteState(rs, "team", RemoteState{URL: raw, Ref: "stable", SourceForm: tc.form}); err != nil {
			t.Fatal(err)
		}
		warnings := stateDivergenceWarning(rs, "team", RemoteRecord{URL: tc.declared, Ref: "stable"}, "team")
		if len(warnings) != 1 {
			t.Fatal("missing warning")
		}
		before, after, ok := strings.Cut(warnings[0].Text, "but the record")
		if !ok || !strings.Contains(before, tc.before) || !strings.Contains(after, tc.after) || strings.Contains(warnings[0].Text, "private-marker") {
			t.Error("warning must safely distinguish old and new forms")
		}
	}
}

func TestBeginRemoteRenameSplitSpelling(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	var meta RemoteMetadata
	meta.TagURL, meta.TagRef = "https://example.com/team.yaml", "stable"
	if err := WriteRemoteMetadata(rs, "team", meta); err != nil {
		t.Fatal(err)
	}
	meta.RenameDigest = "owner"
	// A missing parent makes even transient staging at the old location observable.
	if err := BeginRemoteRename(rs, "old/team", "team", "owner", meta); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(rs.Root(), "old")); !os.IsNotExist(err) {
		t.Fatal("created a second staging location for existing metadata")
	}
	got, err := ReadRemoteMetadata(rs, "team")
	if err != nil || !got.TagSelected("https://example.com/team.yaml", "stable") || !RemoteRenamePending(rs, "team", "owner") {
		t.Fatal("missing selection or owner marker")
	}
}

func TestBeginRemoteRenameBlockedDestination(t *testing.T) {
	rs := store.Remotes{Dir: t.TempDir()}
	if err := os.Mkdir(rs.StatePath("team"), 0700); err != nil {
		t.Fatal(err)
	}
	if BeginRemoteRename(rs, "previous", "team", "owner", RemoteMetadata{RenameDigest: "owner"}) == nil {
		t.Fatal("wrote through blocked destination")
	}
	if _, err := os.Lstat(rs.StatePath("previous")); !os.IsNotExist(err) {
		t.Fatal("interrupted rename created competing metadata")
	}
}
