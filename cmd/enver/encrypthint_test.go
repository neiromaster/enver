package main

import (
	"testing"

	"github.com/neiromaster/enver/internal/config"
)

func TestEncryptHint(t *testing.T) {
	en := newCLI()
	src := func(layer string) config.Source { return config.Source{Layer: layer} }
	cases := []struct {
		name      string
		marked    map[string]bool
		encrypted map[string]bool
		sources   map[string]config.Source
		key       bool
		want      string
	}{
		{"nothing marked", map[string]bool{}, nil, nil, true, ""},
		{"all encrypted", map[string]bool{"A": true}, map[string]bool{"A": true}, map[string]config.Source{"A": src("local")}, true, ""},
		{"local", map[string]bool{"A": true, "B": true}, nil, map[string]config.Source{"A": src("local"), "B": src("local")}, true,
			`hint: run "enver encrypt" to encrypt 2 marked value(s)`},
		{"global", map[string]bool{"A": true}, nil, map[string]config.Source{"A": src("global")}, true,
			`hint: run "enver encrypt -g" to encrypt 1 marked value(s)`},
		{"both", map[string]bool{"A": true, "B": true}, nil, map[string]config.Source{"A": src("global"), "B": src("local")}, true,
			`hint: run "enver encrypt" and "enver encrypt -g" to encrypt 2 marked value(s)`},
		{"remote only", map[string]bool{"A": true}, nil, map[string]config.Source{"A": src("remote:acme")}, true, ""},
		{"no key", map[string]bool{"A": true}, nil, map[string]config.Source{"A": src("local")}, false,
			`hint: run "enver keygen", then "enver encrypt", to encrypt 1 marked value(s)`},
	}
	for _, c := range cases {
		if got := encryptHint(en.wsOf(nil), c.marked, c.encrypted, c.sources, c.key); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
