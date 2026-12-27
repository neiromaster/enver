package render

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/config"
)

// Requirements are spelled the way the config writes them: a secret
// expectation keeps its mark, and an empty list stays nil.
func TestRequirementNames(t *testing.T) {
	if got := RequirementNames(nil); got != nil {
		t.Fatalf("RequirementNames(nil) = %#v, want nil", got)
	}
	reqs := []config.Requirement{
		{Name: "API_TOKEN", Secret: true, Profile: "p"},
		{Name: "DATABASE_URL", Profile: "p"},
	}
	want := []string{"~API_TOKEN", "DATABASE_URL"}
	if got := RequirementNames(reqs); !reflect.DeepEqual(got, want) {
		t.Fatalf("RequirementNames = %v, want %v", got, want)
	}
}

// The text listing carries the requirements under the profile line, marked
// where they expect a secret; a composition that requires nothing prints no
// such line. Narrowing the listing to one key keeps the requirements header.
func TestEnvRequiresLine(t *testing.T) {
	reqs := []config.Requirement{
		{Name: "API_TOKEN", Secret: true, Profile: "presets/glm"},
		{Name: "DATABASE_URL", Profile: "presets/glm"},
	}
	listing := EnvListing{
		Profile:  "presets/glm",
		Chain:    []string{"presets/glm"},
		Env:      map[string]string{"K": "v"},
		Requires: reqs,
	}
	var out bytes.Buffer
	if err := Env(&out, listing, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	s := out.String()
	if !strings.Contains(s, "# requires: ~API_TOKEN, DATABASE_URL\n") {
		t.Fatalf("output misses the requires line:\n%s", s)
	}
	if p, r := strings.Index(s, "# profile:"), strings.Index(s, "# requires:"); p < 0 || r < p {
		t.Fatalf("the requires line must follow the profile line:\n%s", s)
	}

	var filtered bytes.Buffer
	sel, err := Select(listing, []string{"K"})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if err := Env(&filtered, sel, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if !strings.Contains(filtered.String(), "# requires: ~API_TOKEN, DATABASE_URL") {
		t.Fatalf("narrowing to one key dropped the requires line:\n%s", filtered.String())
	}

	var none bytes.Buffer
	if err := Env(&none, EnvListing{Profile: "p", Chain: []string{"p"}, Env: map[string]string{"K": "v"}}, EnvOptions{}); err != nil {
		t.Fatalf("Env: %v", err)
	}
	if strings.Contains(none.String(), "# requires:") {
		t.Fatalf("a composition that requires nothing printed a requires line:\n%s", none.String())
	}
}

// JSON show carries the requirements in their config spelling and omits the
// field when there are none.
func TestEnvJSONRequires(t *testing.T) {
	var out bytes.Buffer
	if err := EnvJSON(&out, EnvListing{
		Profile: "presets/glm",
		Chain:   []string{"presets/glm"},
		Env:     map[string]string{"K": "v"},
		Requires: []config.Requirement{
			{Name: "API_TOKEN", Secret: true, Profile: "presets/glm"},
			{Name: "DATABASE_URL", Profile: "presets/glm"},
		},
	}, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	var got showJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if want := []string{"~API_TOKEN", "DATABASE_URL"}; !reflect.DeepEqual(got.Requires, want) {
		t.Fatalf("requires = %v, want %v", got.Requires, want)
	}

	var bare bytes.Buffer
	if err := EnvJSON(&bare, EnvListing{Profile: "p", Chain: []string{"p"}, Env: map[string]string{"K": "v"}}, EnvOptions{}); err != nil {
		t.Fatalf("EnvJSON: %v", err)
	}
	if strings.Contains(bare.String(), `"requires"`) {
		t.Fatalf("empty requirements must be omitted:\n%s", bare.String())
	}
}

// The JSON listing carries each profile's requirements, and only the profiles
// that require something carry the field.
func TestListJSONRequires(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "profiles:\n  p:\n    requires: [~API_TOKEN, DATABASE_URL]\n    env:\n      K: v\n  q:\n    env:\n      K: v\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := ListJSON(&out, loadView(t, path)); err != nil {
		t.Fatalf("ListJSON: %v", err)
	}
	var got listJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	byName := make(map[string]listJSONEntry, len(got.Profiles))
	for _, p := range got.Profiles {
		byName[p.Name] = p
	}
	if want := []string{"~API_TOKEN", "DATABASE_URL"}; !reflect.DeepEqual(byName["p"].Requires, want) {
		t.Fatalf("p.requires = %v, want %v", byName["p"].Requires, want)
	}
	if byName["q"].Requires != nil {
		t.Fatalf("q.requires = %v, want none", byName["q"].Requires)
	}
	if n := strings.Count(out.String(), `"requires"`); n != 1 {
		t.Fatalf("the requires field appears %d times, want once:\n%s", n, out.String())
	}
}
