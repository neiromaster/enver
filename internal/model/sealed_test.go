package model

import "testing"

func TestSealedDecode(t *testing.T) {
	for _, s := range []string{"sealed: 1\nprofiles: {}", "profiles: {p: {restricted: {team: [H]}, env: {H: x}}}"} {
		for _, decode := range []func([]byte, string) (Document, error){Decode, DecodeRemote} {
			if _, err := decode([]byte(s), "fixture"); err == nil {
				t.Error("accepted snapshot metadata outside file mode")
			}
		}
	}
}

func TestSealedSchema(t *testing.T) {
	const good = "sealed: 1\nprofiles: {p: {env: {~H: $Z}, restricted: {team/sub: [H]}}}"
	if _, err := DecodeFile([]byte(good), "fixture"); err != nil {
		t.Fatal(err)
	}
	for i, s := range []string{
		good + "\n---\n{}",
		good + "\npublish: false",
		good + "\nremotes: {}",
		good + "\nsealed: 1",
		"sealed: '1'",
		"sealed: 2",
		"sealed: 1\nprofiles: {p: {env: {A: !tag x}}}",
		"sealed: 1\nprofiles: {p: {env: {A: x}, restricted: {a: [A], b: [A]}}}",
		"sealed: 1\nprofiles: {p: {restricted: {team: [A]}}}",
		"sealed: 1\nprofiles: {p: {env: &a {A: x}}, q: {env: *a}}",
	} {
		if _, err := DecodeFile([]byte(s), "fixture"); err == nil {
			t.Errorf("accepted invalid snapshot %d", i)
		}
	}
}

func TestSealedReservedFields(t *testing.T) {
	for i, s := range []string{
		"sealed: null",
		"profiles: {p: {restricted: null}}",
		"profiles: {p: {restricted: null, restricted: null}}",
		"<<: {sealed: 1}",
		"profiles: {p: {<<: {restricted: {team: [H]}}, env: {H: x}}}",
		"sealed: 1\nprofiles: {p: {env: {H: x, ~H: y}}}",
		"sealed: 1\nprofiles: {p: {env: {H: x}, restricted: {team: [H, H]}}}",
		"sealed: 1\nprofiles: {p: {env: {H: x}, restricted: {team: [~H]}}}",
		"sealed: 1\nprofiles: {p: {env: {H: x}, restricted: {team//sub: [H]}}}",
		"sealed: 1\nprofiles: {p: {env: {H: x}, typo: []}}",
	} {
		for _, decode := range []func([]byte, string) (Document, error){Decode, DecodeRemote, DecodeFile} {
			if _, err := decode([]byte(s), "fixture"); err == nil {
				t.Errorf("accepted reserved field case %d", i)
			}
		}
	}
}
