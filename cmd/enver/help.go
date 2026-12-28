package main

import (
	"strings"

	"github.com/spf13/cobra"
)

// Command groups for the root help, in display order.
var helpGroups = []*cobra.Group{
	{ID: "run", Title: "Run:"},
	{ID: "profiles", Title: "Profiles:"},
	{ID: "remotes", Title: "Remotes:"},
	{ID: "secrets", Title: "Secrets:"},
	{ID: "other", Title: "Other:"},
}

// helpEntry is where a command sits in the root help and the invocations
// its own help shows as examples.
type helpEntry struct {
	group    string
	examples []string
}

// commandHelp keys on the command name. Every subcommand must have an entry;
// a test enforces it.
var commandHelp = map[string]helpEntry{
	"x": {"run", []string{
		"enver x work -- claude",
		"enver x base eu -- make deploy        # compose profiles; later wins",
		"enver x --file team.yaml ci -- ./test.sh",
	}},
	"show": {"run", []string{
		"enver show work",
		"enver show base eu                    # the composed result",
		"enver show work --format json",
		"enver show work --no-mask",
	}},
	"diff": {"run", []string{
		"enver diff base prod",
		"enver diff base prod --format json",
		"enver diff base prod --no-mask",
	}},
	"export": {"run", []string{
		`eval "$(enver export work)"`,
		"enver export work --format fish | source",
		"enver export work --format powershell | Invoke-Expression",
	}},
	"hook": {"run", []string{
		`eval "$(enver hook bash)"`,
		`eval "$(enver hook zsh)"`,
		`eval "$(enver hook fish)"`,
		`Invoke-Expression (& enver hook pwsh)`,
	}},
	"current": {"run", []string{
		"enver current",
		"enver use work                       # then current prints work",
	}},
	"shim": {"run", []string{
		"enver shim glm claude --as claude-glm",
		"enver shim work kubectl --as kubectl-work --dir ~/bin",
	}},
	"dotenv": {"run", []string{
		"enver dotenv work -o .env",
		"enver dotenv work --no-header > app.env",
	}},
	"add": {"profiles", []string{
		"enver add",
		"enver add work -g                     # into the global config",
	}},
	"edit": {"profiles", []string{
		"enver edit",
		"enver edit work",
		"enver edit work --editor             # the profile's file in $EDITOR",
	}},
	"remove": {"profiles", []string{
		"enver remove old",
		"enver remove old -y",
	}},
	"rename": {"profiles", []string{
		"enver rename",
		"enver rename work work-eu",
	}},
	"duplicate": {"profiles", []string{
		"enver duplicate work work-eu",
		"enver duplicate work -g",
	}},
	"default": {"profiles", []string{
		"enver default",
		"enver default work",
		"enver default --clear",
	}},
	"import": {"profiles", []string{
		"enver import .env work",
		"enver import prod.env prod --replace",
		"enver import staging.env staging --extends base",
	}},
	"list": {"profiles", []string{
		"enver list",
		"enver list --format json",
	}},
	"remote": {"remotes", []string{
		"enver remote add github:acme/presets  # register and fetch a source",
		"enver remote list [--refresh]         # freshness of each record",
		"enver remote update [name…]           # fetch records again; pull is an alias",
		"enver remote pin acme                 # pin to the downloaded commit",
	}},
	"pull": {"remotes", []string{
		"enver pull                           # update every registered remote",
		"enver pull acme                      # update one record",
	}},
	"publish": {"remotes", []string{
		"enver publish init                    # a marked enver.yaml and a README snippet",
		"enver publish --file team.yaml",
		"enver publish --file team.yaml --set",
		"enver publish --file team.yaml --clear",
	}},
	"allow": {"profiles", []string{
		"enver allow                           # trust ./.enver.yaml as it is now",
		"enver allow ../other/.enver.yaml",
	}},
	"deny": {"profiles", []string{
		"enver deny                            # skip ./.enver.yaml until allowed again",
		"enver deny ../other/.enver.yaml",
	}},
	"trust": {"profiles", []string{
		"enver trust list",
		"enver trust list --prune",
	}},
	"seal": {"remotes", []string{
		"enver seal --file team.yaml -o sealed.yaml",
		"enver seal --file team.yaml -o sealed.yaml --force",
	}},
	"validate": {"remotes", []string{
		"enver validate",
		"enver validate --strict",
		"enver validate team.yaml",
	}},
	"key": {"secrets", []string{
		"enver key status",
		"enver key move --to keychain",
		"enver key export > key.json",
		"enver key import < key.json",
	}},
	"keygen": {"secrets", []string{
		"enver keygen",
		"enver keygen --weak                  # accept a weak passphrase after a warning",
		"enver keygen --random                 # for CI",
	}},
	"encrypt": {"secrets", []string{
		"enver encrypt",
		"enver encrypt work",
		"enver encrypt work --all",
	}},
	"decrypt": {"secrets", []string{
		"enver decrypt",
		"enver decrypt work",
	}},
	"doctor": {"other", []string{
		"enver doctor",
		"enver doctor --file team.yaml",
	}},
	"update": {"other", []string{
		"enver update",
		"enver update --check",
	}},
	"completion": {"other", []string{
		"enver completion install              # for the shell in $SHELL",
		`enver completion zsh > "${fpath[1]}/_enver"`,
		"enver completion fish > ~/.config/fish/completions/enver.fish",
	}},
}

// commandAliases are the short spellings people reach for from other CLIs.
// A profile may carry one of these names too: "enver x run -- cmd" still
// addresses the profile, as with any name that collides with a verb.
var commandAliases = map[string][]string{
	"x":         {"run"},
	"list":      {"ls"},
	"remove":    {"rm"},
	"rename":    {"mv"},
	"duplicate": {"cp"},
}

// usageTemplate is cobra's default usage template with the inherited
// (global) flags folded into one pointer line: they are the same on every
// subcommand and drowned out the command's own flags.
const usageTemplate = `Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Available Commands:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

Additional Commands:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global flags: see "enver --help"{{end}}{{if .HasHelpSubCommands}}

Additional help topics:{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{rpad .CommandPath .CommandPathPadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`

// applyHelpLayout groups the subcommands, attaches their examples and
// aliases, and installs the usage template. Called once from init after every command is
// registered.
func (en *cli) applyHelpLayout(root *cobra.Command) {
	root.AddGroup(helpGroups...)
	root.SetHelpCommandGroupID("other")
	root.SetCompletionCommandGroupID("other")
	root.InitDefaultCompletionCmd()
	if c, _, err := root.Find([]string{"completion"}); err == nil && c.Name() == "completion" {
		c.AddCommand(en.completionInstallCmd)
	}
	root.SetUsageTemplate(usageTemplate)
	for _, c := range root.Commands() {
		h, ok := commandHelp[c.Name()]
		if !ok {
			continue
		}
		c.GroupID = h.group
		c.Aliases = commandAliases[c.Name()]
		c.Example = "  " + strings.Join(h.examples, "\n  ")
	}
}
