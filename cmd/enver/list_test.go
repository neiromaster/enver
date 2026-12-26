package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
)

// TestListJSONRemoteDanglingFails pins the machine-readable contract under
// strict scoping: a profile whose extends chain cannot resolve fails the
// listing, and a remote-authored gap is no exception. The only dangling
// reference a pulled file can declare names a record inside its own remotes:
// section, so that is the gap the listing refuses on.
func TestListJSONRemoteDanglingFails(t *testing.T) {
	en := newCLI()
	t.Run("a declared-child gap fails the listing", func(t *testing.T) {
		f := en.newPullCmdFixture(t)
		writePullFile(t, f.globalPath,
			"remotes:\n  llm:\n    url: https://example.com/llm.yaml\n"+
				"profiles:\n  good:\n    env:\n      K: v\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte("profiles:\n  qwen:\n    extends: claude/default\n    env:\n      MODEL: qwen\nremotes:\n  claude:\n    url: https://example.com/claude.yaml\n")); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := en.runListJSON(t, &out)
		if err == nil || !strings.Contains(err.Error(), `profile "llm/claude/default" not found`) {
			t.Fatalf("a dangling child target must fail the JSON listing, got: %v\n%s", err, out.String())
		}
	})

	t.Run("a cycle among remote profiles still fails", func(t *testing.T) {
		f := en.newPullCmdFixture(t)
		writePullFile(t, f.globalPath,
			"remotes:\n  llm:\n    url: https://example.com/llm.yaml\n"+
				"profiles:\n  good:\n    env:\n      K: v\n")
		if err := config.WriteRemoteContent(store.DefaultRemotes(), "llm", []byte("profiles:\n  a:\n    extends: b\n  b:\n    extends: a\n")); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteRemoteState(store.DefaultRemotes(), "llm", config.RemoteState{URL: "https://example.com/llm.yaml"}); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := en.runListJSON(t, &out)
		if !errors.Is(err, config.ErrExtendsCycle) {
			t.Fatalf("a cycle is not a remote gap and must fail the listing, got: %v\n%s", err, out.String())
		}
	})
}

// runListJSON invokes the JSON listing the way a test can: RunE directly, with
// the format flag set as a caller would set it.
func (en *cli) runListJSON(t *testing.T, out io.Writer) error {
	t.Helper()
	prev := en.listFormat
	en.listFormat = "json"
	t.Cleanup(func() { en.listFormat = prev })
	cmd := &cobra.Command{}
	cmd.SetOut(out)
	return en.listCmd.RunE(cmd, nil)
}
