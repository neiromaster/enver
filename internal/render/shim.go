package render

import "strings"

// ShimScript returns the script that runs cmd through enver x with profile,
// bound to the absolute path of the enver binary execPath: a POSIX sh script
// on unix, a .cmd batch file on Windows. Each word is quoted for the script's
// own shell, so a space or a quote anywhere in the path, the profile or the
// command reaches enver as it stands, and the caller's arguments are passed
// through unchanged.
func ShimScript(execPath, profile, cmd string, windows bool) string {
	if windows {
		return "@echo off\r\nsetlocal DisableDelayedExpansion\r\n" +
			winCommandWord(execPath) + ` x --shim-path "%~f0" ` + winCommandWord(profile) + " -- " + winCommandWord(cmd) + " %*\r\n"
	}
	return "#!/bin/sh\nexec " + shellQuote(execPath) + ` x --shim-path "$0" ` + shellQuote(profile) + " -- " + shellQuote(cmd) + " \"$@\"\n"
}

// winCommandWord spells one word inside a batch file's double quotes. A
// percent sign is doubled so batch reads it as a literal rather than an
// expansion; cmd has no escape for a quote inside a quoted word, and a
// Windows path cannot hold one.
func winCommandWord(word string) string {
	return `"` + strings.ReplaceAll(word, "%", "%%") + `"`
}
