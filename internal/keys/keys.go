// Package keys decides which decryption key a run uses: an explicit --key
// file, the ENVER_KEY variable, or the key cache.
package keys

import (
	"os"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
)

// Resolve finds the key in the order a run consults them: the --key file
// (flagPath), ENVER_KEY (read through getenv), then the key cache at
// cachePath. ENVER_KEY carries no salt, so salt is nil for it. A run with no
// key at all gets (nil, nil, nil); callers decide whether that is an error.
func Resolve(flagPath, cachePath string, getenv func(string) string) (key, salt []byte, err error) {
	if flagPath != "" {
		return store.LoadKey(flagPath)
	}
	if v := getenv("ENVER_KEY"); v != "" {
		k, err := crypto.DecodeKey(v)
		return k, nil, err
	}
	// A cache that cannot be stat'ed counts as absent, as it always has.
	if _, err := os.Stat(cachePath); err == nil {
		return store.LoadKey(cachePath)
	}
	return nil, nil, nil
}
