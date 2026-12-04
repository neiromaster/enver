package config

import (
	"strings"
	"testing"
)

func TestProfileNotFoundSuggests(t *testing.T) {
	cfgWith := func(names ...string) Config {
		c := Config{Profiles: map[string]Profile{}}
		for _, n := range names {
			c.Profiles[n] = Profile{Env: map[string]string{"A": "1"}}
		}
		return c
	}
	cases := []struct {
		name  string
		cfg   Config
		query string
		want  string
	}{
		{"one edit", cfgWith("prod", "dev"), "prdo", `profile "prdo" not found; did you mean "prod"?`},
		{"shared prefix", cfgWith("base-anthropic", "other"), "base", `profile "base" not found; did you mean "base-anthropic"?`},
		{"fewest edits wins", cfgWith("work", "worker"), "wrok", `profile "wrok" not found; did you mean "work"?`},
		{"tie sorts first", cfgWith("dev2", "dev1"), "dev", `profile "dev" not found; did you mean "dev1"?`},
		{"nothing close lists all", cfgWith("prod", "dev"), "zzzzz", `profile "zzzzz" not found; available: dev, prod`},
		{"too many to list", cfgWith("a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "b10", "b11"), "zzzzz", `profile "zzzzz" not found`},
		{"no profiles", cfgWith(), "x", `profile "x" not found`},
	}
	for _, c := range cases {
		err := c.cfg.profileNotFound(c.query)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
	}
}

func TestPullHintBeatsSuggestion(t *testing.T) {
	c := Config{
		Profiles: map[string]Profile{"llm-local": {Env: map[string]string{"A": "1"}}},
		Remotes:  map[string]RemoteRecord{"llm": {URL: "https://example.com/x.yaml"}},
	}
	err := c.profileNotFound("llm/qwen")
	if err == nil || !strings.Contains(err.Error(), "is declared but its content is not pulled") || strings.Contains(err.Error(), "did you mean") {
		t.Fatalf("err = %v, want the pull hint alone", err)
	}
}
