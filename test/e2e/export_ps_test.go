package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExportPowerShellCurlyQuotesStayData runs the export through a real
// PowerShell engine: values carrying each typographic single quote must come
// back byte-for-byte and never execute. The comparison happens inside
// PowerShell against values built from char codes, so console encoding cannot
// muddy the result.
func TestExportPowerShellCurlyQuotesStayData(t *testing.T) {
	s := newSandbox(t)
	s.writeLocal("profiles:\n  p:\n    env:\n" +
		"      V0: \"a'; Write-Output PWNED; '\"\n" +
		"      V1: \"a\u2018; Write-Output PWNED; \u2018\"\n" +
		"      V2: \"a\u2019; Write-Output PWNED; \u2019\"\n" +
		"      V3: \"a\u201a; Write-Output PWNED; \u201a\"\n" +
		"      V4: \"a\u201b; Write-Output PWNED; \u201b\"\n")
	r := s.run("export", "--format", "powershell", "p")
	if r.ExitCode != 0 {
		t.Fatalf("export failed: %s", r.Stderr)
	}
	forEachPowerShellEngine(t, func(t *testing.T, engine, dir string) {
		// A UTF-8 BOM makes both pwsh and Windows PowerShell read the file as
		// UTF-8; stdin would go through the console code page.
		script := filepath.Join(dir, "env.ps1")
		if err := os.WriteFile(script, []byte("\uFEFF"+r.Stdout), 0o600); err != nil {
			t.Fatal(err)
		}
		// The check lives in a file too: "-Command -" runs stdin line by
		// line, so a multi-line block fed that way never executes.
		check := filepath.Join(dir, "check.ps1")
		body := ". '" + script + "'\n" +
			"$codes = @(0x27, 0x2018, 0x2019, 0x201A, 0x201B)\n" +
			"for ($i = 0; $i -lt 5; $i++) {\n" +
			"  $q = [string][char]$codes[$i]\n" +
			"  $want = 'a' + $q + '; Write-Output PWNED; ' + $q\n" +
			"  $got = [Environment]::GetEnvironmentVariable('V' + $i)\n" +
			"  if ($got -ceq $want) { \"OK$i\" } else { \"MISMATCH$i\" }\n" +
			"}\n"
		if err := os.WriteFile(check, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runPowerShell(t, engine, "", ". '"+check+"'\n", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.TrimSpace(line) == "PWNED" {
				t.Fatalf("an exported value executed code:\n%s", out)
			}
		}
		for i := range 5 {
			if !strings.Contains(out, "OK"+string(rune('0'+i))) {
				t.Fatalf("V%d did not round-trip:\n%s", i, out)
			}
		}
	})
}
