package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

func TestSealCmdHelpNamesTheContract(t *testing.T) {
	en := newCLI()
	for _, want := range []string{"self-contained", "no key is needed", "enver pull --file", "discards hand edits", "validate --strict"} {
		if !strings.Contains(en.sealCmd.Long, want) {
			t.Errorf("sealCmd.Long lacks %q", want)
		}
	}
	found := false
	for _, c := range en.rootCmd.Commands() {
		found = found || c.Name() == "seal"
	}
	if !found {
		t.Error("seal is not registered on the root command")
	}
}

func TestSealCmdRun(t *testing.T) {
	en := newCLI()
	dir := chdirTemp(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Cleanup(func() { en.sealOut, en.sealForce = "", false })
	// The fixture writes pulled content with no pull state on purpose; keep its
	// load advisory out of the test log.
	prevWarnings := en.loadWarningsOut
	en.loadWarningsOut = io.Discard
	t.Cleanup(func() { en.loadWarningsOut = prevWarnings })
	if err := os.WriteFile(filepath.Join(dir, "team.yaml"), []byte("remotes:\n  llm:\n    url: https://example.invalid/llm.yaml\nprofiles:\n  team/base:\n    env:\n      K: v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(out string, force bool) (string, error) {
		t.Helper()
		var b bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&b)
		en.sealOut, en.sealForce = out, force
		err := en.sealCmd.RunE(cmd, nil)
		return b.String(), err
	}
	en.resetFile(t, "team.yaml")
	if err := en.applyGlobalFlags(); err != nil {
		t.Fatal(err)
	}
	_, err := run("", false)
	if err == nil || !strings.Contains(err.Error(), "--out is required") {
		t.Fatalf("err = %v, want the --out refusal", err)
	}
	// The step is the pull of the file being sealed, carried as a command;
	// the shell spells it with the --file of the session.
	_, err = run("sealed.yaml", false)
	if err == nil || err.Error() != `cannot seal team.yaml: no pulled content for "llm"` {
		t.Fatalf("err = %v, want the unpulled refusal through the command", err)
	}
	if step, has := apperr.HintOf(err); !has || step.Run == nil || step.Run.Verb != "pull" || len(step.Run.Args) != 0 {
		t.Fatalf("next step = %+v (found %v), want enver pull", step, has)
	}
	if err := config.WriteRemoteContent(store.FileRemotes("team.yaml"), "llm", []byte("profiles:\n  base:\n    env:\n      OTHER: keep\n")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteRemoteState(store.FileRemotes("team.yaml"), "llm", config.RemoteState{URL: "https://example.invalid/llm.yaml"}); err != nil {
		t.Fatal(err)
	}
	out, err := run("sealed.yaml", false)
	if err != nil || !strings.HasPrefix(out, "✓ sealed 2 profiles from ") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "sealed.yaml")); err != nil || !strings.Contains(string(data), "# llm: https://example.invalid/llm.yaml\n") {
		t.Fatalf("sealed file: %v\n%s", err, data)
	}
}
