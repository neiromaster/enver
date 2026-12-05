package main

import (
	"fmt"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/workspace"
)

// encryptHint returns the one-line lead to encrypting the marked values the
// user can encrypt — those in their own global or local file — or "" when
// there are none. Remote content is someone else's file and is left out. The
// command names the file to write (-g for the global one), and starts with
// keygen when no key resolves yet.
func encryptHint(marked, encrypted map[string]bool, sources map[string]config.Source, keyAvailable bool) string {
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
		return ""
	}
	var cmds []string
	if local {
		cmds = append(cmds, fmt.Sprintf("%q", config.HintCommand("encrypt")))
	}
	if global {
		cmds = append(cmds, fmt.Sprintf("%q", config.HintCommand("encrypt", "-g")))
	}
	run := strings.Join(cmds, " and ")
	if !keyAvailable {
		run = fmt.Sprintf("%q, then %s,", config.HintCommand("keygen"), run)
	}
	return fmt.Sprintf("hint: run %s to encrypt %d marked value(s)", run, n)
}

// keyAvailable reports whether a key resolves for the current flags, without
// prompting.
func keyAvailable(ws *workspace.Workspace) bool {
	return app.KeyAvailable(ws.Opts)
}

// markedPlaintextHint is encryptHint for a whole merged config: every marked
// plaintext value of every profile, attributed to the file that holds it.
func markedPlaintextHint(ws *workspace.Workspace, cfg config.Config) string {
	marked := map[string]bool{}
	sources := map[string]config.Source{}
	for _, v := range config.MarkedPlaintext(cfg) {
		id := v.Profile + "\x00" + v.Key
		marked[id] = true
		sources[id] = config.Source{Profile: v.Profile, Layer: v.Layer}
	}
	return encryptHint(marked, nil, sources, keyAvailable(ws))
}
