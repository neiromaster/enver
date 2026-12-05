package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestEveryCommandHasGroupAndExamples pins the help layout: each subcommand
// sits in a root-help group and shows two to four example invocations, and
// no help-table entry names a command that does not exist.
func TestEveryCommandHasGroupAndExamples(t *testing.T) {
	en := newCLI()
	seen := map[string]bool{}
	for _, c := range en.rootCmd.Commands() {
		if c.Name() == "help" || c.Hidden {
			continue
		}
		seen[c.Name()] = true
		if c.GroupID == "" {
			t.Errorf("%s has no help group", c.Name())
		}
		n := strings.Count(c.Example, "\n") + 1
		if c.Example == "" || n < 2 || n > 4 {
			t.Errorf("%s has %d example lines, want 2-4:\n%s", c.Name(), n, c.Example)
		}
	}
	for name := range commandHelp {
		if !seen[name] {
			t.Errorf("help table names %q, which is not a command", name)
		}
	}
}

// TestSubcommandUsageFoldsGlobalFlags pins that a subcommand's usage lists
// only its own flags and points at the root help for the global ones.
func TestSubcommandUsageFoldsGlobalFlags(t *testing.T) {
	en := newCLI()
	var out bytes.Buffer
	en.showCmd.SetOut(&out)
	t.Cleanup(func() { en.showCmd.SetOut(nil) })
	if err := en.showCmd.Usage(); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, `Global flags: see "enver --help"`) || strings.Contains(got, "--no-local") {
		t.Fatalf("show usage must fold the global flags:\n%s", got)
	}
	if !strings.Contains(got, "Examples:\n  enver show work") {
		t.Fatalf("show usage must list its examples:\n%s", got)
	}
}

// TestRootHelpGroupsCommands pins the grouped root listing in place of the
// hand-written command list the long description used to carry.
func TestRootHelpGroupsCommands(t *testing.T) {
	en := newCLI()
	var out bytes.Buffer
	en.rootCmd.SetOut(&out)
	t.Cleanup(func() { en.rootCmd.SetOut(nil) })
	if err := en.rootCmd.Help(); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"Run:\n", "Profiles:\n", "Remotes:\n", "Secrets:\n", "Other:\n", "--no-local"} {
		if !strings.Contains(got, want) {
			t.Errorf("root help lacks %q", want)
		}
	}
	if strings.Contains(got, "Additional Commands:") || strings.Contains(got, "enver x [profiles...] -- <command>    run") {
		t.Errorf("root help still lists ungrouped or hand-written commands:\n%s", got)
	}
}

func TestAliasesResolve(t *testing.T) {
	en := newCLI()
	for alias, want := range map[string]string{"run": "x", "ls": "list", "rm": "remove", "mv": "rename", "cp": "duplicate"} {
		c, _, err := en.rootCmd.Find([]string{alias})
		if err != nil || c.Name() != want {
			t.Errorf("%s resolves to %v (%v), want %s", alias, c.Name(), err, want)
		}
	}
}
