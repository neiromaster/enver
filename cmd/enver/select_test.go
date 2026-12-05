package main

import (
	"testing"

	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/ui"
)

func TestProfileOptionsAnnotatesExtends(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{
		"anth":  {},
		"local": {Extends: config.Extends{"anth"}},
	}}
	opts := profileOptions(pickerOf(cfg), "")
	if len(opts) != 2 {
		t.Fatalf("got %d options, want 2", len(opts))
	}
	want := map[string]string{"anth": "anth", "local": "local (extends → anth)"}
	for _, o := range opts {
		if want[o.Value] != o.Label {
			t.Errorf("option %q label = %q, want %q", o.Value, o.Label, want[o.Value])
		}
	}
}

func TestProfileOptionsExcludes(t *testing.T) {
	cfg := config.Config{Profiles: map[string]config.Profile{"a": {}, "b": {}}}
	opts := profileOptions(pickerOf(cfg), "a")
	for _, o := range opts {
		if o.Value == "a" {
			t.Fatal("excluded profile still present")
		}
	}
}

func TestSeedOptionsAppendsUnmatched(t *testing.T) {
	opts := []ui.Option{
		{Value: "base", Label: "base"},
		{Value: "ci", Label: "ci (extends → base)"},
	}
	got := seedOptions(config.Extends{"ci", "ghost", "staging"}, opts)
	if len(got) != 4 {
		t.Fatalf("got %d options, want the 2 offered plus 2 external: %+v", len(got), got)
	}
	if got[0].Value != "base" || got[1].Value != "ci" {
		t.Fatalf("the offered options must lead, in their order: %+v", got)
	}
	for i, want := range []string{"ghost", "staging"} {
		if got[i+2].Value != want {
			t.Fatalf("got[%d] = %q, want %q (seed order kept)", i+2, got[i+2].Value, want)
		}
		if got[i+2].Label != want+" (external)" || !got[i+2].Dim {
			t.Fatalf("got[%d] = %+v, want dimmed %q (external) row", i+2, got[i+2], want)
		}
	}
}

func TestSeedOptionsAllMatchedKeepsOffered(t *testing.T) {
	opts := []ui.Option{{Value: "base", Label: "base"}}
	got := seedOptions(config.Extends{"base"}, opts)
	if len(got) != 1 || got[0].Value != "base" {
		t.Fatalf("got %+v, want the offered option alone when every seed is offered", got)
	}
}

func TestSeedOptionsEmptySeedKeepsOffered(t *testing.T) {
	opts := []ui.Option{{Value: "base", Label: "base"}, {Value: "ci", Label: "ci"}}
	got := seedOptions(nil, opts)
	if len(got) != 2 || got[0].Value != "base" || got[1].Value != "ci" {
		t.Fatalf("got %+v, want every offered option when the chain is empty", got)
	}
}
