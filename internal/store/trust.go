package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/neiromaster/enver/internal/xdg"
)

// Trust is the record of the local config files the user has allowed: each
// file's real path and the SHA-256 of the bytes allowed. A local file loads
// only while its bytes still hash to the allowed value, so a file a clone or
// a pull brought in, or changed behind the user's back, is not read until the
// user allows it again.
type Trust struct{ Path string }

// DefaultTrust is the machine-wide record under the user config directory.
func DefaultTrust() Trust {
	return Trust{Path: filepath.Join(xdg.ConfigHome(), "enver", "trust.json")}
}

// TrustEntry is one allowed file: the hash of its allowed bytes and when.
type TrustEntry struct {
	SHA256 string    `json:"sha256"`
	At     time.Time `json:"at"`
}

// TrustState is what the record says about a file's current bytes.
type TrustState int

const (
	// TrustUnknown: the file was never allowed (or was denied).
	TrustUnknown TrustState = iota
	// TrustChanged: the file was allowed, but its bytes changed since.
	TrustChanged
	// Trusted: the bytes are the ones the user allowed.
	Trusted
)

func (s TrustState) String() string {
	switch s {
	case Trusted:
		return "trusted"
	case TrustChanged:
		return "changed"
	}
	return "unknown"
}

const trustVersion = 1

type trustDoc struct {
	V       int                   `json:"v"`
	Entries map[string]TrustEntry `json:"entries"`
}

// TrustKey is the key a file is recorded under: its absolute path with every
// symlink resolved, so a link and its target share one entry. A path that
// cannot be resolved (the file does not exist yet) keys by its absolute path.
func TrustKey(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	return abs, nil
}

func trustHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Entries reads the record. A missing record is empty; one that does not
// parse is an error, so a damaged store never reads as "nothing allowed"
// only to be overwritten by the next allow.
func (t Trust) Entries() (map[string]TrustEntry, error) {
	data, err := os.ReadFile(t.Path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]TrustEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var doc trustDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("read %s: %w", t.Path, err)
	}
	if doc.V != trustVersion {
		return nil, fmt.Errorf("read %s: unsupported version %d", t.Path, doc.V)
	}
	if doc.Entries == nil {
		doc.Entries = map[string]TrustEntry{}
	}
	return doc.Entries, nil
}

func (t Trust) save(entries map[string]TrustEntry) error {
	data, err := json.MarshalIndent(trustDoc{V: trustVersion, Entries: entries}, "", "  ")
	if err != nil {
		return err
	}
	return Write(t.Path, append(data, '\n'), Secret)
}

// Check reports whether data, the current bytes of the file at path, are the
// bytes the user allowed.
func (t Trust) Check(path string, data []byte) (TrustState, error) {
	key, err := TrustKey(path)
	if err != nil {
		return TrustUnknown, err
	}
	entries, err := t.Entries()
	if err != nil {
		return TrustUnknown, err
	}
	e, ok := entries[key]
	switch {
	case !ok:
		return TrustUnknown, nil
	case e.SHA256 != trustHash(data):
		return TrustChanged, nil
	}
	return Trusted, nil
}

// Allow records data as the allowed bytes of the file at path.
func (t Trust) Allow(path string, data []byte) error {
	key, err := TrustKey(path)
	if err != nil {
		return err
	}
	entries, err := t.Entries()
	if err != nil {
		return err
	}
	entries[key] = TrustEntry{SHA256: trustHash(data), At: time.Now().UTC().Truncate(time.Second)}
	return t.save(entries)
}

// Deny removes the entry of the file at path and reports whether there was
// one.
func (t Trust) Deny(path string) (bool, error) {
	key, err := TrustKey(path)
	if err != nil {
		return false, err
	}
	entries, err := t.Entries()
	if err != nil {
		return false, err
	}
	if _, ok := entries[key]; !ok {
		return false, nil
	}
	delete(entries, key)
	return true, t.save(entries)
}

// Prune removes the entries of files that no longer exist and returns their
// keys, sorted.
func (t Trust) Prune() ([]string, error) {
	entries, err := t.Entries()
	if err != nil {
		return nil, err
	}
	var pruned []string
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		if _, err := os.Stat(key); errors.Is(err, os.ErrNotExist) {
			pruned = append(pruned, key)
			delete(entries, key)
		}
	}
	if len(pruned) == 0 {
		return nil, nil
	}
	return pruned, t.save(entries)
}
