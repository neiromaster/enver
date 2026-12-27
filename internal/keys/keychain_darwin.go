//go:build darwin && !e2e

package keys

// keychainAvailable reports true: macOS always has a keychain to ask, and the
// read's error type decides whether it answered. The first access from a new
// binary shows the system prompt "enver wants to use your confidential
// information".
func keychainAvailable() bool { return true }

func platformUnavailable(error) bool { return false }
