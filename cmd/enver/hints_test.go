package main

import "testing"

func TestWithHintFlags(t *testing.T) {
	cases := []struct{ in, flags, want string }{
		{"run `enver pull llm` first", "", "run `enver pull llm` first"},
		{"run `enver pull llm` first", "--file team.yaml", "run `enver pull --file team.yaml llm` first"},
		{"run `enver validate`", "--chdir x", "run `enver validate --chdir x`"},
		{"`enver add` or `enver import <file> <profile>`", "--file a.yaml", "`enver add --file a.yaml` or `enver import --file a.yaml <file> <profile>`"},
		{"already `enver pull --file team.yaml llm`", "--file team.yaml", "already `enver pull --file team.yaml llm`"},
		{"enver pull llm without quotes", "--file x", "enver pull llm without quotes"},
		// Separators reach the shell untouched: a Windows path is not escaped.
		{"so run `enver pull llm` to fetch it", `--chdir "C:\Users\my dir"`, "so run `enver pull --chdir \"C:\\Users\\my dir\" llm` to fetch it"},
	}
	for _, c := range cases {
		if got := withHintFlags(c.in, c.flags); got != c.want {
			t.Errorf("withHintFlags(%q, %q) = %q, want %q", c.in, c.flags, got, c.want)
		}
	}
}
