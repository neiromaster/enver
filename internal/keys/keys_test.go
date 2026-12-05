package keys

import (
	"path/filepath"
	"testing"

	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
)

func TestResolveOrder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	flagKey, cacheKey := filepath.Join(dir, "flag"), filepath.Join(dir, "cache")
	for _, p := range []string{flagKey, cacheKey} {
		if err := store.GenerateKey(p, false); err != nil {
			t.Fatal(err)
		}
	}
	fromFile := func(p string) []byte {
		k, _, err := store.LoadKey(p)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	envKey := make([]byte, crypto.KeySize)
	envKey[0] = 7
	env := func(v string) func(string) string { return func(string) string { return v } }

	if k, _, err := Resolve(flagKey, cacheKey, env(crypto.EncodeKey(envKey))); err != nil || string(k) != string(fromFile(flagKey)) {
		t.Fatal("--key must win over ENVER_KEY and the cache")
	}
	if k, salt, err := Resolve("", cacheKey, env(crypto.EncodeKey(envKey))); err != nil || string(k) != string(envKey) || salt != nil {
		t.Fatal("ENVER_KEY must win over the cache and carry no salt")
	}
	if k, salt, err := Resolve("", cacheKey, env("")); err != nil || string(k) != string(fromFile(cacheKey)) || salt == nil {
		t.Fatal("the cache is the last source and carries its salt")
	}
	if k, _, err := Resolve("", filepath.Join(dir, "absent"), env("")); err != nil || k != nil {
		t.Fatalf("no key at all = %v, %v; want nil, nil", k, err)
	}
	if _, _, err := Resolve("", "", env("not base64!")); err == nil {
		t.Fatal("a malformed ENVER_KEY must be an error")
	}
}
