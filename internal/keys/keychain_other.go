//go:build (!linux && !darwin && !windows) || e2e

package keys

// keychainAvailable reports false: this platform has no keychain the adapter
// knows how to reach. A build with the e2e tag lands here on every platform, so
// an end-to-end test run never reaches the real OS keychain.
func keychainAvailable() bool { return false }

func platformUnavailable(error) bool { return false }
