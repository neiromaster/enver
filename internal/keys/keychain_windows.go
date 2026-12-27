//go:build windows && !e2e

package keys

// keychainAvailable reports true: Windows always has the Credential Manager
// to ask, and the read's error type decides whether it answered.
func keychainAvailable() bool { return true }

func platformUnavailable(error) bool { return false }
