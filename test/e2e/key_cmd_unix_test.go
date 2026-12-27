//go:build unix

package e2e

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
)

// TestKeyExportOnTerminalWarns pins the guard for a key about to land in the
// scrollback: on a terminal stdout-stderr pair, export prints the warning on
// stderr and still prints the key.
func TestKeyExportOnTerminalWarns(t *testing.T) {
	s := newSandbox(t)
	keyFile := filepath.Join(t.TempDir(), "key")
	newKeyFile(t, keyFile, 5)

	screen, code := runInPTY(t, s, nil, "key", "export", "--key", keyFile)
	if code != 0 {
		t.Fatalf("key export exited %d; screen:\n%s", code, screen)
	}
	if !strings.Contains(screen, "warning: this prints the master key; redirect it to a file or a pipe") {
		t.Fatalf("export on a terminal must warn:\n%s", screen)
	}
	var rec crypto.KeyCache
	start := strings.Index(screen, "{")
	end := strings.LastIndex(screen, "}")
	if start < 0 || end < start {
		t.Fatalf("export on a terminal must still print the key:\n%s", screen)
	}
	if err := json.Unmarshal([]byte(screen[start:end+1]), &rec); err != nil || len(rec.Key) != crypto.KeySize {
		t.Fatalf("the printed key is not the key JSON: %v\n%s", err, screen)
	}
}
