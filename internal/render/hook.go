package render

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/neiromaster/enver/internal/envname"
)

// HookShells lists the shells the hook is generated for, in the order the
// unsupported-shell message names them.
var HookShells = []string{"bash", "zsh", "fish", "pwsh"}

// State variable names; none of them is exported.
const (
	hookProfileVar  = "ENVER_PROFILE"
	hookExportedVar = "ENVER_EXPORTED"
	hookSavedVar    = "ENVER_SAVED"
)

// State encoding: one string of key\x1fvalue\x1e entries. Control bytes
// cannot occur in an environment value, so they separate entries without
// escaping.
const (
	hookFieldSep = "\x1f"
	hookEntrySep = "\x1e"
)

// HookState is the state the shell carries between enver calls: the keys
// the previous use set or fenced, and the shell's own values of the keys
// enver touched, taken before the first use.
type HookState struct {
	Exported []string
	Saved    map[string]string
}

// ParseHookExported reads ENVER_EXPORTED: a space-separated key list.
func ParseHookExported(s string) []string {
	return strings.Fields(s)
}

// ParseHookSaved reads ENVER_SAVED. A malformed entry (no separator) is
// dropped: the rest of the state is still usable.
func ParseHookSaved(s string) map[string]string {
	saved := map[string]string{}
	for _, entry := range strings.Split(s, hookEntrySep) {
		if entry == "" {
			continue
		}
		key, value, ok := strings.Cut(entry, hookFieldSep)
		if !ok || key == "" {
			continue
		}
		saved[key] = value
	}
	return saved
}

type hookSavedEntry struct {
	key   string
	value string
}

// sortedHookSaved drops keys that are not identifiers, folds case variants
// together on Windows, and returns the entries sorted by key.
func sortedHookSaved(saved map[string]string) []hookSavedEntry {
	byFold := map[string]hookSavedEntry{}
	for key, value := range saved {
		if !envname.Valid(key) {
			continue
		}
		fold := envname.Fold(key)
		if _, dup := byFold[fold]; dup {
			continue
		}
		byFold[fold] = hookSavedEntry{key: key, value: value}
	}
	out := make([]hookSavedEntry, 0, len(byFold))
	for _, e := range byFold {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b hookSavedEntry) int { return strings.Compare(a.key, b.key) })
	return out
}

// validHookKeys keeps identifier-valid keys, folds duplicates, sorts them.
func validHookKeys(keys []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, key := range keys {
		if !envname.Valid(key) {
			continue
		}
		fold := envname.Fold(key)
		if seen[fold] {
			continue
		}
		seen[fold] = true
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

func encodeHookSaved(entries []hookSavedEntry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.key)
		b.WriteString(hookFieldSep)
		b.WriteString(e.value)
		b.WriteString(hookEntrySep)
	}
	return b.String()
}

// hookUsePlan is the decoded sequence of the use scenario: what to clear
// first, what to save from the shell now, what to set and fence, and what
// the new ENVER_EXPORTED holds.
type hookUsePlan struct {
	clear     []string
	base      []hookSavedEntry
	captures  []string
	envKeys   []string
	unsetKeys []string
	exported  []string
}

func planHookUse(env map[string]string, unset []string, prev HookState) hookUsePlan {
	clear := validHookKeys(prev.Exported)
	base := sortedHookSaved(prev.Saved)
	savedFold := map[string]bool{}
	for _, e := range base {
		savedFold[envname.Fold(e.key)] = true
	}
	envKeys := validHookKeys(slices.Collect(maps.Keys(env)))
	envFold := map[string]bool{}
	for _, k := range envKeys {
		envFold[envname.Fold(k)] = true
	}
	unsetKeys := make([]string, 0, len(unset))
	for _, k := range validHookKeys(unset) {
		if !envFold[envname.Fold(k)] {
			unsetKeys = append(unsetKeys, k)
		}
	}
	touched := validHookKeys(append(slices.Clone(envKeys), unsetKeys...))
	var captures []string
	for _, k := range touched {
		if !savedFold[envname.Fold(k)] {
			captures = append(captures, k)
		}
	}
	return hookUsePlan{
		clear:     clear,
		base:      base,
		captures:  captures,
		envKeys:   envKeys,
		unsetKeys: unsetKeys,
		exported:  touched,
	}
}

// HookUse writes the script that switches the shell to a profile: clear the
// previous use's keys, save the shell's current values of the keys about to
// change (keys already saved keep the value from the first use), set the
// profile's env, fence its unsets, and record the state without exporting it.
func HookUse(w io.Writer, format, label string, env map[string]string, unset []string, prev HookState) error {
	p := planHookUse(env, unset, prev)
	var lines []string
	switch format {
	case "fish":
		lines = hookUseFish(label, env, p)
	case "powershell":
		lines = hookUsePowerShell(label, env, p)
	case "bash", "zsh":
		lines = hookUseBash(label, env, p)
	default:
		return fmt.Errorf("unsupported export format %q (use bash, fish, or powershell)", format)
	}
	return writeHookLines(w, lines)
}

// HookOff writes the script that undoes a use: clear the keys the previous
// use set or fenced, put the shell's saved values back (an empty saved value
// means the key was absent and stays removed), and drop the state variables.
func HookOff(w io.Writer, format string, prev HookState) error {
	clear := validHookKeys(prev.Exported)
	saved := sortedHookSaved(prev.Saved)
	var lines []string
	switch format {
	case "fish":
		if len(clear) > 0 {
			lines = append(lines, fishErase(clear))
		}
		for _, e := range saved {
			if e.value == "" {
				lines = append(lines, fishErase([]string{e.key}))
			} else {
				lines = append(lines, "set -gx "+e.key+" "+fishQuote(e.value))
			}
		}
		lines = append(lines, fishErase([]string{hookProfileVar, hookExportedVar, hookSavedVar}))
	case "powershell":
		if len(clear) > 0 {
			lines = append(lines, psRemoveEnv(clear))
		}
		for _, e := range saved {
			if e.value == "" {
				lines = append(lines, psRemoveEnv([]string{e.key}))
			} else {
				lines = append(lines, "$env:"+e.key+" = '"+psQuote(e.value)+"'")
			}
		}
		lines = append(lines, "Remove-Variable -Name "+hookProfileVar+", "+hookExportedVar+", "+hookSavedVar+" -Scope Global -ErrorAction SilentlyContinue")
	case "bash", "zsh":
		if len(clear) > 0 {
			lines = append(lines, "unset "+strings.Join(clear, " "))
		}
		for _, e := range saved {
			if e.value == "" {
				lines = append(lines, "unset "+e.key)
			} else {
				lines = append(lines, "export "+e.key+"="+shellQuote(e.value))
			}
		}
		lines = append(lines, "unset "+hookProfileVar+" "+hookExportedVar+" "+hookSavedVar)
	default:
		return fmt.Errorf("unsupported export format %q (use bash, fish, or powershell)", format)
	}
	return writeHookLines(w, lines)
}

func hookUseBash(label string, env map[string]string, p hookUsePlan) []string {
	var lines []string
	if len(p.clear) > 0 {
		lines = append(lines, "unset "+strings.Join(p.clear, " "))
	}
	lines = append(lines, "unset "+hookProfileVar+" "+hookExportedVar+" "+hookSavedVar)
	lines = append(lines, hookSavedVar+"="+shellQuote(encodeHookSaved(p.base)))
	for _, key := range p.captures {
		lines = append(lines, fmt.Sprintf(`%s="$%s"'%s'$'\x1f'"${%s-}"$'\x1e'`, hookSavedVar, hookSavedVar, key, key))
	}
	for _, key := range p.envKeys {
		lines = append(lines, "export "+key+"="+shellQuote(env[key]))
	}
	if len(p.unsetKeys) > 0 {
		lines = append(lines, "unset "+strings.Join(p.unsetKeys, " "))
	}
	lines = append(lines, hookProfileVar+"="+shellQuote(label))
	lines = append(lines, hookExportedVar+"="+shellQuote(strings.Join(p.exported, " ")))
	// Bash allexport marks each assignment for export. Check its version array,
	// not BASH_VERSION, which zsh can inherit.
	lines = append(lines, `if [[ -n ${BASH_VERSINFO[0]-} ]]; then export -n `+hookProfileVar+" "+hookExportedVar+" "+hookSavedVar+"; fi")
	return lines
}

func hookUseFish(label string, env map[string]string, p hookUsePlan) []string {
	var lines []string
	if len(p.clear) > 0 {
		lines = append(lines, fishErase(p.clear))
	}
	lines = append(lines, fishErase([]string{hookProfileVar, hookExportedVar, hookSavedVar}))
	literal := fishQuote(encodeHookSaved(p.base))
	if len(p.captures) == 0 {
		lines = append(lines, "set -g "+hookSavedVar+" "+literal)
	} else {
		// fish splits a bare list element on whitespace, so the state is one
		// string: string join with an empty separator, captured whole.
		var parts []string
		parts = append(parts, literal)
		for _, key := range p.captures {
			parts = append(parts, fishQuote(key), `\x1f`, `"$`+key+`"`, `\x1e`)
		}
		lines = append(lines, "set -g "+hookSavedVar+` "$(string join -- '' `+strings.Join(parts, " ")+`)"`)
	}
	for _, key := range p.envKeys {
		lines = append(lines, "set -gx "+key+" "+fishQuote(env[key]))
	}
	if len(p.unsetKeys) > 0 {
		lines = append(lines, fishErase(p.unsetKeys))
	}
	lines = append(lines, "set -g "+hookProfileVar+" "+fishQuote(label))
	lines = append(lines, "set -g "+hookExportedVar+" "+fishQuote(strings.Join(p.exported, " ")))
	return lines
}

func hookUsePowerShell(label string, env map[string]string, p hookUsePlan) []string {
	var lines []string
	if len(p.clear) > 0 {
		lines = append(lines, psRemoveEnv(p.clear))
	}
	lines = append(lines, "$global:"+hookSavedVar+" = '"+psQuote(encodeHookSaved(p.base))+"'")
	for _, key := range p.captures {
		lines = append(lines, "$global:"+hookSavedVar+" = $global:"+hookSavedVar+" + '"+psQuote(key)+"' + [char]31 + [string]$env:"+key+" + [char]30")
	}
	for _, key := range p.envKeys {
		lines = append(lines, "$env:"+key+" = '"+psQuote(env[key])+"'")
	}
	if len(p.unsetKeys) > 0 {
		lines = append(lines, psRemoveEnv(p.unsetKeys))
	}
	lines = append(lines, "$global:"+hookProfileVar+" = '"+psQuote(label)+"'")
	lines = append(lines, "$global:"+hookExportedVar+" = '"+psQuote(strings.Join(p.exported, " "))+"'")
	return lines
}

// fishErase erases the global variables. A missing variable makes set -eg
// exit 4, and fish's set carries the previous status forward, so the line
// resets the status: a scenario must leave the shell at 0 on success.
func fishErase(keys []string) string {
	return "set -eg " + strings.Join(keys, " ") + "; or true"
}

func psRemoveEnv(keys []string) string {
	names := make([]string, len(keys))
	for i, key := range keys {
		names[i] = "Env:" + key
	}
	return "Remove-Item -LiteralPath " + strings.Join(names, ", ") + " -ErrorAction SilentlyContinue"
}

func writeHookLines(w io.Writer, lines []string) error {
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// HookScript returns the shell function for shell, bound to the absolute
// path of the enver binary execPath.
func HookScript(execPath, shell string) (string, error) {
	switch shell {
	case "bash", "zsh":
		return strings.Replace(hookBashTemplate, hookExecPlaceholder, shellQuote(execPath), 1), nil
	case "fish":
		return strings.Replace(hookFishTemplate, hookExecPlaceholder, fishQuote(execPath), 1), nil
	case "pwsh":
		return strings.Replace(hookPowerShellTemplate, hookExecPlaceholder, "'"+psQuote(execPath)+"'", 1), nil
	default:
		return "", fmt.Errorf("unsupported shell %q", shell)
	}
}

// Hook writes the shell function for shell to w.
func Hook(w io.Writer, execPath, shell string) error {
	script, err := HookScript(execPath, shell)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, script)
	return err
}

const hookExecPlaceholder = "@ENVER_BIN@"

const hookBashTemplate = `enver() {
  local __enver_bin=@ENVER_BIN@ __enver_out=''
  case "${1-}" in
    use)
      __enver_out="$(ENVER_EXPORTED="${ENVER_EXPORTED-}" ENVER_SAVED="${ENVER_SAVED-}" "$__enver_bin" export --hook use --format bash "${@:2}")" || return $?
      eval "$__enver_out"
      ;;
    off)
      __enver_out="$(ENVER_EXPORTED="${ENVER_EXPORTED-}" ENVER_SAVED="${ENVER_SAVED-}" "$__enver_bin" export --hook off --format bash)" || return $?
      eval "$__enver_out"
      ;;
    current)
      printf '%s\n' "${ENVER_PROFILE:-none}"
      ;;
    *)
      "$__enver_bin" "$@"
      ;;
  esac
}
`

const hookFishTemplate = `# enver shell hook
function enver
    set -l __enver_bin @ENVER_BIN@
    switch "$argv[1]"
        case use
            set -l __enver_tmp "$(mktemp)"
            ENVER_EXPORTED="$ENVER_EXPORTED" ENVER_SAVED="$ENVER_SAVED" "$__enver_bin" export --hook use --format fish $argv[2..] > "$__enver_tmp"
            set -l __enver_code $status
            if test $__enver_code -ne 0
                rm -f "$__enver_tmp"
                return $__enver_code
            end
            set -l __enver_out "$(string collect < "$__enver_tmp")"
            rm -f "$__enver_tmp"
            eval "$__enver_out"
        case off
            set -l __enver_tmp "$(mktemp)"
            ENVER_EXPORTED="$ENVER_EXPORTED" ENVER_SAVED="$ENVER_SAVED" "$__enver_bin" export --hook off --format fish > "$__enver_tmp"
            set -l __enver_code $status
            if test $__enver_code -ne 0
                rm -f "$__enver_tmp"
                return $__enver_code
            end
            set -l __enver_out "$(string collect < "$__enver_tmp")"
            rm -f "$__enver_tmp"
            eval "$__enver_out"
        case current
            if test -n "$ENVER_PROFILE"
                printf '%s\n' "$ENVER_PROFILE"
            else
                printf '%s\n' none
            end
        case '*'
            "$__enver_bin" $argv
    end
end
`

const hookPowerShellTemplate = `function enver {
    $__enverBin = @ENVER_BIN@
    $__enverArgs = @($args)
    $__enverFirst = ''
    if ($__enverArgs.Count -gt 0) { $__enverFirst = [string]$__enverArgs[0] }
    if ($__enverFirst -eq 'use' -or $__enverFirst -eq 'off') {
        $__enverRest = @()
        if ($__enverArgs.Count -gt 1) { $__enverRest = @($__enverArgs[1..($__enverArgs.Count - 1)]) }
        $__enverPrevExported = $env:ENVER_EXPORTED
        $__enverPrevSaved = $env:ENVER_SAVED
        try {
            $env:ENVER_EXPORTED = $null
            $env:ENVER_SAVED = $null
            if ($null -ne $global:ENVER_EXPORTED) { $env:ENVER_EXPORTED = [string]$global:ENVER_EXPORTED }
            if ($null -ne $global:ENVER_SAVED) { $env:ENVER_SAVED = [string]$global:ENVER_SAVED }
            $__enverOut = & $__enverBin export --hook $__enverFirst --format powershell @__enverRest
            $__enverCode = $LASTEXITCODE
        } finally {
            $env:ENVER_EXPORTED = $__enverPrevExported
            $env:ENVER_SAVED = $__enverPrevSaved
        }
        $global:LASTEXITCODE = $__enverCode
        if ($__enverCode -ne 0) { return }
        if ($null -ne $__enverOut) { Invoke-Expression ($__enverOut -join ([string][char]10)) }
        return
    }
    if ($__enverFirst -eq 'current') {
        if ($global:ENVER_PROFILE) { Write-Output $global:ENVER_PROFILE } else { Write-Output 'none' }
        return
    }
    $__enverLine = $MyInvocation.Line
    if ($__enverLine -match '(^|\s)--(\s|$)') {
        $__enverCol = $MyInvocation.OffsetInLine
        $__tokens = $null; $__errs = $null
        $__ast = [System.Management.Automation.Language.Parser]::ParseInput($__enverLine, [ref]$__tokens, [ref]$__errs)
        $__cmdAst = $__ast.Find({ param($n) $n -is [System.Management.Automation.Language.CommandAst] -and $n.Extent.StartLineNumber -eq 1 -and $n.Extent.StartColumnNumber -eq $__enverCol }, $true)
        if ($__cmdAst) {
            $__idx = -1
            for ($__i = 1; $__i -lt $__cmdAst.CommandElements.Count; $__i++) {
                $__el = $__cmdAst.CommandElements[$__i]
                if ($__el.Extent.Text -eq '--') { $__idx = $__i; break }
                if ($__el -is [System.Management.Automation.Language.VariableExpressionAst] -and $__el.Splatted) { break }
            }
            if ($__idx -ge 0) {
                $__at = $__idx - 1
                if ($__at -le $__enverArgs.Count) {
                    $__restored = @()
                    if ($__at -gt 0) { $__restored += $__enverArgs[0..($__at - 1)] }
                    $__restored += '--'
                    if ($__at -lt $__enverArgs.Count) { $__restored += $__enverArgs[$__at..($__enverArgs.Count - 1)] }
                    $__enverArgs = $__restored
                }
            }
        }
    }
    & $__enverBin @__enverArgs
}
`
