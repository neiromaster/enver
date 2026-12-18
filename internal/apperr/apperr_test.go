package apperr

import (
	"errors"
	"fmt"
	"testing"
)

func TestErrorPrintsOnlyTheFact(t *testing.T) {
	t.Parallel()
	cause := errors.New("open /x: permission denied")
	err := New(Config, "cannot load the global config").WithHint(Hint{Run: &Command{Verb: "validate"}}).WithCause(cause)
	if got, want := err.Error(), "cannot load the global config"; got != want {
		t.Fatalf("Error() = %q, want %q: the text is the fact alone, the hint is printed by the shell", got, want)
	}
	if !errors.Is(err, cause) {
		t.Fatal("errors.Is does not see the cause")
	}
}

func TestHintIsData(t *testing.T) {
	t.Parallel()
	run := New(General, "m").WithHint(Hint{Run: &Command{Verb: "encrypt", Args: []string{"-g"}}})
	if run.Hint.Run == nil || run.Hint.Run.Verb != "encrypt" || len(run.Hint.Run.Args) != 1 {
		t.Fatalf("a command hint lost its parts: %+v", run.Hint)
	}
	text := New(General, "m").WithHint(Hint{Text: "did you mean \"glm\"?"})
	if text.Hint.Run != nil || text.Hint.Text != "did you mean \"glm\"?" {
		t.Fatalf("a text hint lost its text: %+v", text.Hint)
	}
	if !(New(General, "m").Hint).IsZero() {
		t.Fatal("an error built without a hint has one")
	}
}

// A step can be a choice of two commands, and one of them can be a command
// other than enver's: a file others can read is made private by chmod, or
// its values are encrypted. Both are carried as data, apart from each other,
// so the shell spells each the way its own rules ask. The choice is the two
// together: the second command names another way of the step the first one
// is, so it is no step on its own.
func TestHintCarriesAChoiceOfTwoCommands(t *testing.T) {
	t.Parallel()
	chmod := &Command{Program: "chmod", Args: []string{"600", "/p with space/x.yaml"}}
	encrypt := &Command{Verb: "encrypt"}
	both := Hint{Run: chmod, Or: encrypt}
	if both.Run != chmod || both.Or != encrypt {
		t.Fatalf("a choice of two commands lost one of them: %+v", both)
	}
	got, ok := HintOf(New(Config, "m").WithHint(both))
	if !ok || got.Run != chmod || got.Or != encrypt {
		t.Fatalf("HintOf lost the choice: %+v, found %v", got, ok)
	}
	if !(Hint{Or: encrypt}).IsZero() {
		t.Fatalf("the second command alone is no step: %+v", Hint{Or: encrypt})
	}
}

func TestCodeOf(t *testing.T) {
	t.Parallel()
	plain := errors.New("plain")
	key := New(Key, "no key found")
	tests := []struct {
		name string
		err  error
		want Code
	}{
		{"nil", nil, 0},
		{"typed", key, Key},
		{"wrapped once", fmt.Errorf("step: %w", key), Key},
		{"joined", errors.Join(plain, key), Key},
		{"plain", plain, General},
		{"wrapped plain", fmt.Errorf("step: %w", plain), General},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := CodeOf(tt.err); got != tt.want {
				t.Fatalf("CodeOf(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

func TestWrapKeepsTheClassAndTheCause(t *testing.T) {
	t.Parallel()
	cause := errors.New("yaml: line 3: did not find expected key")
	err := Wrap(cause, Config, "cannot load the global config")
	if err.Code != Config || !errors.Is(err, cause) {
		t.Fatalf("Wrap: code %d, errors.Is(cause) = %v", err.Code, errors.Is(err, cause))
	}
	if got, want := err.Error(), "cannot load the global config"; got != want {
		t.Fatalf("Wrap().Error() = %q, want %q", got, want)
	}
	var typed *Error
	if !errors.As(fmt.Errorf("outer: %w", err), &typed) || typed.Code != Config {
		t.Fatal("errors.As does not reach the typed error")
	}
}

func TestWithHintKeepsTextClassAndCause(t *testing.T) {
	t.Parallel()
	cause := errors.New("connection refused")
	key := New(Key, "no key found")
	remote := New(Remote, "fetch https://example.com/x.yaml: 404 Not Found")
	tests := []struct {
		name string
		err  error
		code Code
	}{
		{"plain", errors.New("open /x: permission denied"), General},
		{"plain in context", fmt.Errorf("cannot write the config: %w", cause), General},
		{"typed", key, Key},
		// A lower layer wraps its refusal in context: the text the user sees
		// must keep it, and the class must still come from the refusal.
		{"typed in context", fmt.Errorf("cannot update remote %q: %w", "presets", remote), Remote},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := WithHint(tt.err, Hint{Text: "next"})
			if got.Error() != tt.err.Error() || got.Code != tt.code || got.Hint.Text != "next" {
				t.Fatalf("WithHint = %+v, want the text %q and the code %d", got, tt.err.Error(), tt.code)
			}
			if !errors.Is(got, tt.err) {
				t.Fatal("the error it was given is no longer reachable")
			}
		})
	}
}

func TestErrorsCarryNoSecret(t *testing.T) {
	t.Parallel()
	// The shell prints Msg verbatim, so a refusal about a marked value names
	// the key and never the value.
	const value = "s3cr3t-value-that-must-not-be-printed"
	err := Wrap(errors.New("cannot open "+value), Key, "no key found (encrypted: API_KEY)")
	if got := err.Error(); got != "no key found (encrypted: API_KEY)" {
		t.Fatalf("Error() = %q", got)
	}
	if !errors.Is(err, err.Err) {
		t.Fatal("the cause is not reachable through errors.Is")
	}
}

// A lower layer names its class without importing this package: an error
// type there implements Classified, and the class survives the context a
// caller wraps it in.
type notFound struct{}

func (notFound) Error() string { return "profile not found" }
func (notFound) ExitCode() int { return int(Config) }

type wrapped struct{ err error }

func (w wrapped) Error() string { return "load: " + w.err.Error() }
func (w wrapped) Unwrap() error { return w.err }

func TestCodeOfReadsTheClassALowerLayerNames(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		err  error
		want Code
	}{
		{"classified", notFound{}, Config},
		{"classified in context", fmt.Errorf("cannot resolve: %w", notFound{}), Config},
		{"classified under a plain wrapper", wrapped{notFound{}}, Config},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := CodeOf(tt.err); got != tt.want {
				t.Fatalf("CodeOf = %d, want %d", got, tt.want)
			}
		})
	}
	// A typed error outranks a classified cause: the use case that raised the
	// refusal knows more than the layer below it.
	if got := Wrap(notFound{}, Remote, "fetch failed").Code; got != Remote {
		t.Fatalf("a typed error must keep its own code, got %d", got)
	}
}

// A lower layer names its next step without building it as text: an error
// type there implements Hinted, and the step survives the context a caller
// wraps it in. A typed error's own hint outranks the one its cause carries.
type withStep struct{ step Hint }

func (withStep) Error() string    { return "remote \"llm\" is not registered" }
func (e withStep) NextStep() Hint { return e.step }
func (withStep) ExitCode() int    { return int(Config) }

func TestHintOfReadsTheStepALowerLayerCarries(t *testing.T) {
	t.Parallel()
	step := Hint{Run: &Command{Verb: "pull", Args: []string{"<source>", "--as", "llm"}}}
	for _, tt := range []struct {
		name string
		err  error
		want Hint
	}{
		{"nil", nil, Hint{}},
		{"plain", errors.New("plain"), Hint{}},
		{"typed with a hint", New(Config, "m").WithHint(step), step},
		{"typed without a hint", New(Config, "m"), Hint{}},
		{"typed in context", fmt.Errorf("cannot pull: %w", New(Config, "m").WithHint(step)), step},
		{"hinted by a lower layer", withStep{step}, step},
		{"hinted by a lower layer in context", fmt.Errorf("cannot pull: %w", withStep{step}), step},
		{"lower layer without a step", withStep{}, Hint{}},
		// A use case that re-classifies a lower layer's refusal without a
		// step of its own must not lose the step it was given.
		{"typed without a step over a hinted cause", Wrap(withStep{step}, Remote, "fetch failed"), step},
		// The cause may be a typed error with a step of its own: a use case
		// re-classifies what a lower use case refused.
		{"typed without a step over a typed hinted cause", Wrap(New(Config, "m").WithHint(step), Remote, "fetch failed"), step},
		{"two typed without a step over a typed hinted cause", Wrap(Wrap(New(Config, "m").WithHint(step), Remote, "fetch failed"), General, "pull"), step},
		// A run over several records joins their refusals: the step of the
		// first one that has it is found through the join.
		{"joined refusals", errors.Join(errors.New("plain"), New(Config, "m").WithHint(step)), step},
		{"joined refusals, none with a step", errors.Join(errors.New("plain"), New(Config, "m")), Hint{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := HintOf(tt.err)
			if ok != !tt.want.IsZero() {
				t.Fatalf("HintOf(%v) found a step = %v, want %v", tt.err, ok, !tt.want.IsZero())
			}
			if ok && got != tt.want {
				t.Fatalf("HintOf(%v) = %+v, want %+v", tt.err, got, tt.want)
			}
		})
	}
	// A typed error's own step outranks the one its cause carries: the use
	// case that raised the refusal knows more than the layer below it.
	own := New(Remote, "fetch failed").WithHint(Hint{Text: "is the repository private?"})
	if got, ok := HintOf(own.WithCause(withStep{step})); !ok || got.Text != "is the repository private?" {
		t.Fatalf("a typed error must keep its own next step, got %+v, found %v", got, ok)
	}
}

func TestCodeValues(t *testing.T) {
	t.Parallel()
	// A script matches on these numbers: they are the documented exit codes.
	want := map[Code]bool{1: true, 2: true, 3: true, 4: true, 5: true}
	for _, c := range []Code{General, Usage, Config, Key, Remote} {
		if !want[c] {
			t.Fatalf("code %d is outside the documented 1..5", c)
		}
	}
	if General == Usage || Usage == Config || Config == Key || Key == Remote {
		t.Fatal("two classes share an exit code")
	}
}
