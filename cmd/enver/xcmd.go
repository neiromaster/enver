package main

import (
	"io"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/runner"
	"github.com/spf13/cobra"
)

// xName is what x calls itself. The lines of its own start with it, so a
// caller tells them from the output of the command it ran.
const xName = "enver x"

func (en *cli) newXCmd() *cobra.Command {
	var shim string
	x := &cobra.Command{
		Use:               "x [profiles...] -- <command> [args...]",
		Short:             "Run a command with a profile's environment injected",
		Args:              cobra.ArbitraryArgs,
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfile,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			opts := ws.Opts
			en.giveXItsOwnLines(&opts)
			if shim != "" {
				opts.Launch = runner.Shim(shim).Run
			}
			return app.Run(args, cmd.ArgsLenAtDash(), opts)
		},
	}
	x.Flags().StringVar(&shim, "shim-path", "", "invoking wrapper")
	_ = x.Flags().MarkHidden("shim-path")
	return x
}

// giveXItsOwnLines hands the run what it needs to be heard under the name of
// x. The run prints nothing of its own: what it has to say right before the
// child starts goes to the sink that is the launch's own, and the reason of a
// start that failed for good goes to this writer. The sinks of the session
// are left as every command has them: the load and the key resolution report
// on those, and their lines name no command in particular.
func (en *cli) giveXItsOwnLines(opts *app.Options) {
	out := en.loadWarningsOut
	opts.LaunchNote = func(warning bool, text string) {
		if warning {
			text = "warning: " + text
		}
		render.Fprintln(out, xName+": "+text)
	}
	opts.Launch, opts.LaunchErr = en.xLaunch, namedWriter{out, xName}
}

// namedWriter puts name and a colon before everything written to it, each
// write on its own line, through the sanitizer. It is for a writer that
// cannot return what it has to say, so it explains itself in place.
type namedWriter struct {
	w    io.Writer
	name string
}

func (n namedWriter) Write(p []byte) (int, error) {
	return io.WriteString(n.w, n.name+": "+render.Text(string(p))+"\n")
}
