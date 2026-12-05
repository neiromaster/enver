package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// profileEntryRe matches a part of a cell that opens a profile entry.
var profileEntryRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*:\s`)

// splitProfiles splits a cell into its profile entries. A comma followed by
// a profile name and a colon separates entries; the comma inside
// `extends: [a, b]` does not, and the part after it is joined back on.
func splitProfiles(cell string) []string {
	var entries []string
	for _, part := range strings.Split(cell, ", ") {
		if len(entries) == 0 || profileEntryRe.MatchString(part) {
			entries = append(entries, part)
			continue
		}
		entries[len(entries)-1] += ", " + part
	}
	return entries
}

// layersTableHeader opens the examples table of the Layers section in
// docs/config.md: one row per example, with its remote, global, local and
// result cell.
const layersTableHeader = "| remote `llm` | global | local | `K` is |"

// layerExamples reads that table up to the blank line that ends it.
func layerExamples(t *testing.T) [][]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(), "docs", "config.md"))
	if err != nil {
		t.Fatal(err)
	}
	// A checkout may end lines with CRLF; the table is read as the document
	// is written.
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	i := slices.Index(lines, layersTableHeader)
	if i < 0 {
		t.Fatalf("docs/config.md: the Layers examples table was not found under %q", layersTableHeader)
	}
	var rows [][]string
	for _, line := range lines[i+1:] {
		if strings.TrimSpace(line) == "" {
			break
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 4 {
			t.Fatalf("docs/config.md: row %q has %d cells, want remote, global, local and result", line, len(cells))
		}
		// The config cells are shown as code; the result keeps its markup.
		for c, cell := range cells {
			cell = strings.TrimSpace(cell)
			if c < 3 {
				cell = strings.ReplaceAll(cell, "`", "")
			}
			cells[c] = cell
		}
		if slices.Equal(cells, []string{"---", "---", "---", "---"}) {
			continue // the header separator
		}
		rows = append(rows, cells)
	}
	if len(rows) < 6 {
		t.Fatalf("docs/config.md: read %d example rows, so the check proves little", len(rows))
	}
	return rows
}

// profileLine renders one entry of a cell as the line a config holds. The
// table abbreviates: `dev: {K: g}` stands for `dev: {env: {K: g}}`, while the
// profile's relations — `extends`, `unset` — are written as a config has them.
func profileLine(entry string) string {
	name, inner, ok := strings.Cut(entry, ": {")
	if !ok {
		return entry
	}
	var relations, env []string
	for _, part := range splitProfiles(strings.TrimSuffix(inner, "}")) {
		if key, _, _ := strings.Cut(part, ":"); key == "extends" || key == "unset" || key == "env" {
			relations = append(relations, part)
		} else {
			env = append(env, part)
		}
	}
	if len(env) > 0 {
		relations = append(relations, "env: {"+strings.Join(env, ", ")+"}")
	}
	return name + ": {" + strings.Join(relations, ", ") + "}"
}

// layerDoc renders a cell's profile entries as the profiles section of a
// config; a dash means the layer says nothing.
func layerDoc(cell string) string {
	if cell == "—" {
		return ""
	}
	var lines []string
	for _, entry := range splitProfiles(cell) {
		lines = append(lines, "  "+profileLine(entry))
	}
	return "profiles:\n" + strings.Join(lines, "\n") + "\n"
}

// TestLayersResolveAsDocumented runs every row of the examples table in the
// Layers section of docs/config.md and checks that the key resolves as the
// table says. The rows are read from the document, so the table cannot drift
// from what enver does. The examples are for key K of profile `dev`; a row
// with remote content addresses it as `llm/dev`, the remote's copy being the
// base the global one patches.
func TestLayersResolveAsDocumented(t *testing.T) {
	for _, row := range layerExamples(t) {
		remote, global, local, result := row[0], row[1], row[2], row[3]
		t.Run(result, func(t *testing.T) {
			s := newSandbox(t)
			profile, doc := "dev", layerDoc(global)
			if remote != "—" {
				profile = "llm/dev"
				s.seedPulledRemote("llm", policyURL, layerDoc(remote))
				doc = "remotes:\n  llm:\n    url: " + policyURL + "\n" + doc
			}
			s.writeGlobal(doc)
			if localDoc := layerDoc(local); localDoc != "" {
				s.writeLocal(localDoc)
			}
			r := s.run("show", profile, "--format", "json")
			if r.ExitCode != 0 {
				t.Fatalf("show %s: exit %d, stderr: %s", profile, r.ExitCode, r.Stderr)
			}
			var shown struct {
				Env    map[string]string   `json:"env"`
				Unsets map[string]struct{} `json:"unsets"`
			}
			if err := json.Unmarshal([]byte(r.Stdout), &shown); err != nil {
				t.Fatalf("show %s: %v\n%s", profile, err, r.Stdout)
			}
			if strings.HasPrefix(result, "unset") {
				if _, ok := shown.Env["K"]; ok {
					t.Fatalf("K = %q, want it unset", shown.Env["K"])
				}
				if _, ok := shown.Unsets["K"]; !ok {
					t.Fatalf("K is absent but not reported as unset: unsets = %v", shown.Unsets)
				}
				return
			}
			start, end := strings.IndexByte(result, '`'), strings.LastIndexByte(result, '`')
			if start < 0 || end <= start {
				t.Fatalf("the result %q names no value between backticks", result)
			}
			want := result[start+1 : end]
			if got := shown.Env["K"]; got != want {
				t.Fatalf("K = %q, want %q", got, want)
			}
		})
	}
}
