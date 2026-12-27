package source

import (
	"path/filepath"
	"testing"
)

// The zero sourceKind is no form, so a source that was never parsed cannot
// resolve into a github URL.
func TestUnparsedSourceDoesNotResolve(t *testing.T) {
	var zero source
	url, ref, err := zero.resolve("")
	if err == nil {
		t.Fatalf("zero source resolved to (%q, %q), want an error", url, ref)
	}
}

// FilePath hands the operating system the path a file: source names, and
// FileSource spells one back as the record stores it.
func TestFilePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "enver.yaml")
	raw := "file:" + filepath.ToSlash(path)
	got, ok := FilePath(raw)
	if !ok || got != path {
		t.Fatalf("FilePath(%q) = (%q, %v), want (%q, true)", raw, got, ok, path)
	}
	if _, ok := FilePath("https://example.com/enver.yaml"); ok {
		t.Error("FilePath accepted an https URL as a file: source")
	}
	if back := FileSource(path); back != raw {
		t.Fatalf("FileSource(%q) = %q, want %q", path, back, raw)
	}
}
