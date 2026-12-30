package render

import "testing"

// The script passes its invocation path so lookup can refuse the wrapper itself.
// TestShimScriptUnix pins the POSIX script: a sh shebang, exec so the child
// replaces the script's shell, the absolute binary path and the profile and
// command each single-quoted, and every argument passed through.
func TestShimScriptUnix(t *testing.T) {
	got := ShimScript("/usr/local/bin/enver", "work", "claude", false)
	want := "#!/bin/sh\nexec '/usr/local/bin/enver' x --shim-path \"$0\" 'work' -- 'claude' \"$@\"\n"
	if got != want {
		t.Fatalf("ShimScript unix:\n%q\nwant:\n%q", got, want)
	}
}

// TestShimScriptUnixQuotesSingleQuotes pins that a quote in the binary path,
// the profile or the command cannot end the single-quoted word early.
func TestShimScriptUnixQuotesSingleQuotes(t *testing.T) {
	got := ShimScript("/opt/my bin/it's/enver", "a b", "my'cmd", false)
	want := "#!/bin/sh\nexec '/opt/my bin/it'\\''s/enver' x --shim-path \"$0\" 'a b' -- 'my'\\''cmd' \"$@\"\n"
	if got != want {
		t.Fatalf("ShimScript unix with quotes:\n%q\nwant:\n%q", got, want)
	}
}

// TestShimScriptWindows pins the batch form: echo off, the quoted binary
// path, profile and command, and %* for the caller's arguments.
func TestShimScriptWindows(t *testing.T) {
	got := ShimScript(`C:\Program Files\enver\enver.exe`, "work", "claude", true)
	want := "@echo off\r\nsetlocal DisableDelayedExpansion\r\n\"C:\\Program Files\\enver\\enver.exe\" x --shim-path \"%~f0\" \"work\" -- \"claude\" %*\r\n"
	if got != want {
		t.Fatalf("ShimScript windows:\n%q\nwant:\n%q", got, want)
	}
}

// TestShimScriptWindowsEscapesPercent pins that a percent sign in the path,
// the profile or the command is doubled, so batch reads it as a literal
// instead of expanding a variable.
func TestShimScriptWindowsEscapesPercent(t *testing.T) {
	got := ShimScript(`C:\100%\enver.exe`, "50%", `echo %X%`, true)
	want := "@echo off\r\nsetlocal DisableDelayedExpansion\r\n\"C:\\100%%\\enver.exe\" x --shim-path \"%~f0\" \"50%%\" -- \"echo %%X%%\" %*\r\n"
	if got != want {
		t.Fatalf("ShimScript windows with percent signs:\n%q\nwant:\n%q", got, want)
	}
}
