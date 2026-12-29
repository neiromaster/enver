package e2e

import (
	"strings"
	"testing"
)

func TestUpdateHelpManualInstall(t *testing.T) {
	r := newSandbox(t).run("update", "--help")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "manual download") || !strings.Contains(r.Stdout, "1 update available") {
		t.Fatalf("update help (exit %d): %s", r.ExitCode, r.Stdout)
	}
}
