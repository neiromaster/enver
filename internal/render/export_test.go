package render

import (
	"bytes"
	"strings"
	"testing"
)

func TestExportBash(t *testing.T) {
	env := map[string]string{
		"API_KEY": "sk-ant-secret-1234567890",
		"QUOTE":   "it's",
	}
	var exp bytes.Buffer
	if err := Export(&exp, env, "bash"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	out := exp.String()
	if !strings.HasPrefix(strings.TrimSpace(out), "export ") {
		t.Errorf("bash export missing `export ` prefix:\n%s", out)
	}
	if !strings.Contains(out, "sk-ant-secret-1234567890") {
		t.Errorf("bash export missing unmasked value:\n%s", out)
	}
	if !strings.Contains(out, "export QUOTE='it'\\''s'") {
		t.Errorf("bash export missing shell-quoted value:\n%s", out)
	}
}

func TestExportPowerShell(t *testing.T) {
	env := map[string]string{
		"API_KEY": "sk-ant-secret-1234567890",
		"QUOTE":   "it's",
	}
	var exp bytes.Buffer
	if err := Export(&exp, env, "powershell"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	out := exp.String()
	if !strings.Contains(out, "$env:API_KEY = 'sk-ant-secret-1234567890'") {
		t.Errorf("powershell export missing $env: assignment:\n%s", out)
	}
	if !strings.Contains(out, "$env:QUOTE = 'it''s'") {
		t.Errorf("powershell export missing doubled-quote escaping:\n%s", out)
	}
}

// TestPSQuoteAllSingleQuotes pins that every character PowerShell treats as a
// single quote is doubled with itself: the apostrophe and the four typographic
// quotes U+2018..U+201B. Doubling only the apostrophe let a value close the
// string early with a curly quote and run code under "| iex".
func TestPSQuoteAllSingleQuotes(t *testing.T) {
	cases := map[string]string{
		"it's":                                "it''s",
		"a\u2018b":                            "a\u2018\u2018b",
		"a\u2019b":                            "a\u2019\u2019b",
		"a\u201ab":                            "a\u201a\u201ab",
		"a\u201bb":                            "a\u201b\u201bb",
		"\u2019\u2018'":                       "\u2019\u2019\u2018\u2018''",
		"a\u2019; Write-Output PWNED; \u2019": "a\u2019\u2019; Write-Output PWNED; \u2019\u2019",
		"\u201cdouble\u201d":                  "\u201cdouble\u201d",
	}
	for in, want := range cases {
		if got := psQuote(in); got != want {
			t.Errorf("psQuote(%q) = %q, want %q", in, got, want)
		}
	}
	var exp bytes.Buffer
	if err := Export(&exp, map[string]string{"V": "x\u2019y"}, "powershell"); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(exp.String()); got != "$env:V = 'x\u2019\u2019y'" {
		t.Errorf("powershell export = %q", got)
	}
}

func TestExportFish(t *testing.T) {
	env := map[string]string{
		"API_KEY": "sk-ant-secret-1234567890",
		"QUOTE":   "it's",
		"WINPATH": `C:\Users\gavro`,
	}
	var exp bytes.Buffer
	if err := Export(&exp, env, "fish"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	out := exp.String()
	if !strings.Contains(out, "set -gx API_KEY 'sk-ant-secret-1234567890'") {
		t.Errorf("fish export missing set -gx assignment:\n%s", out)
	}
	if !strings.Contains(out, "set -gx QUOTE 'it\\'s'") {
		t.Errorf("fish export missing backslash-quote escaping:\n%s", out)
	}
	if !strings.Contains(out, `set -gx WINPATH 'C:\\Users\\gavro'`) {
		t.Errorf("fish export must not mangle backslashes:\n%s", out)
	}
}

// TestExportOmitsUnsetKeys pins the pass-through contract: unset keys are
// simply absent from env, so eval of an export leaves any shell-exported value
// untouched — no strip lines are emitted.
func TestExportOmitsUnsetKeys(t *testing.T) {
	env := map[string]string{"API_KEY": "sk-ant-secret"}
	var out bytes.Buffer
	if err := Export(&out, env, "bash"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	s := out.String()
	if strings.Contains(s, "unset ") {
		t.Errorf("bash export must not emit strip lines:\n%s", s)
	}
	if !strings.Contains(s, "export API_KEY='sk-ant-secret'") {
		t.Errorf("bash export lost the assignment:\n%s", s)
	}
}
