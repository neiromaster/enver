package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/resolve"
	"github.com/neiromaster/enver/internal/workspace"
)

// Each row is one line of the documented exit-code table: a refusal's class
// comes from its type, through whatever context a caller wrapped it in.
func TestExitClassOfEachRefusal(t *testing.T) {
	_, shortKeyErr := crypto.DecodeKey("tooshort")
	_, absentKeyErr := keys.Resolve(keys.Options{FlagPath: filepath.Join(t.TempDir(), "absent"), Env: func(string) string { return "" }})
	dir := t.TempDir()
	_, dirErr := workspace.New(workspace.Flags{File: dir})

	broken := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(broken, []byte("profiles: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, loadErr := config.LoadFile(broken)

	const key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	keyBytes, err := crypto.DecodeKey(key)
	if err != nil {
		t.Fatal(err)
	}
	salt := make([]byte, 16)
	sealed, err := crypto.EncryptValue("s3cr3t", "TOKEN", keyBytes, salt, crypto.CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	_, otherNameErr := crypto.DecryptValue(sealed, "OTHER", keyBytes)
	_, policyErr := config.ExpandResolved(config.Resolved{
		Env:     map[string]string{"H": "k=${API}", "API": "s3cr3t"},
		Sources: map[string]config.Source{"H": {Profile: "p", Layer: "remote:llm"}, "API": {Profile: "p", Layer: "remote:llm"}},
		Marked:  map[string]bool{"API": true},
	}, nil)

	if dirErr == nil || loadErr == nil || otherNameErr == nil || policyErr == nil || shortKeyErr == nil || absentKeyErr == nil {
		t.Fatalf("a row raised no error: dir %v, load %v, otherName %v, policy %v, short %v, absent %v", dirErr, loadErr, otherNameErr, policyErr, shortKeyErr, absentKeyErr)
	}
	rows := []struct {
		row  string
		err  error
		want apperr.Code
	}{
		{"a profile no layer defines", &resolve.NotFoundError{Name: "glmm"}, apperr.Config},
		{"an extends cycle", fmt.Errorf("%w: a -> b -> a", resolve.ErrCycle), apperr.Config},
		{"an extends cycle, as the config package spells it", fmt.Errorf("%w: a -> b -> a", config.ErrExtendsCycle), apperr.Config},
		{"a value in a format this build does not read", crypto.ForeignEncError("enc:v3:"), apperr.Config},
		{"a config file that does not parse", loadErr, apperr.Config},
		{"a remote value that reads a secret", policyErr, apperr.Config},
		{"a write to an untrusted file", &config.UntrustedError{}, apperr.Config},
		{"a value the key does not open", otherNameErr, apperr.Key},
		{"no key found", fmt.Errorf("%w (encrypted: API_KEY)", app.ErrNoKey), apperr.Key},
		{"an ENVER_KEY of the wrong length", shortKeyErr, apperr.Key},
		{"a --key file that is not there", absentKeyErr, apperr.Key},
		{"a directory given as --file", dirErr, apperr.Usage},
		{"an ordinary failure", errors.New("open /x: permission denied"), apperr.General},
	}
	for _, tt := range rows {
		t.Run(tt.row, func(t *testing.T) {
			for name, err := range map[string]error{"as raised": tt.err, "in context": fmt.Errorf("cannot finish: %w", tt.err)} {
				if got := apperr.CodeOf(err); got != tt.want {
					t.Fatalf("%s: exit class = %d, want %d (err: %v)", name, got, tt.want, err)
				}
			}
		})
	}
}
