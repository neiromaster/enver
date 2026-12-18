// Package apperr is the one type a refusal travels as: the class, the fact,
// and the next step. It is core: nothing here does I/O or imports another
// package of the module, so config, remote and the use cases can all return it.
package apperr

import "errors"

// Code is the class of a refusal. The shell turns it into the exit status.
type Code int

const (
	// General is a failure that fits no other class.
	General Code = 1
	// Usage is a mistake in the invocation: an unknown flag, a wrong count of arguments.
	Usage Code = 2
	// Config is a problem in the user's files, or a profile that is not there.
	Config Code = 3
	// Key is a missing key, a wrong one, or a value the key does not open.
	Key Code = 4
	// Remote is a fetch that failed or content that was not admitted.
	Remote Code = 5
)

// Command is one command worth running next: an enver command, or another
// program when Program names it. File is the config file the command is about
// when it names one: the step of a finding belongs to the file the finding is
// about, which the flags of the session may name another one than.
type Command struct {
	Program string
	Verb    string
	Args    []string
	File    string
}

// Hint is the next step. Run is one command, rendered with the flags of the
// session. Run with Or is a choice of two commands that do as well, such as
// making a file private or encrypting the values it holds. Text is a
// sentence, for when the next step is not one command.
type Hint struct {
	Text string
	Run  *Command
	Or   *Command
}

// IsZero reports whether h names no next step.
func (h Hint) IsZero() bool { return h.Text == "" && h.Run == nil }

// Error is a refusal: what went wrong, its class, and what to do about it.
type Error struct {
	Code Code
	Msg  string
	Hint Hint
	Err  error
}

// Error returns the fact alone. The remedy belongs to Hint and the shell
// prints it on its own line.
func (e *Error) Error() string { return e.Msg }

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

// New is a refusal of class code.
func New(code Code, msg string) *Error {
	return &Error{Code: code, Msg: msg}
}

// WithHint returns a copy of e that carries hint.
func (e *Error) WithHint(hint Hint) *Error {
	cp := *e
	cp.Hint = hint
	return &cp
}

// WithCause returns a copy of e that names cause as its reason.
func (e *Error) WithCause(cause error) *Error {
	cp := *e
	cp.Err = cause
	return &cp
}

// Wrap classifies an error that came from a lower layer.
func Wrap(err error, code Code, msg string) *Error {
	return &Error{Code: code, Msg: msg, Err: err}
}

// WithHint returns err carrying hint. The text is err's own, context
// included; the class is that of the typed error in its chain, or General.
// err itself is not changed.
func WithHint(err error, hint Hint) *Error {
	return (&Error{Code: CodeOf(err), Msg: err.Error(), Err: err}).WithHint(hint)
}

// Classified is an error whose own layer names its class. The lower layers
// do not import this package, so a type there answers with the documented
// exit code instead; CodeOf reads it through any context around the error.
type Classified interface {
	error
	ExitCode() int
}

// Hinted is an error whose own layer names its next step. The step is part
// of what the refusal says, so a layer that raises it states the step too;
// HintOf reads it through any context around the error.
type Hinted interface {
	error
	NextStep() Hint
}

// CodeOf is the exit class of err: 0 for no error, the class of the first
// typed error in its chain, else that of the first error in its chain that
// names its own class, and General for everything else.
func CodeOf(err error) Code {
	if err == nil {
		return 0
	}
	if typed, ok := errors.AsType[*Error](err); ok {
		return Code(typed.Code)
	}
	if classified, ok := errors.AsType[Classified](err); ok {
		return Code(classified.ExitCode())
	}
	return General
}

// HintOf is the next step of err and whether it has one: the first step
// named along its chain, in the order errors.Unwrap lists its causes. A
// typed error that states no step of its own does not hide the one its cause
// carries, and a run that joined the refusals of several records keeps the
// step of the first of them that has one.
func HintOf(err error) (Hint, bool) {
	for queue := []error{err}; len(queue) > 0; {
		err, queue = queue[0], queue[1:]
		if err == nil {
			continue
		}
		if typed, ok := err.(*Error); ok && !typed.Hint.IsZero() {
			return typed.Hint, true
		}
		if hinted, ok := err.(Hinted); ok && !hinted.NextStep().IsZero() {
			return hinted.NextStep(), true
		}
		switch cause := err.(type) {
		case interface{ Unwrap() error }:
			queue = append(queue, cause.Unwrap())
		case interface{ Unwrap() []error }:
			queue = append(queue, cause.Unwrap()...)
		}
	}
	return Hint{}, false
}
