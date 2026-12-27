package main

import (
	"fmt"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/workspace"
)

// encryptHint is the warning about the marked values the user can encrypt —
// those in their own global or local file — and is zero when there are none.
// Remote content is someone else's file and is left out. The warning is the
// count of those values, and the next step apart from it. One command is a
// command, ready to be copied, and names the file to write (-g for the global
// one); a missing key is not part of the step, because the encrypt command
// offers to create it on a terminal. A second file to encrypt makes the step
// a sentence. Every command of it repeats the flags of the run, session: run
// without them, the encrypting would read another config and report a success
// that changed nothing there.
func encryptHint(marked, encrypted map[string]bool, sources map[string]config.Source, session render.Session) config.Warning {
	n, global, local := 0, false, false
	for k, m := range marked {
		if !m || encrypted[k] {
			continue
		}
		switch sources[k].Layer {
		case config.LayerGlobal:
			global = true
		case config.LayerLocal, config.LayerFile, "":
			local = true
		default:
			continue
		}
		n++
	}
	if n == 0 {
		return config.Warning{}
	}
	return config.Warning{Text: plaintextFact(n), Hint: encryptStep(global, local, session)}
}

// encryptStep is how to encrypt what the warning counts: the local file or
// the global one is one command line, both are a sentence of two commands.
func encryptStep(global, local bool, session render.Session) apperr.Hint {
	var encrypts []*apperr.Command
	if local {
		encrypts = append(encrypts, &apperr.Command{Verb: "encrypt"})
	}
	if global {
		encrypts = append(encrypts, &apperr.Command{Verb: "encrypt", Args: []string{"-g"}})
	}
	if len(encrypts) == 1 {
		return apperr.Hint{Run: encrypts[0]}
	}
	var lines []string
	for _, c := range encrypts {
		lines = append(lines, render.Command(c, session))
	}
	return apperr.Hint{Text: "run " + strings.Join(lines, " and ")}
}

// plaintextFact states how many marked values are stored in plaintext.
func plaintextFact(n int) string {
	if n == 1 {
		return "1 marked value is stored in plaintext"
	}
	return fmt.Sprintf("%d marked values are stored in plaintext", n)
}

// markedPlaintextHint is encryptHint for a whole merged config: every marked
// plaintext value of every profile, attributed to the file that holds it.
func markedPlaintextHint(ws *workspace.Workspace, view config.StackView) config.Warning {
	marked := map[string]bool{}
	sources := map[string]config.Source{}
	for _, v := range view.MarkedPlaintext() {
		id := v.Profile + "\x00" + v.Key
		marked[id] = true
		sources[id] = config.Source{Profile: v.Profile, Layer: v.Layer}
	}
	return encryptHint(marked, nil, sources, sessionOf(ws))
}
