package main

import (
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/workspace"
)

// issueLines states a finding the way a report prints it: the fact on one
// line, then the step on the line after it when the step is a command. The
// line carries the flags of the session after the verb: copied into a shell,
// the command sees the same config as the run that reported the finding. A
// step that is a sentence is not one line to copy, so the finding's own text
// ends with it already. The caller prefixes the fact with the label of the
// report; the step line is printed as it is, under no label.
func issueLines(is config.Issue, session render.Session) []string {
	if is.Step.Run == nil {
		return []string{is.String()}
	}
	return []string{is.String(), "  hint: " + render.Step(is.Step, session)}
}

// commandOf is the builder a use case spells the commands of its summary
// with: an enver command with the flags of the session after its verb, so a
// line copied into a shell sees the same config as the run that printed it.
// The use case knows the verb and the arguments and hands them over; the
// flags are the shell's to give.
func commandOf(ws *workspace.Workspace) func(verb string, args ...string) string {
	return func(verb string, args ...string) string {
		return hint(ws, verb, args...)
	}
}

// hint is the command line of a suggestion, with the flags of the session:
// copied into a shell, it sees the same config as the run that suggested it.
func hint(ws *workspace.Workspace, verb string, args ...string) string {
	return render.Command(&apperr.Command{Verb: verb, Args: args}, sessionOf(ws))
}
