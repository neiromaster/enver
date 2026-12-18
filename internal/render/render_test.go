package render

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
)

// out stands in for a stream and counts the writes, so a test can tell one
// line printed at a time from a line printed in pieces.
type out struct {
	b      strings.Builder
	writes int
}

func (o *out) Write(p []byte) (int, error) {
	o.writes++
	return o.b.Write(p)
}

func (o *out) text() string { return o.b.String() }

func TestErrorPrintsTheFactAlone(t *testing.T) {
	o := &out{}
	Error(o, apperr.New(apperr.Config, `profile "nope" not found`), "enver")
	if got, want := o.text(), "enver: profile \"nope\" not found\n"; got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

func TestErrorPrintsTheHintOnItsOwnLine(t *testing.T) {
	o := &out{}
	err := apperr.New(apperr.Config, `profile "glmm" not found`).WithHint(apperr.Hint{Text: `did you mean "glm"?`})
	Error(o, err, "enver")
	if got, want := o.text(), "enver: profile \"glmm\" not found\n  hint: did you mean \"glm\"?\n"; got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

// The command of a hint is printed once, with the flags of the session right
// after the verb, and without quotes: the line is copied into a shell.
func TestHintCommandCarriesTheSessionFlagsOnce(t *testing.T) {
	o := &out{}
	err := apperr.New(apperr.Key, "no key found (encrypted: API_KEY)").WithHint(apperr.Hint{Run: &apperr.Command{Verb: "keygen"}})
	Error(o, err, "enver", Session{Config: "/tmp/c.yaml", Key: "/tmp/k"})
	if got, want := o.text(), "enver: no key found (encrypted: API_KEY)\n  hint: enver keygen --config /tmp/c.yaml --key /tmp/k\n"; got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
	if n := strings.Count(o.text(), "enver keygen"); n != 1 {
		t.Fatalf("the command is printed %d times", n)
	}
}

func TestHintCommandCarriesItsArguments(t *testing.T) {
	o := &out{}
	err := apperr.New(apperr.Config, `profile "llm/x" not found`).WithHint(apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"llm"}}})
	Error(o, err, "enver", Session{File: "team.yaml"})
	if got, want := o.text(), "enver: profile \"llm/x\" not found\n  hint: enver pull --file team.yaml llm\n"; got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

// A sentence is printed as it is: it explains an order of steps, it is not a
// command line, so the flags of the session stay out of it.
func TestHintTextIsPrintedAsIs(t *testing.T) {
	o := &out{}
	err := apperr.New(apperr.Config, `unsupported encrypted value "enc:v3:"`).WithHint(apperr.Hint{
		Text: "this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one",
	})
	Error(o, err, "enver", Session{Config: "/tmp/c.yaml"})
	want := "enver: unsupported encrypted value \"enc:v3:\"\n  hint: this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one\n"
	if got := o.text(); got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

func TestHintCommandWithoutSessionFlags(t *testing.T) {
	o := &out{}
	err := apperr.New(apperr.Remote, "fetch https://example.com/x.yaml: 404 Not Found").WithHint(apperr.Hint{Run: &apperr.Command{Verb: "pull"}})
	Error(o, err, "enver")
	if got, want := o.text(), "enver: fetch https://example.com/x.yaml: 404 Not Found\n  hint: enver pull\n"; got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

func TestErrorWithoutAHintPrintsOneLine(t *testing.T) {
	o := &out{}
	Error(o, errors.New("open /x: permission denied"), "enver")
	if got, want := o.text(), "enver: open /x: permission denied\n"; got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
	if o.writes != 1 {
		t.Fatalf("one line went out in %d writes", o.writes)
	}
}

// A refusal raised by a layer that does not build errors of the typed kind
// still has its next step printed: the layer states the step, the shell
// prints it. A command gets the flags of the session, a sentence does not.
type lowerRefusal struct{ step apperr.Hint }

func (lowerRefusal) Error() string           { return `remote "llm" is not registered` }
func (e lowerRefusal) NextStep() apperr.Hint { return e.step }

func TestErrorPrintsTheStepARaisingLayerStates(t *testing.T) {
	command := apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"<source>", "--as", "llm"}}}
	for _, tt := range []struct {
		name string
		err  error
		want string
		sess Session
	}{
		{"command in context", fmt.Errorf("cannot pull: %w", lowerRefusal{command}),
			"enver: cannot pull: remote \"llm\" is not registered\n  hint: enver pull --file team.yaml <source> --as llm\n", Session{File: "team.yaml"}},
		{"sentence", lowerRefusal{apperr.Hint{Text: "patch H in your layer"}},
			"enver: remote \"llm\" is not registered\n  hint: patch H in your layer\n", Session{File: "team.yaml"}},
		{"no step", lowerRefusal{}, "enver: remote \"llm\" is not registered\n", Session{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := &out{}
			Error(o, tt.err, "enver", tt.sess)
			if got := o.text(); got != tt.want {
				t.Fatalf("Error = %q, want %q", got, tt.want)
			}
		})
	}
}

// x names itself: its refusals start with "enver x:", so a caller tells them
// from the output of the command it ran.
func TestThePrefixNamesTheCommand(t *testing.T) {
	o := &out{}
	Error(o, errors.New("command not found: enver-tool"), "enver x")
	if got, want := o.text(), "enver x: command not found: enver-tool\n"; got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

// Control and format characters cannot reach the terminal through a message:
// an escape sequence or a bidi override in a name read from a file would
// rewrite what the user reads. The inputs are built from code points so that
// this file holds no invisible character of its own.
func TestControlCharactersAreEscaped(t *testing.T) {
	o := &out{}
	msg := "profile \"bad" + "\x1b" + "[31m" + "\u202e" + "name\" not found\nsecond line"
	Error(o, errors.New(msg), "enver")
	want := "enver: profile \"bad\\x1b[31m\\u202ename\" not found\\x0asecond line\n"
	if got := o.text(); got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

// A control character in the value of a session flag cannot reach the
// terminal through the hint. The value is not a plain word, so it is quoted,
// and there the character is spelled in one of two ways: under POSIX the
// quoting itself writes it as its escape; under Windows the quoting keeps it,
// and the escape is written when the line is printed.
func TestControlCharactersInAHintAreEscaped(t *testing.T) {
	o := &out{}
	err := apperr.New(apperr.Config, "cannot load the config").WithHint(apperr.Hint{Run: &apperr.Command{Verb: "validate"}})
	Error(o, err, "enver", Session{Config: "a" + "\x07" + "b.yaml"})
	want := "enver: cannot load the config\n  hint: enver validate --config \"a\\ab.yaml\"\n"
	if runtime.GOOS == "windows" {
		want = "enver: cannot load the config\n  hint: enver validate --config \"a\\x07b.yaml\"\n"
	}
	if got := o.text(); got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
	if strings.ContainsRune(o.text(), '\a') {
		t.Fatalf("the bell character reached the output: %q", o.text())
	}
}

// Every escape has a fixed width, so it reads the same however many digits
// the code point needs, and a line break never reads like a shorter escape.
func TestEscapesHaveAFixedWidth(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"\n", `\x0a`},
		{"\x07", `\x07`},
		{"\x1b", `\x1b`},
		{"\u202e", `\u202e`},
		{"\u00e9", "\u00e9"},
		{"\U0001f600", "\U0001f600"},
	} {
		if got := Text(tt.in); got != tt.want {
			t.Fatalf("Text(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// A name that mixes text, a control character and an ordinary letter is
// escaped character by character; the ordinary letters stay as they are.
func TestOnlyControlCharactersAreEscaped(t *testing.T) {
	if got, want := Text("profile \"dev\"\ttab"), "profile \"dev\"\\x09tab"; got != want {
		t.Fatalf("Text = %q, want %q", got, want)
	}
	if got, want := TextLines("a\tb\nc\x1b[0md"), "a\tb\nc\\x1b[0md"; got != want {
		t.Fatalf("TextLines = %q, want %q", got, want)
	}
}

// A format character need not be a control character: a zero-width joiner or
// a bidi override changes what the reader sees without moving the cursor.
func TestFormatCharactersAreEscaped(t *testing.T) {
	if got, want := Text("a"+"\u200b"+"b"), "a\\u200bb"; got != want {
		t.Fatalf("Text = %q, want %q", got, want)
	}
}

// The text of a message names a marked key and never its value: the shell
// prints what it is given, so the value has to be kept out before.
func TestAMarkedValueIsNotPrinted(t *testing.T) {
	const value = "s3cr3t-value-that-must-not-be-printed"
	cause := errors.New("cannot open " + value)
	err := apperr.Wrap(cause, apperr.Key, "no key found (encrypted: API_KEY)")
	o := &out{}
	Error(o, err, "enver")
	if strings.Contains(o.text(), value) {
		t.Fatalf("the value reached the output: %q", o.text())
	}
}

// A warning keeps its word and gets the same second line as an error.
func TestWarningPrintsTheHintOnItsOwnLine(t *testing.T) {
	o := &out{}
	Warning(o, "1 marked value is stored in plaintext", Session{Config: "/tmp/c.yaml"}, &apperr.Hint{Run: &apperr.Command{Verb: "encrypt"}})
	if got, want := o.text(), "warning: 1 marked value is stored in plaintext\n  hint: enver encrypt --config /tmp/c.yaml\n"; got != want {
		t.Fatalf("Warning = %q, want %q", got, want)
	}
}

func TestWarningWithoutAHintPrintsOneLine(t *testing.T) {
	o := &out{}
	Warning(o, "ignoring untrusted ./.enver.yaml", Session{}, nil)
	if got, want := o.text(), "warning: ignoring untrusted ./.enver.yaml\n"; got != want {
		t.Fatalf("Warning = %q, want %q", got, want)
	}
}

// Command is the one-line form of a hint, for output that suggests the next
// command without failing.
func TestCommandRendersTheFlagsOfTheSession(t *testing.T) {
	s := Session{Chdir: "/work dir", File: "team.yaml"}
	want := `enver x --chdir "/work dir" --file team.yaml dev -- claude`
	if runtime.GOOS == "windows" {
		// A backslash is a literal in the Windows argv rules, so the path
		// goes into plain quotes there.
		want = `enver x --chdir "/work dir" --file team.yaml dev -- claude`
	}
	if got := Command(&apperr.Command{Verb: "x", Args: []string{"dev", "--", "claude"}}, s); got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

// A path that ends in a separator keeps it inside the quotes: one backslash
// before a closing quote would escape that quote under the Windows rules.
func TestCommandQuotesATrailingSeparatorTheWayThePlatformNeeds(t *testing.T) {
	s := Session{Chdir: `C:\my dir\`}
	want := `enver add --chdir "C:\my dir\\"`
	if runtime.GOOS != "windows" {
		want = `enver add --chdir "C:\\my dir\\"`
	}
	if got := Command(&apperr.Command{Verb: "add"}, s); got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

func TestCommandKeepsTheFlagsInOrder(t *testing.T) {
	s := Session{Config: "c.yaml", File: "t.yaml", Key: "k.cache", Chdir: "w"}
	if got, want := Command(&apperr.Command{Verb: "add"}, s), "enver add --chdir w --config c.yaml --file t.yaml --key k.cache"; got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

// A value of a session flag goes into the hint bare only when a shell reads
// every character of it as itself: letters, digits, dot, hyphen, underscore
// and slash. Any other character, and the word is quoted, so the line copied
// into a shell passes the value that was typed. A word that holds such a
// character is read wrong when it is bare: an apostrophe leaves the string
// unterminated, a semicolon ends the command, a backslash is lost.
func TestCommandQuotesAValueThatIsNotAPlainWord(t *testing.T) {
	for _, c := range []struct{ what, value, posix, windows string }{
		{"a name of a file", "c.yaml", "c.yaml", "c.yaml"},
		{"an absolute path", "/tmp/x/c.yaml", "/tmp/x/c.yaml", "/tmp/x/c.yaml"},
		{"a hyphen, an underscore and a digit", "my-config_2.yaml", "my-config_2.yaml", "my-config_2.yaml"},
		{"letters outside ASCII", "конфиг.yaml", "конфиг.yaml", "конфиг.yaml"},
		{"letters outside ASCII and a space", "мой конфиг.yaml", `"мой конфиг.yaml"`, `"мой конфиг.yaml"`},
		{"an apostrophe", "it's.yaml", `"it's.yaml"`, `"it's.yaml"`},
		{"a double quote", `say "hi".yaml`, `"say \"hi\".yaml"`, `"say \"hi\".yaml"`},
		{"a double quote and no space", `say"hi".yaml`, `"say\"hi\".yaml"`, `"say\"hi\".yaml"`},
		{"an ampersand", "a&b.yaml", `"a&b.yaml"`, `"a&b.yaml"`},
		{"a dollar sign", "a$b.yaml", `"a$b.yaml"`, `"a$b.yaml"`},
		{"a semicolon", "a;b.yaml", `"a;b.yaml"`, `"a;b.yaml"`},
		{"an asterisk", "x*y.yaml", `"x*y.yaml"`, `"x*y.yaml"`},
		{"a space", "my config.yaml", `"my config.yaml"`, `"my config.yaml"`},
		{"a backslash", `a\b.yaml`, `"a\\b.yaml"`, `a\b.yaml`},
		{"a drive letter", `C:\Users\Max\config.yaml`, `"C:\\Users\\Max\\config.yaml"`, `C:\Users\Max\config.yaml`},
		{"a drive letter and a tilde", `C:\Users\RUNNER~1\AppData\config.yaml`, `"C:\\Users\\RUNNER~1\\AppData\\config.yaml"`, `C:\Users\RUNNER~1\AppData\config.yaml`},
		{"a drive letter and a space", `C:\my config.yaml`, `"C:\\my config.yaml"`, `"C:\my config.yaml"`},
		{"a double quote after a separator", `C:\my "dir"\x.yaml`, `"C:\\my \"dir\"\\x.yaml"`, `"C:\my \"dir\"\x.yaml"`},
		{"a double quote right after a backslash", `C:\my a\"b x.yaml`, `"C:\\my a\\\"b x.yaml"`, `"C:\my a\\\"b x.yaml"`},
	} {
		want := c.posix
		if runtime.GOOS == "windows" {
			// A backslash is a literal in the Windows argv rules and the
			// separator of a path, so it is one of the characters a bare
			// word may hold. The drive letter and a tilde inside a word are
			// read as themselves there too.
			want = c.windows
		}
		got := Command(&apperr.Command{Verb: "pull", Args: []string{"team"}}, Session{Config: c.value})
		if full := "enver pull --config " + want + " team"; got != full {
			t.Errorf("%s: Command = %q, want %q", c.what, got, full)
		}
	}
}

// A flag that was not given has no value to repeat: it is left out of the
// line altogether, so there is never an empty word in it for a shell to drop.
func TestCommandLeavesOutAFlagWithoutAValue(t *testing.T) {
	s := Session{Chdir: "", Config: "", File: "", Key: ""}
	if got, want := Command(&apperr.Command{Verb: "pull", Args: []string{"team"}}, s), "enver pull team"; got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

// A command of a step can name its own file: the finding it belongs to is
// about that file. The flag of the session then gives way to it, and the path
// is spelled by the rule every value of a flag follows. The session's flag
// named another file, and a line carrying both read as whichever came last,
// which is not the one the finding is about.
func TestCommandNamesItsOwnFileInsteadOfTheSessionFlag(t *testing.T) {
	cmd := &apperr.Command{Verb: "encrypt", File: "named.yaml"}
	s := Session{File: "other.yaml", Config: "/tmp/c.yaml"}
	if got, want := Command(cmd, s), "enver encrypt --config /tmp/c.yaml --file named.yaml"; got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
	// Every other flag of the session still comes along.
	s = Session{File: "named.yaml"}
	if got, want := Command(cmd, s), "enver encrypt --file named.yaml"; got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
	cmd = &apperr.Command{Verb: "encrypt", File: "/tmp/with space/named.yaml"}
	if got, want := Command(cmd, Session{}), `enver encrypt --file "/tmp/with space/named.yaml"`; got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

// The arguments of a command are a sample: a placeholder in angle brackets
// for the reader to replace, or a plain name. They are spelled as written.
func TestCommandPrintsItsArgumentsAsWritten(t *testing.T) {
	cmd := &apperr.Command{Verb: "pull", Args: []string{"<source>", "--as", "team"}}
	if got, want := Command(cmd, Session{}), "enver pull <source> --as team"; got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

// Word spells one argument of a suggested command for the shell that will
// read it: bare while every character of it is read as itself, quoted
// otherwise. It is how a command the shell does not spell itself, such as
// chmod, gets its path.
func TestWordIsQuotedOnlyWhenAShellWouldReadItOtherwise(t *testing.T) {
	if got, want := Word("/tmp/config.yaml"), "/tmp/config.yaml"; got != want {
		t.Fatalf("Word = %q, want %q", got, want)
	}
	if got, want := Word("/tmp/with space/config.yaml"), `"/tmp/with space/config.yaml"`; got != want {
		t.Fatalf("Word = %q, want %q", got, want)
	}
	if got, want := Word(`say "hi"`), `"say \"hi\""`; got != want {
		t.Fatalf("Word = %q, want %q", got, want)
	}
	if got, want := Word(""), `""`; got != want {
		t.Fatalf("Word of the empty word = %q, want %q", got, want)
	}
}

// A word and the value of a flag are spelled by one rule, so a step that
// carries both reads the same way twice.
func TestWordAndTheFlagValueAreSpelledAlike(t *testing.T) {
	value := "/tmp/with space/config.yaml"
	if Word(value) != `"`+value+`"` {
		t.Fatalf("Word = %q", Word(value))
	}
	got := Command(&apperr.Command{Verb: "encrypt", File: value}, Session{})
	if want := "enver encrypt --file " + Word(value); got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

// Step is the text of the second line for a report that prints a finding
// and its step under a label of its own: the command with the flags of the
// session, a choice of two commands behind run, or the sentence as written.
func TestStepIsTheTextOfTheSecondLine(t *testing.T) {
	session := Session{Config: "c.yaml"}
	if got, want := Step(apperr.Hint{Run: &apperr.Command{Verb: "pull", Args: []string{"team"}}}, session), "enver pull --config c.yaml team"; got != want {
		t.Fatalf("Step of one command = %q, want %q", got, want)
	}
	chmod := &apperr.Command{Program: "chmod", Args: []string{"600", "/p with space/x.yaml"}}
	if got, want := Step(apperr.Hint{Run: chmod, Or: &apperr.Command{Verb: "encrypt"}}, session), `run chmod 600 "/p with space/x.yaml", or enver encrypt --config c.yaml`; got != want {
		t.Fatalf("Step of a choice = %q, want %q", got, want)
	}
	if got, want := Step(apperr.Hint{Text: "patch the key in your layer"}, session), "patch the key in your layer"; got != want {
		t.Fatalf("Step of a sentence = %q, want %q", got, want)
	}
}

// A command of another program is spelled by its name and its arguments as
// written, and gets none of the flags of the session: they are enver's, and
// another program would take them for its own.
func TestCommandOfAnotherProgramGetsNoSessionFlags(t *testing.T) {
	chmod := &apperr.Command{Program: "chmod", Args: []string{"600", "/p with space/x.yaml"}}
	if got, want := Command(chmod, Session{Config: "c.yaml", File: "f.yaml"}), `chmod 600 "/p with space/x.yaml"`; got != want {
		t.Fatalf("Command = %q, want %q", got, want)
	}
}

// A step that is a choice of two commands prints both behind run, the one
// after the other, and each by its own rule: the command of another program
// bare of the flags of the session, the enver command with them.
func TestAChoiceOfTwoCommandsPrintsBothOnTheHintLine(t *testing.T) {
	o := &out{}
	chmod := &apperr.Command{Program: "chmod", Args: []string{"600", "/p with space/x.yaml"}}
	encrypt := &apperr.Command{Verb: "encrypt"}
	err := apperr.New(apperr.Config, "x.yaml is readable by other users").WithHint(apperr.Hint{Run: chmod, Or: encrypt})
	Error(o, err, "enver", Session{Config: "/p with space/config.yaml"})
	want := "enver: x.yaml is readable by other users\n  hint: run chmod 600 \"/p with space/x.yaml\", or enver encrypt --config \"/p with space/config.yaml\"\n"
	if got := o.text(); got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}
