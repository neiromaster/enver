package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const unverified = "signature not verified (install gh or cosign to verify)"

func TestInstallerAssets(t *testing.T) {
	var cfg struct {
		Release struct {
			Extra []struct {
				Glob string `yaml:"glob"`
			} `yaml:"extra_files"`
		} `yaml:"release"`
	}
	if err := yaml.Unmarshal([]byte(readFileString(t, filepath.Join(repoRoot(), ".goreleaser.yml"))), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"install.sh", "install.ps1"} {
		found := false
		for _, f := range cfg.Release.Extra {
			if f.Glob == "scripts/"+name {
				found = true
			}
		}
		if !found {
			t.Errorf("release lacks %s", name)
		}
	}
}

func TestInstallerPowerShellVerification(t *testing.T) {
	forEachPowerShellEngine(t, func(t *testing.T, engine, dir string) {
		snippet := `& {
 $env:PATH = ''
 if (Test-EnverUpgrade 'enver version 1.2.3 (commit)' 'v1.2.3') {throw 'unnecessary update'}
 if (-not (Test-EnverUpgrade 'enver version 1.2.3-beta.1' 'v1.2.3')) {throw 'ignored upgrade'}
 try { Test-EnverUpgrade 'enver version 1.10.0-beta.1' 'v1.2.3' } catch { Write-Host 'blocked downgrade' }
 $zip = 'archive.zip'
 $sums = 'checksums.txt'
 function Invoke-WebRequest { param($Uri,$OutFile) Write-Host "fetch $Uri" }
 function Verify { Assert-EnverRelease -Tag 'v1.2.3' -ArchivePath $zip -Checksums $sums }
 Verify
 function cosign { $global:LASTEXITCODE=0; Write-Host "cosign $args" }
 Verify
 function cosign { $global:LASTEXITCODE=1 }
 try { Verify } catch { Write-Host 'cosign failed' }
 function gh { $global:LASTEXITCODE=1; Write-Host "gh $args" }
 try { Verify } catch { Write-Host 'gh failed' }
 function gh { $global:LASTEXITCODE=0; Write-Host "gh $args" }
 Verify
 Write-Host 'verified'
}

`
		out := runInstallSnippet(t, engine, "", snippet)
		for _, s := range []string{
			"cosign failed",
			"blocked downgrade", unverified,
			"fetch https://github.com/neiromaster/enver/releases/download/v1.2.3/checksums.txt.sigstore.json",
			"cosign verify-blob",
			"--certificate-identity https://github.com/neiromaster/enver/.github/workflows/release.yml@refs/tags/v1.2.3",
			"--certificate-oidc-issuer https://token.actions.githubusercontent.com",
			"gh attestation verify archive.zip -R neiromaster/enver",
			"--source-ref refs/tags/v1.2.3",
			"--signer-workflow neiromaster/enver/.github/workflows/release.yml",
			"gh failed",
			"verified",
		} {
			if !strings.Contains(out, s) {
				t.Fatalf("missing %q in %s", s, out)
			}
		}
		if strings.Count(out, "cosign verify-blob") != 1 || strings.Count(out, "gh attestation verify") != 2 {
			t.Fatalf("unexpected fallback: %s", out)
		}
	})
}

func TestInstallerPowerShellStopsBeforeInstall(t *testing.T) {
	forEachPowerShellEngine(t, func(t *testing.T, engine, dir string) {
		snippet := `& {
 $env:TEMP = ` + psQuote(dir) + `
 $env:PROCESSOR_ARCHITECTURE = 'AMD64'
 $env:ENVER_INSTALL_DIR = $env:TEMP
 $Version = 'v1.2.3'
 function Invoke-WebRequest { param($Uri,$OutFile) Set-Content -LiteralPath $OutFile -Value 'abc  enver_1.2.3_windows_amd64.zip' }
 function Get-FileHash { return @{Hash='abc'} }
 function gh { Write-Host 'denied'; $global:LASTEXITCODE=1 }
 function Expand-Archive { throw 'extraction started' }
 try { Invoke-EnverInstall } catch { Write-Host "stopped: $_" }
}

`
		out := runInstallSnippet(t, engine, "", snippet)
		if !strings.Contains(out, "denied") || !strings.Contains(out, "stopped:") || strings.Contains(out, "extraction started") {
			t.Fatal(out)
		}
		if _, err := os.Stat(filepath.Join(dir, "enver.exe")); !os.IsNotExist(err) {
			t.Fatal("installed unverified executable")
		}
	})
}
