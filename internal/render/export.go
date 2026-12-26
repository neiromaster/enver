package render

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Export writes the resolved env as shell assignments for eval. Unset keys are
// simply absent from env, so `eval "$(enver export p)"` leaves any
// shell-exported value untouched — matching what `enver x p` gives the child.
// bash emits `export K='V'`; fish emits `set -gx K 'V'`; powershell emits
// `$env:K = 'V'`. Values are always unmasked, and nothing is escaped beyond the
// quoting of the target shell: the lines are read back by a shell, not by a
// person.
func Export(w io.Writer, env map[string]string, format string) error {
	for _, k := range slices.Sorted(maps.Keys(env)) {
		v := env[k]
		var line string
		switch format {
		case "fish":
			line = fmt.Sprintf("set -gx %s %s", k, fishQuote(v))
		case "powershell":
			line = fmt.Sprintf("$env:%s = '%s'", k, psQuote(v))
		default:
			line = fmt.Sprintf("export %s=%s", k, shellQuote(v))
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// psQuote escapes a value for a PowerShell single-quoted string. PowerShell
// accepts five characters as a single quote — the apostrophe and the
// typographic quotes U+2018..U+201B — and any of them doubled stands for one
// literal. Each is doubled with itself; doubling only the apostrophe let a
// curly quote close the string early under "| iex".
func psQuote(s string) string {
	return psQuoter.Replace(s)
}

var psQuoter = strings.NewReplacer(
	"'", "''",
	"\u2018", "\u2018\u2018",
	"\u2019", "\u2019\u2019",
	"\u201a", "\u201a\u201a",
	"\u201b", "\u201b\u201b",
)

// fishQuote escapes a value for a fish single-quoted string. fish treats only
// \\ and \' as escapes inside single quotes, so both must be doubled to make
// any value round-trip (notably Windows backslash paths).
func fishQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '\'' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('\'')
	return b.String()
}
