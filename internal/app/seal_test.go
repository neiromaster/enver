package app

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
)

type sealFixture struct {
	dir    string
	source string
	opts   Options
}

// newSealFixture isolates the global config and points --file at team.yaml in
// a temp dir, with the file's own store redirected the way applyFile does.
func newSealFixture(t *testing.T, source string) *sealFixture {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	source0 := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(source0, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	return &sealFixture{dir: dir, source: source0, opts: Options{FilePath: source0}}
}

func (f *sealFixture) store(t *testing.T, name, body string) {
	t.Helper()
	if err := config.WriteRemoteContent(store.FileRemotes(f.source), name, []byte(body)); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(f.source)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.FileRemotes(f.source), name, config.RemoteState{URL: cfg.Remotes[name].URL, SHA256: config.RemoteChecksum([]byte(body))}); err != nil {
		t.Fatal(err)
	}
}

const sealLLM = "profiles:\n  base:\n    env:\n      OTHER: keep\n"

// The two refusals of seal state the fact alone. The record that was never
// pulled has a command for its next step: the pull of the file being sealed,
// which the shell spells with the flags of the session.
func TestSealRefusesUnpulledRecord(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  team/base:\n    env:\n      K: v\n")
	_, err := Seal(f.opts, filepath.Join(f.dir, "sealed.yaml"), false)
	if err == nil || err.Error() != `cannot seal `+f.source+`: no pulled content for "llm"` {
		t.Fatalf("err = %v, want the unpulled refusal", err)
	}
	step, has := apperr.HintOf(err)
	if !has || step.Run == nil || step.Run.Verb != "pull" || len(step.Run.Args) != 0 {
		t.Fatalf("next step = %+v (found %v), want enver pull, spelled with the --file of the session", step, has)
	}
	f.store(t, "llm", sealLLM)
	if _, err := Seal(f.opts, filepath.Join(f.dir, "sealed.yaml"), false); err != nil {
		t.Fatalf("with the record pulled: %v", err)
	}
}

func TestSealRefusesExistingTargetWithoutForce(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\n")
	f.store(t, "llm", sealLLM)
	out := filepath.Join(f.dir, "sealed.yaml")
	if err := os.WriteFile(out, []byte("profiles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Seal(f.opts, out, false)
	// The step is a flag and what it costs, so it is a sentence.
	if err == nil || err.Error() != out+" exists" {
		t.Fatalf("err = %v, want the overwrite refusal", err)
	}
	step, has := apperr.HintOf(err)
	if !has || step.Run != nil || step.Text != "pass --force to overwrite it, which discards hand edits" {
		t.Fatalf("next step = %+v (found %v), want the sentence", step, has)
	}
	if data, _ := os.ReadFile(out); string(data) != "profiles: {}\n" {
		t.Fatalf("the target was touched without --force:\n%s", data)
	}
	if _, err := Seal(f.opts, out, true); err != nil {
		t.Fatalf("--force must overwrite: %v", err)
	}
	if data, _ := os.ReadFile(out); !strings.Contains(string(data), "profiles:") || strings.Contains(string(data), "profiles: {}") {
		t.Fatalf("--force did not replace the target:\n%s", data)
	}
}

func TestSealRefusesOutEqualToSource(t *testing.T) {
	f := newSealFixture(t, "profiles:\n  p:\n    env:\n      K: v\n")
	if _, err := Seal(f.opts, f.source, true); err == nil || !strings.Contains(err.Error(), "--out must differ from --file") {
		t.Fatalf("err = %v, want the same-file refusal", err)
	}
	if _, err := Seal(f.opts, "", true); err == nil || !strings.Contains(err.Error(), "--out is required") {
		t.Fatalf("err = %v, want the missing --out refusal", err)
	}
	if _, err := Seal(Options{}, "x.yaml", true); err == nil || !strings.Contains(err.Error(), "seal works on one config file; pass --file") {
		t.Fatalf("err = %v, want the --file refusal", err)
	}
}

func TestSealRefusesSameFileUnderOtherNames(t *testing.T) {
	source := "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  p:\n    env:\n      K: v\n"
	f := newSealFixture(t, source)
	f.store(t, "llm", sealLLM)
	t.Run("case variant", func(t *testing.T) {
		variant := filepath.Join(f.dir, strings.ToUpper(filepath.Base(f.source)))
		if _, err := os.Stat(variant); err != nil {
			t.Skip("case-sensitive filesystem")
		}
		if _, err := Seal(f.opts, variant, true); err == nil || !strings.Contains(err.Error(), "--out must differ from --file") {
			t.Fatalf("err = %v, want the same-file refusal", err)
		}
		if data, err := os.ReadFile(f.source); err != nil || string(data) != source {
			t.Fatalf("the source was overwritten:\n%s (%v)", data, err)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(f.dir, "linked.yaml")
		if err := os.Symlink(f.source, link); err != nil {
			t.Skipf("os.Symlink: %v", err)
		}
		if _, err := Seal(f.opts, link, true); err == nil || !strings.Contains(err.Error(), "--out must differ from --file") {
			t.Fatalf("err = %v, want the same-file refusal", err)
		}
		if data, err := os.ReadFile(f.source); err != nil || string(data) != source {
			t.Fatalf("the source was overwritten:\n%s (%v)", data, err)
		}
	})
}

func TestSealRefusesDirectoryTarget(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  p:\n    env:\n      K: v\n")
	f.store(t, "llm", sealLLM)
	target := filepath.Join(f.dir, "sealed.yaml")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	before := dirNames(t, f.dir)
	for _, force := range []bool{false, true} {
		_, err := Seal(f.opts, target, force)
		if err == nil || !strings.Contains(err.Error(), "sealed.yaml is a directory; --out must name a file") {
			t.Fatalf("force=%v: err = %v, want the directory refusal", force, err)
		}
	}
	if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
		t.Fatalf("target = %v, %v; want the directory left standing", fi, err)
	}
	if after := dirNames(t, f.dir); !slices.Equal(before, after) {
		t.Fatalf("dir listing changed: before %v, after %v", before, after)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

func TestSealWritesHeaderAndSummary(t *testing.T) {
	f := newSealFixture(t, "remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\n  plain:\n    url: https://example.invalid/plain.yaml\nprofiles:\n  team/base:\n    env:\n      K: v\n")
	f.store(t, "llm", sealLLM)
	f.store(t, "plain", "profiles:\n  solo:\n    env:\n      S: \"1\"\n")
	if err := config.WriteRemoteState(store.FileRemotes(f.source), "llm", config.RemoteState{URL: "https://example.invalid/llm.yaml", Commit: "abc123"}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(f.dir, "sub", "sealed.yaml")
	line, err := Seal(f.opts, out, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "✓ sealed 3 profiles from " + f.source + " to " + out + "\n"; line != want {
		t.Fatalf("line = %q, want %q", line, want)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# sealed from team.yaml\n") {
		t.Fatalf("the header must open the file:\n%s", data)
	}
	for _, want := range []string{
		"# llm: https://example.invalid/llm.yaml (commit abc123)\n",
		"# plain: https://example.invalid/plain.yaml\n",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("header lacks %q:\n%s", want, data)
		}
	}
}

func TestSealKeepsTargetModeAndSealsEmpty(t *testing.T) {
	f := newSealFixture(t, "profiles:\n  p:\n    env:\n      K: v\n")
	out := filepath.Join(f.dir, "sealed.yaml")
	if err := os.WriteFile(out, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Seal(f.opts, out, true); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v; want the existing target's 0600 kept", fi.Mode().Perm(), err)
		}
	}
	empty := newSealFixture(t, "")
	line, err := Seal(empty.opts, filepath.Join(empty.dir, "sealed.yaml"), false)
	if err != nil || line != "✓ sealed 0 profiles from "+empty.source+" to "+filepath.Join(empty.dir, "sealed.yaml")+"\n" {
		t.Fatalf("empty view: line %q, err %v", line, err)
	}
}

func TestSealForceRejectsInputCacheAliases(t *testing.T) {
	for _, kind := range []string{"content", "state"} {
		for _, alias := range []string{"direct", "hard", "sym"} {
			t.Run(kind+alias, func(t *testing.T) {
				f := newSealFixture(t, "remotes: {team: {url: 'file:./r.yaml'}}")
				f.store(t, "team", "profiles: {p: {env: {K: v}}}")
				rs := store.FileRemotes(f.source)
				src := rs.ContentPath("team")
				if kind == "state" {
					src = rs.StatePath("team")
					if err := os.WriteFile(src, []byte("{}"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				out := filepath.Join(f.dir, "out.yaml")
				switch alias {
				case "direct":
					out = src
				case "sym":
					if err := os.Symlink(src, out); err != nil {
						t.Skip(err)
					}
				case "hard":
					if err := os.Link(src, out); err != nil {
						t.Skip(err)
					}
				}
				if _, err := Seal(f.opts, out, true); err == nil {
					t.Error("overwrote input cache alias")
				}
			})
		}
	}
}

func TestSealForcePreservesTargetOnPolicyError(t *testing.T) {
	for _, value := range []string{"$Z", "enc:v2:AAAA", "enc:v4:AAAA"} {
		f := newSealFixture(t, "remotes: {team: {url: 'file:./r.yaml'}}\nprofiles: {team/p: {env: {~Z: dummy}}}")
		f.store(t, "team", "profiles: {p: {env: {H: '"+value+"'}}}")
		out := filepath.Join(f.dir, "out.yaml")
		if err := os.WriteFile(out, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Seal(f.opts, out, true); err == nil {
			t.Fatal("unexpected seal success")
		}
		if b, err := os.ReadFile(out); err != nil || string(b) != "original" {
			t.Fatal("failed seal changed target")
		}
	}
}

func TestSealRejectsDanglingStateLink(t *testing.T) {
	for _, kind := range []string{"direct", "via-output-link"} {
		t.Run(kind, func(t *testing.T) {
			f := newSealFixture(t, "remotes: {team: {url: 'file:./r.yaml'}}")
			f.store(t, "team", sealLLM)
			state := store.FileRemotes(f.source).StatePath("team")
			if err := os.Remove(state); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(f.dir, "unrelated.yaml")
			if err := os.Symlink(target, state); err != nil {
				t.Skip(err)
			}
			out := state
			if kind == "via-output-link" {
				out = filepath.Join(f.dir, "out.yaml")
				if err := os.Symlink(state, out); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Seal(f.opts, out, true); err == nil || !strings.Contains(err.Error(), "input cache") {
				t.Error("expected refusal at the cache link")
			}
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				t.Error("seal created the cache link target")
			}
			if got, err := os.Readlink(state); err != nil || got != target {
				t.Error("seal changed the cache link")
			}
		})
	}
}

func TestSealRejectsMissingStateAliases(t *testing.T) {
	for _, kind := range []string{"parent", "dangling", "both"} {
		t.Run(kind, func(t *testing.T) {
			f := newSealFixture(t, "remotes: {team: {url: 'file:./r.yaml'}}")
			f.store(t, "team", "profiles: {p: {env: {K: v}}}")
			state := store.FileRemotes(f.source).StatePath("team")
			if err := os.Remove(state); err != nil {
				t.Fatal(err)
			}
			out := state
			if kind != "dangling" {
				alias := filepath.Join(f.dir, "alias")
				if err := os.Symlink(filepath.Dir(state), alias); err != nil {
					t.Skip(err)
				}
				out = filepath.Join(alias, filepath.Base(state))
			}
			if kind != "parent" {
				link := filepath.Join(f.dir, "out.yaml")
				if err := os.Symlink(out, link); err != nil {
					t.Skip(err)
				}
				out = link
			}
			if _, err := Seal(f.opts, out, true); err == nil || !strings.Contains(err.Error(), "input cache") {
				t.Error("missing sidecar not protected")
			}
			if _, err := os.Lstat(state); !os.IsNotExist(err) {
				t.Error("sidecar must remain absent")
			}
			// Without state there is no source identity to verify. Even an unrelated
			// output must wait for repair; it must not be mistaken for a cache alias.
			if _, err := Seal(f.opts, filepath.Join(f.dir, filepath.Base(state)), false); err == nil || !strings.Contains(err.Error(), "no pulled content") {
				t.Fatal("expected missing cache refusal")
			}
			f.store(t, "team", "profiles: {p: {env: {K: v}}}")
			if _, err := Seal(f.opts, filepath.Join(f.dir, filepath.Base(state)), false); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSealUsesComposedCacheSnapshot(t *testing.T) {
	const source = "remotes: {team: {url: https://example.invalid/team.yaml}}\nprofiles: {local: {env: {K: local}}}\n"
	const parent = "remotes: {child: {url: https://example.invalid/child.yaml}}\nprofiles: {parent: {env: {P: old}}}\n"
	const child = "profiles: {base: {env: {C: old}}}\n"
	for _, name := range []string{"team", "team/child"} {
		for _, target := range []string{"snapshot", "content", "state"} {
			t.Run(name+"/"+target, func(t *testing.T) {
				f := newSealFixture(t, source)
				rs := store.FileRemotes(f.source)
				f.store(t, "team", parent)
				writeSealChild(t, rs, child, "initial")
				if err := config.BeginRemoteWrite(rs, name); err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(f.dir, "sealed.yaml")
				want := `no pulled content for "` + name + `"`
				switch target {
				case "content":
					out = rs.ContentPath(name)
					want = "input cache"
				case "state":
					out = rs.StatePath(name)
					want = "input cache"
				default:
					if err := os.WriteFile(out, []byte("original"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				before, err := os.ReadFile(out)
				if err != nil {
					t.Fatal(err)
				}
				repaired := false
				f.opts.Warn = func([]config.Warning) {
					if err := config.FinishRemoteWrite(rs, name); err != nil {
						t.Fatal(err)
					}
					repaired = true
				}
				_, err = Seal(f.opts, out, true)
				if !repaired || err == nil || !strings.Contains(err.Error(), want) {
					t.Error("seal accepted a repair made after composition or gave the wrong refusal")
				}
				if after, err := os.ReadFile(out); err != nil || !slices.Equal(before, after) {
					t.Error("force overwrote output or repaired cache")
				}
			})
		}
	}
	t.Run("provenance", func(t *testing.T) {
		f := newSealFixture(t, source)
		rs := store.FileRemotes(f.source)
		f.store(t, "team", parent)
		if err := config.WriteRemoteState(rs, "team", config.RemoteState{URL: "https://example.invalid/original.yaml", Commit: "old-root", SHA256: config.RemoteChecksum([]byte(parent))}); err != nil {
			t.Fatal(err)
		}
		writeSealChild(t, rs, child, "old-child")
		f.opts.Warn = func([]config.Warning) {
			replacement := strings.Replace(parent, "P: old", "P: new", 1)
			f.store(t, "team", replacement)
			if err := config.WriteRemoteState(rs, "team", config.RemoteState{URL: "https://example.invalid/team.yaml", Commit: "new-root", SHA256: config.RemoteChecksum([]byte(replacement))}); err != nil {
				t.Fatal(err)
			}
			writeSealChild(t, rs, strings.Replace(child, "C: old", "C: new", 1), "new-child")
		}
		out := filepath.Join(f.dir, "sealed.yaml")
		if _, err := Seal(f.opts, out, false); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range []string{"# team: https://example.invalid/original.yaml (commit old-root)\n", "# team/child: https://example.invalid/child.yaml (commit old-child)\n", "P: old", "C: old"} {
			if !strings.Contains(string(data), line) {
				t.Error("header and profiles must describe the originally loaded copies")
			}
		}
		if strings.Contains(string(data), "new-") {
			t.Error("seal used later provenance")
		}
	})
}

func writeSealChild(t *testing.T, rs store.Remotes, body, commit string) {
	t.Helper()
	if err := config.WriteRemoteContent(rs, "team/child", []byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "team/child", config.RemoteState{URL: "https://example.invalid/child.yaml", SHA256: config.RemoteChecksum([]byte(body)), Commit: commit}); err != nil {
		t.Fatal(err)
	}
}

func TestSealRedactsUnsafeSources(t *testing.T) {
	const commit = "abc123deadbeef"
	const sentinel = "private-marker"
	const clean = "https://example.invalid/team.yaml"
	for kind, raw := range map[string]string{
		"userinfo":       "https://" + sentinel + "@example.invalid/a.yaml",
		"password":       "https://user:" + sentinel + "@example.invalid/a.yaml",
		"query":          clean + "?signature=" + sentinel,
		"fragment":       clean + "#" + sentinel,
		"invalid-escape": "https://example.invalid/%zz/" + sentinel,
		"missing-host":   "https:///" + sentinel,
		"opaque":         "https:" + sentinel,
		"invalid-scheme": "custom://example.invalid/" + sentinel,
		"file-userinfo":  "file://" + sentinel + "@example.invalid/a.yaml",
	} {
		for _, location := range []string{"divergent-root", "matching-root", "nested"} {
			t.Run(kind+"/"+location, func(t *testing.T) {
				declared := clean
				if location == "matching-root" {
					declared = raw
				}
				f := newSealFixture(t, "remotes: {team: {url: '"+declared+"'}}\n")
				rs := store.FileRemotes(f.source)
				name := "team"
				if location == "nested" {
					name = "team/child"
					f.store(t, "team", "remotes: {child: {url: '"+raw+"'}}\n")
				}
				if err := config.WriteRemoteContent(rs, name, []byte(sealLLM)); err != nil {
					t.Fatal("cache fixture failed")
				}
				if err := config.WriteRemoteState(rs, name, config.RemoteState{URL: raw, Commit: commit, SHA256: config.RemoteChecksum([]byte(sealLLM))}); err != nil {
					t.Fatal("state fixture failed")
				}
				f.opts.Warn = func(warnings []config.Warning) {
					for _, warning := range warnings {
						if text := warning.Text + warning.Hint.Text; strings.Contains(text, sentinel) || strings.Contains(text, commit) {
							t.Error("seal advisory leaked a source")
						}
					}
				}
				out := filepath.Join(f.dir, "sealed.yaml")
				summary, err := Seal(f.opts, out, false)
				if err != nil || strings.Contains(summary, sentinel) {
					t.Fatal("expected successful seal with a redacted source")
				}
				data, err := os.ReadFile(out)
				if err != nil || strings.Contains(string(data), sentinel) || strings.Contains(string(data), commit) || !strings.Contains(string(data), "# "+name+": [redacted]\n") {
					t.Fatal("unsafe provenance in snapshot")
				}
			})
		}
	}
}

func TestSealSavedSourceForm(t *testing.T) {
	f := newSealFixture(t, "remotes: {team: {url: 'github:team/repo', ref: stable}}\n")
	rs := store.FileRemotes(f.source)
	const literal = "https://raw.githubusercontent.com/team/repo/stable/enver.yaml"
	if err := config.WriteRemoteContent(rs, "team", []byte(sealLLM)); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(rs, "team", config.RemoteState{SourceForm: "https", URL: literal, Ref: "stable", SHA256: config.RemoteChecksum([]byte(sealLLM))}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(f.dir, "sealed.yaml")
	if _, err := Seal(f.opts, out, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# team: "+literal+" at ref stable\n") {
		t.Fatal("seal misattributes literal download")
	}
}
