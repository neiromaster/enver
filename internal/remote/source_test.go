package remote

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
)

func TestParseSource(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		url     string
		ref     string
		wantErr string
	}{
		{
			name: "github defaults to HEAD and enver.yaml",
			raw:  "github:u/r",
			url:  "https://raw.githubusercontent.com/u/r/HEAD/enver.yaml",
			ref:  "HEAD",
		},
		{
			name: "github defaults to HEAD with a path",
			raw:  "github:u/r/models.yaml",
			url:  "https://raw.githubusercontent.com/u/r/HEAD/models.yaml",
			ref:  "HEAD",
		},
		{
			name: "github defaults to enver.yaml with a ref",
			raw:  "github:u/r@v2",
			url:  "https://raw.githubusercontent.com/u/r/v2/enver.yaml",
			ref:  "v2",
		},
		{
			name: "github path and ref",
			raw:  "github:u/r/models.yaml@v2",
			url:  "https://raw.githubusercontent.com/u/r/v2/models.yaml",
			ref:  "v2",
		},
		{
			name: "github nested path and commit ref",
			raw:  "github:u/r/profiles/models.yaml@0123abc",
			url:  "https://raw.githubusercontent.com/u/r/0123abc/profiles/models.yaml",
			ref:  "0123abc",
		},
		{
			name: "https passes through",
			raw:  "https://example.com/c.yaml",
			url:  "https://example.com/c.yaml",
		},
		{
			name: "https splits a trailing ref",
			raw:  "https://example.com/c.yaml@v2",
			url:  "https://example.com/c.yaml",
			ref:  "v2",
		},
		{
			name: "https keeps userinfo out of the ref split",
			raw:  "https://user@example.com/c.yaml",
			url:  "https://user@example.com/c.yaml",
		},
		{
			name: "https userinfo without a path is not a ref",
			raw:  "https://user@example.com",
			url:  "https://user@example.com",
		},
		{
			name: "https splits a ref off a path that follows userinfo",
			raw:  "https://user@example.com/c.yaml@v2",
			url:  "https://user@example.com/c.yaml",
			ref:  "v2",
		},
		{
			name: "https keeps an @ in the query",
			raw:  "https://example.com/c.yaml?sig=abc@123",
			url:  "https://example.com/c.yaml?sig=abc@123",
		},
		{
			name: "https keeps an @ in the fragment",
			raw:  "https://example.com/c.yaml#a@b",
			url:  "https://example.com/c.yaml#a@b",
		},
		{
			name: "https splits a ref off before the query",
			raw:  "https://example.com/c.yaml@v2?x=1",
			url:  "https://example.com/c.yaml?x=1",
			ref:  "v2",
		},
		{
			name: "https keeps an @ that opens a directory",
			raw:  "https://example.com/@types/env.yaml",
			url:  "https://example.com/@types/env.yaml",
		},
		{
			name: "scheme case does not matter",
			raw:  "GitHub:u/r@v2",
			url:  "https://raw.githubusercontent.com/u/r/v2/enver.yaml",
			ref:  "v2",
		},
		{
			name:    "empty source",
			raw:     "",
			wantErr: "no scheme",
		},
		{
			name:    "http is not fetched",
			raw:     "http://example.com/c.yaml",
			wantErr: "http",
		},
		{
			name:    "http is rejected whatever its case",
			raw:     "HTTP://example.com/c.yaml",
			wantErr: "http",
		},
		{
			name:    "unknown scheme",
			raw:     "gitlab:user/repo",
			wantErr: `"gitlab"`,
		},
		{
			name:    "schemeless source",
			raw:     "example.com/c.yaml",
			wantErr: "no scheme",
		},
		{
			name:    "github without a repo",
			raw:     "github:u",
			wantErr: "owner/repo",
		},
		{
			name:    "github with an empty ref",
			raw:     "github:u/r@",
			wantErr: "empty ref",
		},
		{
			name:    "github with an empty path segment",
			raw:     "github:u/r/",
			wantErr: `segment ""`,
		},
		{
			// GitHub names can span path segments; each segment must still be safe.
			name: "github ref with a slash",
			raw:  "github:u/r/models.yaml@release/v1",
			url:  "https://raw.githubusercontent.com/u/r/release/v1/models.yaml", ref: "release/v1",
		},
		{
			name:    "https ref with a slash",
			raw:     "https://example.com/c.yaml@release/v1",
			wantErr: `pins ref "release/v1"`,
		},
		{
			name:    "github owner with a space",
			raw:     "github:u r/models.yaml",
			wantErr: "segment",
		},
		{
			name:    "github path may not step up",
			raw:     "github:u/r/../x.yaml",
			wantErr: `".."`,
		},
		{
			name:    "github path may not step down",
			raw:     "github:u/r/./x.yaml",
			wantErr: `"."`,
		},
		{
			name:    "github path segment may not hold an @",
			raw:     "github:u/r/@types/env.yaml",
			wantErr: `"@types"`,
		},
		{
			name:    "https refuses an @ inside a path it cannot read",
			raw:     "https://example.com/dir@x/file.yaml",
			wantErr: `pins ref "x/file.yaml"`,
		},
		{
			name:    "https without a host",
			raw:     "https://",
			wantErr: "host",
		},
		{
			name:    "https with an empty ref",
			raw:     "https://example.com/c.yaml@",
			wantErr: "empty ref",
		},
		{
			name:    "https with an unescaped segment",
			raw:     "https://example.com/%zz",
			wantErr: "not a URL",
		},
		{
			name: "gist defaults to enver.yaml and no revision",
			raw:  "gist:someone/abc123",
			url:  "https://gist.githubusercontent.com/someone/abc123/raw/enver.yaml",
		},
		{
			name: "gist names its file",
			raw:  "gist:someone/abc123/settings.yaml",
			url:  "https://gist.githubusercontent.com/someone/abc123/raw/settings.yaml",
		},
		{
			name: "gist pins a revision",
			raw:  "gist:someone/abc123@4fafbd300aaddbe4e16069d9fd25d4b5713c0130",
			url:  "https://gist.githubusercontent.com/someone/abc123/raw/4fafbd300aaddbe4e16069d9fd25d4b5713c0130/enver.yaml",
			ref:  "4fafbd300aaddbe4e16069d9fd25d4b5713c0130",
		},
		{
			name: "gist names a file and a revision",
			raw:  "gist:someone/abc123/settings.yaml@4fafbd300aaddbe4e16069d9fd25d4b5713c0130",
			url:  "https://gist.githubusercontent.com/someone/abc123/raw/4fafbd300aaddbe4e16069d9fd25d4b5713c0130/settings.yaml",
			ref:  "4fafbd300aaddbe4e16069d9fd25d4b5713c0130",
		},
		{name: "gist without an id", raw: "gist:someone", wantErr: "gist:owner/id"},
		{name: "gist with nothing", raw: "gist:", wantErr: "gist:owner/id"},
		{name: "gist with two file segments", raw: "gist:someone/abc123/a/b.yaml", wantErr: "one file"},
		{name: "gist with an empty file segment", raw: "gist:someone/abc123/", wantErr: `segment ""`},
		{name: "gist may not step up", raw: "gist:someone/../x", wantErr: `".."`},
		{name: "github ref may not step up", raw: "github:u/r@..", wantErr: `path segment ".." is not allowed`},
		{name: "github ref may not be a dot", raw: "github:u/r/x.yaml@.", wantErr: `path segment "." is not allowed`},
		{name: "https ref may not step up", raw: "https://example.com/c.yaml@..", wantErr: `path segment ".." is not allowed`},
		{name: "github owner may not step up", raw: "github:../r", wantErr: `".."`},
		{name: "github repo may not step up", raw: "github:u/..", wantErr: `".."`},
		{name: "gist owner may not step up", raw: "gist:../abc123", wantErr: `".."`},
		{name: "gist file may not step up", raw: "gist:someone/abc123/..", wantErr: `".."`},
		{name: "gist file may not be a dot", raw: "gist:someone/abc123/.", wantErr: `"."`},
		{
			name: "github dot-file path and dotted tag stay valid",
			raw:  "github:u/r/.github/enver.yaml@v1.2.3",
			url:  "https://raw.githubusercontent.com/u/r/v1.2.3/.github/enver.yaml",
			ref:  "v1.2.3",
		},
		{
			name: "gist dot-file stays valid",
			raw:  "gist:someone/abc123/.enver.yaml",
			url:  "https://gist.githubusercontent.com/someone/abc123/raw/.enver.yaml",
		},
		{name: "gist ref may not be a branch", raw: "gist:someone/abc123@main", wantErr: "40-character"},
		{name: "gist ref may not be short", raw: "gist:someone/abc123@4fafbd3", wantErr: "40-character"},
		{name: "gist ref may not be uppercase", raw: "gist:someone/abc123@4FAFBD300AADDBE4E16069D9FD25D4B5713C0130", wantErr: "40-character"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			url, ref, err := ParseSource(tc.raw)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("ParseSource(%q) = %q, %q, want error", tc.raw, url, ref)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseSource(%q) err = %v, want it to mention %q", tc.raw, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSource(%q) err = %v", tc.raw, err)
			}
			if url != tc.url || ref != tc.ref {
				t.Fatalf("ParseSource(%q) = (%q, %q), want (%q, %q)", tc.raw, url, ref, tc.url, tc.ref)
			}
		})
	}
}

func TestResolveRecord(t *testing.T) {
	tests := []struct {
		name    string
		rec     config.RemoteRecord
		url     string
		ref     string
		wantErr string
	}{
		{
			name: "record ref wins over an inline one",
			rec:  config.RemoteRecord{URL: "https://example.com/c.yaml@v2", Ref: "v3"},
			url:  "https://example.com/c.yaml",
			ref:  "v3",
		},
		{
			name: "record ref rewrites a github raw path",
			rec:  config.RemoteRecord{URL: "github:u/r/models.yaml@v2", Ref: "v3"},
			url:  "https://raw.githubusercontent.com/u/r/v3/models.yaml",
			ref:  "v3",
		},
		{
			name: "record ref on a plain source is a label, not a rewrite",
			rec:  config.RemoteRecord{URL: "https://example.com/c.yaml", Ref: "v3"},
			url:  "https://example.com/c.yaml",
			ref:  "v3",
		},
		{
			name: "record ref does not disturb an @ in the query",
			rec:  config.RemoteRecord{URL: "https://example.com/c.yaml?sig=a@1", Ref: "v3"},
			url:  "https://example.com/c.yaml?sig=a@1",
			ref:  "v3",
		},
		{
			name: "inline ref stands in when the record has none",
			rec:  config.RemoteRecord{URL: "github:u/r@v2"},
			url:  "https://raw.githubusercontent.com/u/r/v2/enver.yaml",
			ref:  "v2",
		},
		{
			name: "github record with no ref at all tracks HEAD",
			rec:  config.RemoteRecord{URL: "github:u/r"},
			url:  "https://raw.githubusercontent.com/u/r/HEAD/enver.yaml",
			ref:  "HEAD",
		},
		{
			// YAML accepts the same GitHub names as inline sources.
			name: "record ref with a slash",
			rec:  config.RemoteRecord{URL: "github:u/r", Ref: "release/v1"},
			url:  "https://raw.githubusercontent.com/u/r/release/v1/enver.yaml", ref: "release/v1",
		},
		{
			name:    "record ref may not step up",
			rec:     config.RemoteRecord{URL: "github:u/r", Ref: ".."},
			wantErr: `path segment ".." is not allowed`,
		},
		{
			name:    "record URL is still parsed",
			rec:     config.RemoteRecord{URL: "gitlab:u/r"},
			wantErr: `"gitlab"`,
		},
		{
			name: "gist record ref wins over the inline one",
			rec:  config.RemoteRecord{URL: "gist:someone/abc123", Ref: "d17e8cd41b54637698ffc5c33c26a92552fcf0a8"},
			url:  "https://gist.githubusercontent.com/someone/abc123/raw/d17e8cd41b54637698ffc5c33c26a92552fcf0a8/enver.yaml",
			ref:  "d17e8cd41b54637698ffc5c33c26a92552fcf0a8",
		},
		{
			name:    "gist record ref may not be a branch",
			rec:     config.RemoteRecord{URL: "gist:someone/abc123", Ref: "main"},
			wantErr: "40-character",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			url, ref, err := ResolveRecord(tc.rec)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("ResolveRecord(%+v) = %q, %q, want error", tc.rec, url, ref)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ResolveRecord(%+v) err = %v, want it to mention %q", tc.rec, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveRecord(%+v) err = %v", tc.rec, err)
			}
			if url != tc.url || ref != tc.ref {
				t.Fatalf("ResolveRecord(%+v) = (%q, %q), want (%q, %q)", tc.rec, url, ref, tc.url, tc.ref)
			}
		})
	}
}

// SplitRef keeps the spelling the user wrote, minus an inline ref, so a record
// stores github:u/r rather than the resolved raw URL: a later ref edit must
// re-target the fetch instead of freezing one ref inside a URL.
func TestSplitRef(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		body    string
		ref     string
		wantErr string
	}{
		{name: "github without a ref", raw: "github:u/r", body: "github:u/r"},
		{name: "github with a ref", raw: "github:u/r@v2", body: "github:u/r", ref: "v2"},
		{name: "github path and ref", raw: "github:u/r/models.yaml@v2", body: "github:u/r/models.yaml", ref: "v2"},
		{name: "https without a ref", raw: "https://example.com/c.yaml", body: "https://example.com/c.yaml"},
		{name: "https with a ref", raw: "https://example.com/c.yaml@v2", body: "https://example.com/c.yaml", ref: "v2"},
		{name: "https query at-sign is part of the address", raw: "https://example.com/c.yaml?sig=a@1", body: "https://example.com/c.yaml?sig=a@1"},
		{name: "plain http is refused", raw: "http://example.com/c.yaml", wantErr: "https"},
		{name: "no scheme is refused", raw: "llm", wantErr: "scheme"},
		// A slash separates segments, but empty and parent segments remain invalid.
		{name: "slash", raw: "github:u/r@a/b", body: "github:u/r", ref: "a/b"},
		{name: "empty segment", raw: "github:u/r@a//b", wantErr: "ref"},
		{name: "parent segment", raw: "github:u/r@a/../b", wantErr: "ref"},
		{name: "gist without a ref", raw: "gist:someone/abc123", body: "gist:someone/abc123"},
		{name: "gist file and ref", raw: "gist:someone/abc123/settings.yaml@4fafbd300aaddbe4e16069d9fd25d4b5713c0130", body: "gist:someone/abc123/settings.yaml", ref: "4fafbd300aaddbe4e16069d9fd25d4b5713c0130"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body, ref, err := SplitRef(tc.raw)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("SplitRef(%q) err = %v, want it to mention %q", tc.raw, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("SplitRef(%q) err = %v", tc.raw, err)
			}
			if body != tc.body || ref != tc.ref {
				t.Fatalf("SplitRef(%q) = (%q, %q), want (%q, %q)", tc.raw, body, ref, tc.body, tc.ref)
			}
			// The body must still resolve to the same fetch as the raw spelling:
			// storing it drops the inline ref from the record instead of the fetch.
			url, resolvedRef, err := ResolveRecord(config.RemoteRecord{URL: body, Ref: ref})
			if err != nil {
				t.Fatalf("ResolveRecord(%q, %q) err = %v", body, ref, err)
			}
			wantURL, wantRef, err := ParseSource(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if url != wantURL || resolvedRef != wantRef {
				t.Fatalf("record (%q, %q) resolves (%q, %q), want (%q, %q)", body, ref, url, resolvedRef, wantURL, wantRef)
			}
		})
	}
}

func TestIsGist(t *testing.T) {
	for raw, want := range map[string]bool{
		"gist:someone/abc123":   true,
		"Gist:someone/abc123":   true,
		"github:someone/abc123": false,
		"https://gist.githubusercontent.com/someone/abc123/raw/enver.yaml": false,
	} {
		if got := IsGist(raw); got != want {
			t.Errorf("IsGist(%q) = %v, want %v", raw, got, want)
		}
	}
}

// A file: source names a local file by its absolute path: the record stores
// `file:` and the path with forward slashes, and resolves to itself. A
// relative spelling is what a user types to register one; SplitRef keeps it
// so the caller can make it absolute before it lands in a record.
func TestFileSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "enver.yaml")
	raw := "file:" + filepath.ToSlash(path)
	withAt := "file:" + filepath.ToSlash(filepath.Join(dir, "a@b.yaml"))

	t.Run("absolute path parses to itself", func(t *testing.T) {
		got, ref, err := ParseSource(raw)
		if err != nil {
			t.Fatalf("ParseSource(%q) err = %v", raw, err)
		}
		if got != raw || ref != "" {
			t.Fatalf("ParseSource(%q) = (%q, %q), want (%q, %q)", raw, got, ref, raw, "")
		}
	})
	t.Run("a messy absolute path is cleaned", func(t *testing.T) {
		messy := "file:" + filepath.ToSlash(dir) + "/./enver.yaml"
		got, _, err := ResolveRecord(config.RemoteRecord{URL: messy})
		if err != nil {
			t.Fatalf("ResolveRecord(%q) err = %v", messy, err)
		}
		if got != raw {
			t.Fatalf("ResolveRecord(%q) url = %q, want %q", messy, got, raw)
		}
	})
	t.Run("an @ is part of the path", func(t *testing.T) {
		got, ref, err := ParseSource(withAt)
		if err != nil {
			t.Fatalf("ParseSource(%q) err = %v", withAt, err)
		}
		if got != withAt || ref != "" {
			t.Fatalf("ParseSource(%q) = (%q, %q), want (%q, %q)", withAt, got, ref, withAt, "")
		}
	})
	t.Run("a relative path is not a record source", func(t *testing.T) {
		for _, spelling := range []string{"file:./enver.yaml", "file:enver.yaml"} {
			if _, _, err := ParseSource(spelling); err == nil || !strings.Contains(err.Error(), "absolute") {
				t.Errorf("ParseSource(%q) err = %v, want a refusal naming the absolute path", spelling, err)
			}
		}
	})
	t.Run("a file source names a file", func(t *testing.T) {
		if _, _, err := ParseSource("file:"); err == nil {
			t.Error("ParseSource(\"file:\") succeeded, want a refusal")
		}
	})
	t.Run("a file source has no refs", func(t *testing.T) {
		_, _, err := ResolveRecord(config.RemoteRecord{URL: raw, Ref: "v2"})
		if err == nil || !strings.Contains(err.Error(), "no refs") {
			t.Fatalf("ResolveRecord with a ref err = %v, want a refusal naming refs", err)
		}
	})
	t.Run("SplitRef keeps the spelling the user typed", func(t *testing.T) {
		for _, spelling := range []string{"file:./enver.yaml", raw} {
			body, ref, err := SplitRef(spelling)
			if err != nil {
				t.Fatalf("SplitRef(%q) err = %v", spelling, err)
			}
			if body != spelling || ref != "" {
				t.Fatalf("SplitRef(%q) = (%q, %q), want (%q, %q)", spelling, body, ref, spelling, "")
			}
		}
	})
	t.Run("IsFile tells a file source from the others", func(t *testing.T) {
		for spelling, want := range map[string]bool{
			raw:                              true,
			"File:./enver.yaml":              true,
			"github:u/r":                     false,
			"https://example.com/enver.yaml": false,
			"enver.yaml":                     false,
		} {
			if got := IsFile(spelling); got != want {
				t.Errorf("IsFile(%q) = %v, want %v", spelling, got, want)
			}
		}
	})
}
