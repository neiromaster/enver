//go:build !linux && !darwin && !windows

package keys

// keychainAvailable reports false: this platform has no keychain the adapter
// knows how to reach.
func keychainAvailable() bool { return false }

func platformUnavailable(error) bool { return false }
