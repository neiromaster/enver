package main

import (
	"bytes"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
)

// testKey and testSalt seal the fixtures of tests that do not go through the
// editor's own key ladder.
var (
	testKey  = bytes.Repeat([]byte{0x2a}, 32)
	testSalt = []byte("0123456789abcdef")
)

func sealedValue(t *testing.T, name, value string) string {
	t.Helper()
	enc, err := crypto.EncryptValue(value, name, testKey, testSalt, crypto.CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return enc
}
