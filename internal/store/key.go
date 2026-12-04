package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/xdg"
)

// KeyPath is the default location of the key file. A var so tests can
// redirect it.
var KeyPath = func() string {
	return filepath.Join(xdg.ConfigHome(), "enver", "key")
}

// GenerateKey writes a fresh random key cache to path. It refuses to replace
// an existing file unless force is set.
func GenerateKey(path string, force bool) error {
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("key already exists at %s (use --force to overwrite)", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	c, err := crypto.NewRandomKeyCache()
	if err != nil {
		return err
	}
	return WriteKeyCache(path, c)
}

// LoadKey reads the key cache at path and returns its key and salt.
func LoadKey(path string) (key, salt []byte, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	c, err := crypto.ParseKeyCache(data)
	if err != nil {
		return nil, nil, err
	}
	return c.Key, c.Salt, nil
}

// WriteKeyCache writes c to path as a secret file: created 0600, and an
// existing copy others can read is narrowed to 0600, since it holds a live
// key.
func WriteKeyCache(path string, c crypto.KeyCache) error {
	data, err := c.Marshal()
	if err != nil {
		return err
	}
	return Write(path, data, Secret)
}
