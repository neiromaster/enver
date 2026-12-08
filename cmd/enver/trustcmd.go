package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/render"
	"github.com/neiromaster/enver/internal/store"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// trustTerminal reports whether the untrusted-file question can be asked:
// both stdin, which answers it, and stderr, which shows it, are terminals.
func trustTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

// askTrust is the question a terminal session asks about a ./.enver.yaml the
// user has not allowed. y trusts it, N or an empty answer skips it for this
// run, and s shows the content before asking again.
func (en *cli) askTrust(path string, data []byte, changed bool) (bool, error) {
	in := bufio.NewReader(en.trustIn)
	out := en.trustOut
	for {
		why := ""
		if changed {
			why = " (changed since last allow)"
		}
		_, _ = fmt.Fprintf(out, "enver: ./%s is not trusted%s. Trust it? [y/N/s] ", store.LocalFilename, why)
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			if err == io.EOF {
				_, _ = fmt.Fprintln(out)
				return false, nil
			}
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			return true, nil
		case "s", "show":
			trustShown(out, path, data)
		default:
			return false, nil
		}
	}
}

// trustShown shows a file nobody has allowed yet, between two rules, so the
// person deciding can read it first. The header names the path of the
// working directory, so it goes through the sanitizer: a control character
// in the name of that directory cannot drive the terminal, and a line break
// in it cannot draw a rule that reads as the end of the file. The content
// keeps its line breaks and tabs.
func trustShown(out io.Writer, path string, data []byte) {
	render.Fprintln(out, "--- "+path)
	_, _ = fmt.Fprintf(out, "%s\n", visibleText(data))
	render.Fprintln(out, "---")
}

// visibleText renders file content for the terminal: line breaks and tabs
// stay, every other control or format character (escape sequences, bidi
// overrides) is shown as its escape, so content nobody reviewed yet cannot
// drive the terminal it is shown on.
func visibleText(data []byte) string {
	var b strings.Builder
	for _, r := range string(data) {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			q := strconv.QuoteRuneToASCII(r)
			b.WriteString(q[1 : len(q)-1])
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func (en *cli) newAllowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "allow [path]",
		Short: "Trust a project .enver.yaml so it loads",
		Long: `Trust a project config file (./.enver.yaml by default) so it loads.

A ./.enver.yaml loads only while its content is what you allowed: a file a
clone or a pull brought in, or one changed since, is skipped (or asked about on
a terminal) until you allow it. allow records the file's current content and
prints what you are signing off: its profiles, its default, the profiles of
your global config or a remote it patches, and keys that can change what runs.
enver's own writes keep the file trusted. A file named with --file is always
trusted.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sum, err := app.Allow(en.wsOf(cmd).Opts, firstArg(args))
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "✓ allowed %s\n", displayPath(sum.Path))
			if len(sum.Profiles) > 0 {
				_, _ = fmt.Fprintf(out, "  profiles: %s\n", strings.Join(sum.Profiles, ", "))
			}
			if sum.Default != "" {
				_, _ = fmt.Fprintf(out, "  default: %s\n", sum.Default)
			}
			for _, p := range sum.Profiles {
				if keys, ok := sum.Patches[p]; ok {
					_, _ = fmt.Fprintf(out, "  patches %s: %s\n", p, strings.Join(keys, ", "))
				}
			}
			if len(sum.Dangerous) > 0 {
				_, _ = fmt.Fprintf(out, "  keys that can change what runs: %s\n", strings.Join(sum.Dangerous, ", "))
			}
			if sum.Invalid != nil {
				en.allowWarned(sum.Invalid)
			}
			return nil
		},
	}
}

// allowWarned prints the warning that the file just allowed does not load:
// it is trusted now, and skipped at load time until it parses.
func (en *cli) allowWarned(why error) {
	render.Fprintln(en.errorOut, fmt.Sprintf("warning: the file does not load: %v", why))
}

func (en *cli) newDenyCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "deny [path]",
		Short:         "Stop trusting a project .enver.yaml",
		Long:          "Remove the trust entry of a project config file (./.enver.yaml by default); it is skipped until allowed again.",
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, removed, err := app.Deny(firstArg(args))
			if err != nil {
				return err
			}
			if !removed {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s was not allowed\n", displayPath(path))
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ denied %s\n", displayPath(path))
			return err
		},
	}
}

func (en *cli) newTrustCmd() *cobra.Command {
	trust := &cobra.Command{
		Use:   "trust",
		Short: "List the project config files you trust",
		Args:  cobra.NoArgs,
	}
	list := &cobra.Command{
		Use:           "list",
		Short:         "List the trusted project config files",
		Long:          "List every allowed project config file with when it was allowed and whether it still holds that content (trusted), changed since (changed), or is gone (missing). --prune removes the entries of missing files.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if en.trustPrune {
				pruned, err := app.TrustPrune()
				if err != nil {
					return err
				}
				for _, p := range pruned {
					_, _ = fmt.Fprintf(out, "✓ pruned %s\n", displayPath(p))
				}
			}
			files, err := app.TrustList()
			if err != nil {
				return err
			}
			if len(files) == 0 {
				_, err = fmt.Fprintln(out, "no trusted files")
				return err
			}
			for _, f := range files {
				_, _ = fmt.Fprintf(out, "%-8s %s  %s\n", f.State, f.At.Local().Format("2006-01-02 15:04"), displayPath(f.Path))
			}
			return nil
		},
	}
	list.Flags().BoolVar(&en.trustPrune, "prune", false, "remove entries whose file no longer exists")
	trust.AddCommand(list)
	return trust
}

// firstArg is args[0], or "" when there is none.
func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
