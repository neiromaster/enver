package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/store"
)

func TestLoadStackFileView(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "team.yaml")
	if err := os.WriteFile(path, []byte(`default: dev
remotes: {llm: {url: "https://example.com/x.yaml"}}
profiles:
  base: {env: {A: b}}
  dev: {extends: base, env: {B: d}}
  loop: {extends: loop2}
  loop2: {extends: loop}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteRemoteContent(store.FileRemotes(path), "llm", []byte("profiles: {tool: {env: {T: r}}}\n")); err != nil {
		t.Fatal(err)
	}
	v, err := LoadStack("", false, path)
	if err != nil {
		t.Fatal(err)
	}
	if v.Default() != "dev" {
		t.Fatalf("Default = %q", v.Default())
	}
	if want := []string{"base", "dev", "llm/tool", "loop", "loop2"}; !slices.Equal(v.ProfileNames(), want) {
		t.Fatalf("ProfileNames = %v", v.ProfileNames())
	}
	if _, ok := v.Records()["llm"]; !ok {
		t.Fatalf("Records = %v", v.Records())
	}
	r, err := v.Resolve([]string{"dev", "llm/tool"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Env["A"] != "b" || r.Env["B"] != "d" || r.Env["T"] != "r" {
		t.Fatalf("env = %v", r.Env)
	}
	if r.Sources["A"] != (Source{Profile: "base", Layer: LayerFile}) || r.Sources["T"] != (Source{Profile: "llm/tool", Layer: "remote:llm"}) {
		t.Fatalf("sources = %v", r.Sources)
	}
	if !slices.Equal(r.Chain, []string{"dev", "base", "llm/tool"}) {
		t.Fatalf("chain = %v", r.Chain)
	}
	if _, err := v.Resolve([]string{"loop"}); !errors.Is(err, ErrExtendsCycle) || !strings.Contains(err.Error(), "loop -> loop2 -> loop") {
		t.Fatalf("cycle = %v", err)
	}
	if _, err := v.Resolve([]string{"bsae"}); err == nil || !strings.Contains(err.Error(), `did you mean "base"?`) {
		t.Fatalf("typo = %v", err)
	}
}
