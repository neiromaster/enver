//go:build unix

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerBash(t *testing.T) {
	for _, tc := range []struct {
		name, tools, current, want string
		success                    bool
	}{
		{"one-liner", "gh", "", "gh attestation verify", true},
		{"gh", "gh cosign", "1.0.0", "gh attestation verify", true},
		{"cosign", "cosign", "1.0.0", "cosign verify-blob", true},
		{"fallback", "", "1.0.0", unverified, true},
		{"reject-gh", "gh cosign", "1.0.0", "gh attestation verify", false},
		{"reject-cosign", "cosign", "1.0.0", "cosign verify-blob", false},
		{"bad-hash", "gh", "1.0.0", "checksum mismatch", false},
		{"newer", "gh", "1.10.0-beta.1", "newer", false},
		{"current", "gh", "1.2.3", "up to date", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			for _, tool := range strings.Fields("uname tr realpath mktemp rm grep head cut awk mkdir install mv sha256sum shasum chmod cat cp dirname sed sort") {
				if path, err := exec.LookPath(tool); err == nil {
					if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
						t.Fatal(err)
					}
				}
			}
			write := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/bash\n"+body+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.current != "" {
				write("enver", "echo 'enver version "+tc.current+" (commit, date)'")
			}
			write("curl", `case "$2" in
 */latest/download/install.sh) cat "$INSTALLER";;
 */latest) echo '{"tag_name":"v1.2.3"}';;
 */checksums.txt) echo "$HASH  $(cat "$HOME/name")" > "$4";;
 */checksums.txt.sigstore.json) echo bundle > "$4";;
 *.tar.gz) echo "${2##*/}" > "$HOME/name"; printf abc > "$4";;
 *) exit 40;; esac`)
			write("tar", `printf '#!/bin/bash\necho installed\n' > "$4/enver"`)
			for _, tool := range strings.Fields(tc.tools) {
				write(tool, `echo "${0##*/} $*" >&2
[[ "$CASE" != "reject-${0##*/}" ]]`)
			}
			hash := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
			if tc.name == "bad-hash" {
				hash = "wrong"
			}
			installer := filepath.Join(repoRoot(), "scripts", "install.sh")
			cmd := exec.Command("/bin/bash", installer)
			if tc.name == "one-liner" {
				const line = "curl -fsSL https://github.com/neiromaster/enver/releases/latest/download/install.sh | bash"
				readme := readFileString(t, filepath.Join(repoRoot(), "README.md"))
				if !strings.Contains(readme, "\n"+line+"\n") {
					t.Fatal("README missing standalone install command")
				}
				if err := os.Symlink("/bin/bash", filepath.Join(bin, "bash")); err != nil {
					t.Fatal(err)
				}
				cmd = exec.Command("/bin/bash", "-c", line)
			}
			cmd.Dir = dir
			cmd.Env = []string{"INSTALLER=" + installer, "HOME=" + dir, "TMPDIR=" + dir, "PATH=" + bin, "ENVER_INSTALL_DIR=" + bin, "HASH=" + hash, "CASE=" + tc.name}
			data, err := cmd.CombinedOutput()
			out := string(data)
			if (err == nil) != tc.success || !strings.Contains(out, tc.want) {
				t.Fatalf("install: %v: %s", err, out)
			}
			if strings.Contains(tc.tools, "gh") && strings.Contains(out, "cosign verify-blob") {
				t.Fatal("unexpected cosign fallback")
			}
			if tc.name == "gh" && (!strings.Contains(out, "--source-ref refs/tags/v1.2.3") || !strings.Contains(out, "--signer-workflow neiromaster/enver/.github/workflows/release.yml")) {
				t.Fatal(out)
			}
			if tc.name == "cosign" && (!strings.Contains(out, "--certificate-identity https://github.com/neiromaster/enver/.github/workflows/release.yml@refs/tags/v1.2.3") || !strings.Contains(out, "--certificate-oidc-issuer https://token.actions.githubusercontent.com")) {
				t.Fatal(out)
			}
			installed := strings.Contains(readFileString(t, filepath.Join(bin, "enver")), "echo installed")
			if installed != (tc.success && tc.name != "current") {
				t.Fatalf("installed=%v: %s", installed, out)
			}
		})
	}
}
