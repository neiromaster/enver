# CLI reference

All commands and global flags. Behavior details: [`config.md`](./config.md),
[`remotes.md`](./remotes.md), [`profiles.md`](./profiles.md),
[`dotenv.md`](./dotenv.md), [`secrets.md`](./secrets.md).

## Commands

```
enver x [profiles...] -- <command> [args...]  Run command with the composed profiles' env
enver show [profiles...] [-k key ...] [--keys-only] [--no-mask] [--format text|json]  Preview resolved env (masked by default)
enver diff <a> <b> [--format text|json] [--no-mask]  Show what differs between two resolved profiles (masked by default)
enver export [profiles...] [--format bash|fish|powershell] [--hook use|off]  Print `export K=V` (unmasked, for eval), or a hook scenario
enver hook bash|zsh|fish|pwsh              Print the shell function that adds use, off and current
enver current                             Print the active profile label, or none
enver shim <profile> <cmd> --as <name> [--dir <dir>] [--force]  Create a script that runs <cmd> through enver x with <profile>
enver dotenv [profiles...] [-o file] [--no-header] [--force]  Write the composed profiles to a .env file (with comments)
enver import <file> [profile] [--replace]              Import a .env file into a profile (--extends, --force)
enver list [--format text|json]          List profiles
enver add [name]                          Interactively add a profile
enver edit [profile] [--editor]           Edit a profile in the menu, or open its file in $EDITOR
enver remove [profile] [-y]               Delete a profile
enver rename [old] [new]                  Rename a profile (rewrites extends/default refs)
enver duplicate <src> [new]               Copy a profile's own settings and inheritance
enver default [profile] [--clear]         Set, show, or clear the default profile
enver validate [files...] [--strict]      Check config health, or named files by their own rules
enver doctor                              Check the install, config files, key, remotes and completions
enver remote add <source> [--as <name>] [--no-prefix]  Register a remote config and fetch it now (--local, --global, --file, --yes, --dry-run, --force, --allow-private)
enver remote list [--refresh] [--allow-private]  List remotes offline; --refresh checks GitHub for updates
enver remote update [name…] [--dry-run] [--force] [--allow-private]  Update registered remotes
enver remote diff <name> [--allow-private]  Plan an update without applying it
enver remote rm <name>                    Remove the record (and its content)
enver remote pin <name> [ref] [--allow-private]  Pin a downloaded commit or select a ref
enver pull [name…]                        Alias of remote update
enver seal --file <file> -o <out> [--force]  Write an editable offline snapshot of the file and its pulled remotes
enver publish init [--file <path>]        Create a starter config file marked for publication
enver publish --file <file> [--set|--clear]  Show, set, or clear the file's publish mark (--set validates softly)
enver allow [path]                        Trust ./.enver.yaml (or path) as it is now, so it loads
enver deny [path]                         Stop trusting ./.enver.yaml (or path)
enver trust list [--prune]                List trusted project files; --prune drops deleted ones
enver key status                          Show where the key comes from and whether it can encrypt
enver key move [--to keychain|file] [--force]  Move the key between the keychain and the key file
enver key export                          Print the key and its salt as JSON
enver key import [--force]                Store a key read from stdin
enver keygen [--random] [--weak] [--force]  Create the key: passphrase or random; --weak accepts a weak passphrase
enver encrypt [profile] [--all]          Encrypt secret candidates (--all: every value)
enver decrypt [profile]                   Decrypt values back to plaintext
enver update [--check]                    Update via package manager or show manual steps; --check only reports
enver completion <shell>                  Print the completion script for bash, zsh, fish, or powershell
enver completion install [--shell <shell>] [--print-path]  Install the completion script for your shell
```

Aliases: `run` = `x`, `ls` = `list`, `rm` = `remove`, `mv` = `rename`,
`cp` = `duplicate`.

`duplicate` copies the source's `description`, `extends`, `requires`, `unset`,
and `env`, including secret marks and environment variable comments. It leaves
the default unchanged and inherits from the same parents. See
[Managing profiles](./profiles.md#remove--rename--duplicate--default).

Go install, npm and `install.sh` users run `enver completion install` once:
it writes the script for the shell in `$SHELL` where that shell loads it
from (`--shell` picks another, `--print-path` only shows the path). To wire
`enver completion <shell>` by hand instead, users
follow their shell's instructions; Homebrew and
`install.ps1` wire them automatically.

On an interactive terminal, `enver x` primes the tab title with the profile
label — the composed `base+slotA` when several profiles are given — before
exec, so the child's own title replaces it as soon as it sets one.

## Status and doctor

`enver` with no arguments on a terminal prints a short status: the version,
where the config files are and how many profiles each holds, what `./.enver.yaml`
contributes (or why it is not loaded), each remote with its pull state, the
default profile, and the key. A row with something to fix carries the command
that fixes it as a `hint:` line. Redirected to a pipe or a file, a bare `enver`
prints the help as it always did; `enver --help` prints it in either case.

`enver doctor` checks the setup and prints one row per check, marked `✓` for a
pass, `!` for an advisory and `✗` for a failure: the version and install method,
the config files with their permissions and validity, the local `./.enver.yaml`
(whether it is trusted, and which global profiles it overrides), the key,
every remote record (never pulled, stale, unpinned), and whether the completion
script is installed for your shell. A row with something to fix carries the
command that fixes it as a `hint:` line. Neither the status nor `doctor`
touches the network: both read local files and the state of earlier pulls
only, so an available update is not reported. `doctor` exits 1 when any check
failed (`!` rows keep 0).

## Composing profiles

Read commands take several profiles: `enver x base slotA -- claude` composes
them as an anonymous `extends` — each member resolves with its own full
`extends` chain, members fold left to right, and a later member wins a shared
key. Sibling members never fence each other: an `unset` in one member does not
hide a key another member defines, while an `unset` inside a member's own
chain fences as usual. The config `default` applies only when the list is
empty; an explicit list replaces it. `show` renders the composed chain
(`# profile: base → slotA`), and the composed label `base+slotA` is what the
tab title, the JSON `profile` field, and the dotenv header carry. Completion
offers profiles at every position before `--` — already-typed members are
excluded — while after `--` completion falls back to the shell's
default file completion; the child command's own completions are not applied.

`enver update` checks GitHub for the latest release. If an update is
available, it runs the package manager that owns the install (npm, Homebrew
or `go install`). For direct installs or when no manager is detected, it
prints the release URL and verification instructions to stdout without
downloading an archive or changing the binary. Download the archive for
your platform, run `gh attestation verify ARCHIVE -R neiromaster/enver`
with its filename in place of `ARCHIVE`, then extract it and replace the
binary. `--check` only reports availability.

## Showing the active profile

`enver x` sets `ENVER_PROFILE` in the child's environment to the profile
label — `work`, or `base+slotA` for a composition — the same text the tab
title shows. If a profile defines `ENVER_PROFILE` itself, enver's value wins
and a warning is printed. Anything the child starts inherits it, so a status
line or prompt can show which profile is active.

Claude Code status line (`~/.claude/settings.json`); the command runs under
the `claude` that `enver x work -- claude` started, so it sees the variable:

```json
{
  "statusLine": {
    "type": "command",
    "command": "printf '%s' \"${ENVER_PROFILE:+enver: $ENVER_PROFILE}\""
  }
}
```

[starship](https://starship.rs) prompt (`~/.config/starship.toml`), for a
shell started with `enver x work -- $SHELL`:

```toml
[env_var.ENVER_PROFILE]
format = "[enver:$env_value]($style) "
style = "bold yellow"
```

## Shell integration

`enver hook <shell>` prints a shell function named `enver` for bash, zsh,
fish or PowerShell (`pwsh`; `zsh` takes the bash definition). Load it from
your shell startup file:

```sh
# ~/.zshrc, or ~/.bashrc with "hook bash"
eval "$(enver hook zsh)"

# ~/.config/fish/config.fish
enver hook fish | source

# $PROFILE in PowerShell
Invoke-Expression (& enver hook pwsh)
```

With the function loaded the shell gains three commands:

```
enver use <profiles...>       # compose like x; with no profile, the default
enver off                     # unset what use set, put the shell's own values back
enver current                 # the label x would show ("work", "base+slotA"), or "none"
```

`enver use` evaluates the scenario `enver export --hook use` prints: it
unsets the keys the previous `use` set (including keys a profile fences),
saves the shell's current values of the keys it is about to set or fence,
sets the profile and its fences, and records the state. `enver off` evaluates
`enver export --hook off`: it clears those keys, restores the saved values
(a key that was absent is removed again) and drops the state. The syntax
follows `--format bash|fish|powershell`, as for plain `export`. Every other
command goes to the binary unchanged, so `enver x work -- claude` behaves the
same inside and outside the hook. A failed `use` leaves the shell state
untouched and returns the binary's exit code.

The state lives in three shell variables that are not exported:
`ENVER_PROFILE`, `ENVER_EXPORTED` and `ENVER_SAVED` (the saved values, which
may include secrets of yours). Child processes do not inherit them, even
when Bash's `allexport` option (`set -a`) is enabled. The hook leaves that
option unchanged. `enver x` still sets `ENVER_PROFILE` for its own child,
and `enver current` prints `ENVER_PROFILE` or `none` when it is not run
through the function.
A nested shell started from a `use`d shell starts clean: `enver off` there
finds nothing to restore and `enver current` prints `none`. `enver use`
prints `✓ work applied (2 variables)` on stderr when stderr is a terminal,
and nothing otherwise; it silences load advisories and never asks, so use
`enver show` or `enver validate` to see them.

The function embeds the absolute path of the binary that printed it, so it
keeps working when `PATH` changes. After enver is moved or reinstalled
elsewhere, load the hook again with the same line (open a new shell or
re-run the `eval`). There is no hook for `cmd.exe`: it has no `eval` or
functions, and stays on `enver x` and `enver export`.

## Shims

`enver shim <profile> <cmd> --as <name>` writes a small script named `<name>`
that runs `<cmd>` with the environment of `<profile>` — the same as
`enver x <profile> -- <cmd>` with the arguments the script is given:

```sh
enver shim glm claude --as claude-glm
enver shim work kubectl --as kubectl-work --dir ~/bin
claude-glm --continue          # runs: enver x glm -- claude --continue
```

The script lands in `~/.local/bin` unless `--dir` names another directory;
that directory has to be on `PATH` for the name to be found on its own, and
the run says so on stderr when it is not. Like the hook, the script embeds the
absolute path of the binary that wrote it. On Unix it is a `#!/bin/sh` script
that `exec`s enver, so the child replaces the script's shell; on Windows it is
a batch file named `<name>.cmd` (a name already ending in `.cmd` is kept).
An existing file is never overwritten without `--force`. An installation
destination that is a symbolic link is refused even with `--force`.

Installation refuses a command that would resolve to the shim itself. Shims
created by this version also check the resolved command at launch, so a later
`PATH` change cannot make the wrapper launch itself. Use the real executable's
absolute path as `<cmd>` or pick a different `--as` name. To add the launch
check to an older shim, recreate it with `--force`.

## Global flags

```
enver --global / -g                       Write to the global config (see "Where changes are written" in profiles.md)
enver --local                             Write to ./.enver.yaml
enver --config <path>                     Override the global config file (read path; --global writes)
enver --key <path>                        Key file (or ENVER_KEY env, or the system keychain)
enver --no-local                          Ignore the ./.enver.yaml layer when reading
enver --no-expand                         Do not expand $VAR references
enver --chdir <dir>                       Run as if started from <dir> (.enver.yaml, relative --config and relative --file resolve against it)
enver --file / -f <path>                  Work on <path> as the whole config (no global or ./.enver.yaml layer); content pulled for it is stored in .enver/<file>/ beside it
enver --version / -h, --help
```

## Exit codes

A script can tell one kind of failure from another without reading the
message. `enver x` is the exception: it leaves with the exit code of the
command it ran, and its own refusals are the ones that start with `enver x:`
on stderr.

| Code | Meaning | Examples |
|---|---|---|
| 0 | Success | |
| 1 | Failure | A file could not be written; an internal error |
| 2 | Usage mistake | Unknown command or flag; a flag without its value or with a value it does not take; a wrong number of arguments; flags that cannot go together; `x` without `--`; `add`, or `edit` without `--editor`, outside a terminal; `edit --editor` with `EDITOR` unset or naming an editor that cannot be started; a weak passphrase refused by `keygen`; `keygen` outside a terminal without `--random` |
| 3 | Problem in the config | A file that cannot be read or parsed; a profile that is not there; an `extends` cycle; an import that would add a new key to a profile whose `extends` chain cannot be walked; a remote value that breaks the rules for pulled content; a write to a `./.enver.yaml` you have not allowed; an edited document that does not load or lost the profile named on the command line; an `add` or `edit --editor` save refused because the target file changed since it was opened; a value in a format this version cannot read; a profile whose `requires` names a variable neither the profile nor the environment supplies; `validate` found errors, or warnings under `--strict` |
| 4 | Key problem | No key when a profile holds encrypted values; a wrong key; a value encrypted for another key name; a `--key` file or `ENVER_KEY` that cannot be used; a keychain that is missing (moving to it) or refuses access; a refused key move or import over a different key |
| 5 | Remote problem | A fetch that failed; content the pull refused; a declaration tree that cannot be walked |
| 126, 127 | Only `x` | The command was found but cannot run (126), or was not found (127) |

`enver update` exits with 0 if up to date or the package manager succeeded,
1 if an update is available and requires manual installation, and 2 on error.
`enver update --check` keeps its own codes: 0 up to date, 1 update available,
2 error. `enver doctor` exits 1 when any check failed and 0 otherwise. A
cancelled `add` or `edit` leaves with 0 and writes nothing.
`enver edit --editor` whose saved document is refused, and not edited again,
leaves with 3 and writes nothing.

A refusal goes to stderr in at most two lines, and stdout stays empty. The
first line says what happened. A second line appears only when there is
something to do next, and it starts with two spaces and `hint: `:

```
enver: profile "glmm" not found
  hint: did you mean "glm"?
```

A hint that names an `enver` command is printed as a command line you can copy
and run as it is, and it repeats the global flags the command was started
with, right after its verb, so it reads the same files:
`enver pull --chdir DIR --config FILE llm`. When the next step is one
command, it gets a `hint:` line of its own, in a refusal and in a finding of
the `enver validate` report alike. When the next step is reasoning, or two
steps that are not one command to copy, it is a sentence printed as written
after the fact on the same line:

```
global: error: dev: extends "team/base" which does not exist (remote "team" is declared but its content is not pulled)
  hint: enver pull team
```

A value your own layers hold that the current key cannot read stops every
command that needs it — text and JSON `show` alike, `export`, `dotenv` and `x`
— with code 4. A value a remote supplied that your key was never meant to open
is reported per key instead: `show` carries a `(cannot decrypt: …)` row in
text and an `undecryptable` entry in JSON, while `x`, `export` and `dotenv`
refuse (see [`secrets.md`](./secrets.md#ciphertext-someone-else-wrote)).

## Preview and masking

With no profile arguments, the config's `default` is used. `enver show`
previews the resolved env (masked by default); `enver list` lists profiles.

### Comparing two profiles

`enver diff a b` resolves both profiles and prints what differs between
them: keys only one of them sets and keys both set to different values.
Keys come in sorted order, one block per key: `-K=V` is the value the first
profile has, `+K=V` the second's; a key only one sets shows that one line,
and a key both set to the same value prints nothing. Two profiles that
resolve to the same env print nothing and exit 0.

```text
-A=1
+A=2
-ONLY_BASE=inherited
+ONLY_PROD=own
```

Both sides follow the same [masking rules](#masking) as `show` unless
`--no-mask` is passed. `diff` compares the actual values before masking, so
two values that differ but get the same mask are still reported as different.
A key whose ciphertext cannot be read shows
`(cannot decrypt: …)` in place of its value, as `show` does. Keys and values
are escaped like the `show` text listing.

`--format json` carries the same differences in a structured shape:

```json
{
  "a": "base",
  "b": "prod",
  "only_in_a": {"ONLY_BASE": "inherited"},
  "only_in_b": {"ONLY_PROD": "own"},
  "changed": {"A": {"a": "1", "b": "2"}}
}
```

`a` and `b` are the two profile names; the three difference maps are omitted
when empty, so identical profiles carry the labels alone. Values are masked
in JSON as in text unless `--no-mask` is passed.

### Choosing keys

`enver show` can answer for single keys: `-k KEY` (or `--only KEY`,
repeatable) narrows the listing to the named keys, in text and JSON alike.
A key the profile neither sets nor unsets is refused before anything is
printed, with the nearest key or the list of keys there are as its next
step. The plaintext-secret warning counts only the keys shown.
`--keys-only` prints the names of the keys the profile sets, one per line
(sorted, no header, no unset rows, no warning) — a script can ask what a
profile carries without reading a value. `--keys-only` with `--format json`
is a usage mistake.

Text output escapes control and format characters in a key, value, comment,
reason or chain as `\xNN` / `\uNNNN`, so a YAML scalar spelling ESC or a
bidi override reaches the terminal as text. JSON, `export` and `dotenv`
keep their bytes: a parser or a shell reads them.

### Provenance

Every `show` line is annotated with the defining profile and layer
(`ANTHROPIC_MODEL=claude-sonnet-5  # from anth (global)`), so with multi-parent
`extends` you can see at a glance which profile actually won a key — a
variable picked up from `./.enver.yaml` is marked `(local)`, one from the
global config `(global)`, and one a pulled remote supplied `(remote:<name>)`,
which is how a swapped endpoint becomes visible. Keys the chain deliberately
excludes render as comment rows (`# DEBUG — unset by "prod"`, detailed in
[`dotenv.md`](./dotenv.md)).

### Listing profiles

`enver list` prints one row per profile, two spaces between columns:

```text
     PROFILE  EXTENDS  LAYER          OWN  TOTAL  DESCRIPTION
*    base     -        local, global  4    4      Base settings
     prod     base     local          1    3
```

`EXTENDS` lists the parents (`-` for none). `LAYER` names every layer the
profile has a copy in, topmost first: `local`, `global`, `remote:<name>`, or
`file` under `--file`. `OWN` counts the keys the profile sets itself, after
its unsets; `TOTAL` is the resolved profile's key count — `?` when the chain
does not resolve. `DESCRIPTION` is the profile's `description:` as resolution
folds it: the topmost copy that has one. A long `EXTENDS` list keeps the
whole parents that fit and ends with `…`. In `--format json` the same listing
carries `layers`, `description` and `requires` beside the counts; `requires`
is omitted when the profile requires nothing.

### JSON output

`--format json` carries the same provenance as a
structured `sources` map plus an `unsets` map with the same profile/layer
shape, so a machine reader can tell a deliberately unset key from an
accidental absence. A key whose ciphertext this key cannot read is reported
per key instead of rendered: `show` shows `(cannot decrypt: …)` on its row,
`--format json` carries an `undecryptable` map (`key → reason`) and leaves
those keys out of `env` entirely. JSON follows the same [masking rules](#masking)
as text unless `--no-mask` is passed; `enver export` and `enver dotenv` stay
unmasked. With no key, both formats refuse to print anything on stdout. A key
that is present but cannot read a value a remote supplied is the exception — it
degrades per key in both formats (see
[`secrets.md`](./secrets.md#ciphertext-someone-else-wrote)).
`enver list` marks a profile whose chain cannot resolve the same way — its
TOTAL cell reads `?` — while `--format json` errors instead of listing a
partial config. `show --format json` and `list --format json` carry a `requires`
list spelled as in the config (`~API_TOKEN`), omitted when empty; the text
`show` prints a `# requires: …` line under the `# profile:` line when the
composition requires anything.

### Styling

In a terminal, text output is styled: keys are bold, and every comment — the
`# profile:` header, provenance suffixes, unset rows — is dim. Styling is
emitted only when the output destination is a terminal; `NO_COLOR` and
`TERM=dumb` turn it off, so piped output (`enver show | grep`) stays plain.
`--format json` is never styled.

### Masking

A value counts as a secret when the key carries a leading `~` mark or the
value embeds credentials in a URL such as `postgres://user:pass@host` — a
key's name never matters (see
[`secrets.md`](./secrets.md#marking-arbitrary-values)). `enver show` masks
those values and `enver encrypt` seals them (use `--no-mask` to reveal); a
value already stored encrypted (`enc:v4:`) stays masked and is skipped by `encrypt`.
Plain URLs without credentials (`https://api.example.com`) are left alone.

`show` and `diff` also mask a value that incorporates a `~`-marked or
stored-encrypted value through variable substitution. This follows the
expanded value through chains of references, including across inherited
profiles: if `S` is a secret, `COPY=$S` and `HEADER=Bearer $COPY` are both
masked. A nonempty derived value shows only its byte length, such as
`(len=16)`, even if the destination key is also marked with `~`. An empty
value stays empty. `${MODE:-$S}` is masked only when it uses the secret
fallback (assuming `MODE` is public), and `${S:+configured}` can print
`configured` because it tests `S` without inserting it.

The same rules apply in text and JSON, including when `show -k` selects an
individual key. Pass `--no-mask` to reveal the resolved values. This only
changes the preview: it neither marks the derived key in YAML nor selects
it for encryption. An explicitly marked key whose value is still plaintext
is masked and, in text, annotated `~ marked, not encrypted`.
`enver validate` reports a URL credential stored in plaintext the same way it
reports such a marked key — a `plaintext-secret` warning, which `--strict`
turns into a failure.

### Export formats

`enver export` is always unmasked so `eval "$(enver export <profile>)"` applies
to the current shell. `--format fish` emits `set -gx K 'V'` for fish
(`enver export <profile> --format fish | source`); `--format powershell`
emits `$env:K = 'V'` for PowerShell
(`enver export <profile> --format powershell | iex`); `bash` is the default.
`--hook use|off` turns `export` into the shell hook's scenario: `enver export
--hook use <profiles...>` prints the script that applies a profile and records
the state, `enver export --hook off` the script that restores the shell. The
syntax comes from `--format`, and the previous state is read from
`ENVER_EXPORTED` and `ENVER_SAVED`; see [Shell integration](#shell-integration).
`show`/`list` also accept `--format json` for machine-readable output;
`show --format json` masks the same values as text unless `--no-mask` is
given, while `export` and `dotenv` are always unmasked.

Profile names may collide with subcommand verbs (`x`, `show`, `export`,
`dotenv`, `import`, `list`, `add`, `edit`, `remove`, `rename`, `duplicate`,
`default`, `validate`, `remote`, `pull`, `seal`, `publish`, `key`, `keygen`, `encrypt`, `decrypt`,
`update`, `completion`, `hook`, `current`); `enver x <name> -- <command>`
addresses such a profile directly.

## Remotes

The `remote` group manages remote configs and is the only thing that fetches
config: `remote add` and `remote update` fetch a source, validate it, and store
it as the lowest layer, so `show`, `x`, `list` and the TUI keep working offline
against the stored copy. (Only `enver update` reaches the network otherwise,
and never for config.)

```
enver remote add <source> [--as <name>] [--no-prefix] [--local|--global] [--file <path>] [--yes] [--dry-run] [--force] [--allow-private]
enver remote list [--refresh] [--allow-private]    merged view; never fetches without --refresh
enver remote update [name…] [--dry-run] [--force] [--allow-private]
enver remote diff <name> [--allow-private]         plan an update without applying it
enver remote rm <name>                             closest declaration, or -g/--local
enver remote pin <name> [ref] [--allow-private]    closest declaration, or -g/--local
enver pull [name…]                                 alias of remote update (same flags, same output)
```

`remote add` registers a source and fetches it now. The record name is derived
from the source: `github:owner/repo` takes the repository name (`presets`),
`gist:owner/id` takes `gist-<id>`; `https:` and `file:` sources have no
derivable name and need `--as <name>` (exit code 2). A derived name already
held by a record is refused; with an explicit `--as`, re-registering a name is
allowed — a takeover is confirmed when user patches sit under its prefix, and
`--force` accepts without asking.

After the plan is applied, `remote add` prints a trust screen:

```console
✓ presets ← github:team/presets @ v1.2.0 (commit 1f0c9ab)
  profiles: presets/anth, presets/glm, presets/base
  new hosts: cdn.example.net
  keys that can change what runs: presets/dev/PATH
  needs from you: ANTHROPIC_AUTH_TOKEN (presets/glm), DATABASE_URL (presets/base)
  hint: enver edit presets/glm, or enver import <file> presets/glm
  next: enver x presets/glm -- <command>
```

Lines with nothing to show are omitted; the screen is always printed.
`remote add` asks one question, `Add remote "presets"? [Y/n]`, only for a new
host (a host no saved record knows) or a key that can change what runs; one
question covers both. Outside a terminal it refuses unless `--yes` is passed
(exit code 2), naming the new host (`enver: remote "presets" declares a new
host cdn.example.net`) or the dangerous keys, with `hint: pass --yes to add the
remote without confirming`. `--yes` accepts and still prints the screen with
the `new hosts` line.

`--dry-run` on `remote add` and `remote update` prints the plan and writes
nothing. It skips confirmation prompts, not lookup, fetch or validation checks.
`remote diff <name>` prints the same plan for one registered record and writes
nothing:

```console
plan for remote "presets":
  fetch presets ← github:team/presets @ v1.2.0 (commit 1f0c9ab)
    profiles: presets/anth, presets/glm
  keep presets/base ← https://cdn.example.net/base.yaml
  sweep presets/old
  new hosts: cdn.example.net
  warning: …
```

Steps are `fetch`, `keep` and `sweep`; `profiles:` appears under fetch steps;
`new hosts:` and `warning:` lines only when there is something to show.

`remote list` is offline by default. It shows each GitHub ref's type and name,
`unpinned` for `HEAD`, or `unknown <ref>` for an unqualified ref with no saved
type. `--refresh` checks the selected branch, the default branch for `HEAD`
and commit pins, or the tag list for newer semver tags. Non-GitHub sources
are not checked. A refresh can identify an unknown type for that listing, but
it writes nothing and does not fall back to `HEAD` if a named lookup fails.
An empty registry prints `# no remotes registered; register one with enver remote add <source>`.
`remote list` reads the merged view and refuses `-g`/`--local`.

`remote pin <name>` pins the selected record offline to a downloaded
commit. The saved source URL and ref must match the selected layer's
normalized declaration, the commit must be usable, and the cached bytes
must match their checksum with no write pending. A source or ref mismatch
fails with exit code 3 and leaves the config, cached content, and sidecar
unchanged. A successful pin can keep that copy on the next update.

Run `enver remote update <name>` to refresh the selected source and review
its content before retrying. If a local `presets` declaration shadows the
global one, run `enver remote update --no-local presets` before retrying
`enver remote pin --global presets`. Older GitHub `HEAD`, branch, tag and
full-SHA copies without `revision_verified: true`, and fallbacks to the
moving `HEAD` URL, cannot supply a commit for pinning. An unchanged fetch
can still record revision verification. If there is no usable downloaded
commit, pin can suggest `enver remote pin presets <ref>` instead.

`remote pin <name> <ref>` sets the declared ref without downloading content
or changing the stored copy's provenance. For an unqualified GitHub tag,
it may save the tag selection separately in that same sidecar. Named GitHub
refs, including `refs/heads/<name>` and `refs/tags/<name>`, require a GitHub
API lookup that accepts `--allow-private`. `HEAD` and a full GitHub commit
SHA need no lookup. A branch selection is saved as `refs/heads/<name>` and
reported as tracking. Update the selected source to fetch the newly selected
ref.

`remote rm <name>` removes the closest declaration in the merged view, or an
explicit layer with `-g`/`--local`, and deletes the content only when no layer
still declares the name.

`remote update` updates the named records, or all of them, and prints a
per-record summary. Top-level GitHub branches and `HEAD` are fetched on each
update. GitHub tags and full-SHA refs without revision verification are
refetched, including nested copies. Older automatic tags without a recorded
commit are fetched by exact tag on update or re-add. An unchanged nested
branch or `HEAD` can still be kept if its source and checksum match and no
write is pending, even without revision verification. Older copies remain
usable offline if they pass the usual cache checks.
`pull` is the same command under another name: same flags, same output.
Its former modes are gone: `enver pull --list` exits 2 with
`enver: pull is an alias of remote update; list records with enver remote list`
and `enver pull --rm presets` exits 2 with
`enver: pull is an alias of remote update; remove a record with enver remote rm`;
`--as` and `--no-prefix` are unknown flags on `pull`.

A `file:<path>` source reads a local file with no network; the path is stored
absolute. `--allow-private` disables the private-address check for the current
command, not the record. It is accepted by `remote add`, `remote update`
(and `pull`), `remote diff`, `remote list --refresh` and `remote pin`; it is not
available on `remote rm`. See [`remotes.md`](./remotes.md#private-addresses).

For `github:` sources, enver resolves `HEAD`, branch, and tag refs to a full
commit SHA before downloading. A full SHA needs no API lookup for that ref.
A failed lookup or SHA download does not replace a saved snapshot.
Registering without `@ref` selects the latest semver tag, or tries the commit
behind `HEAD` if there is no eligible tag or the tag list is unavailable.
If neither yields a ref, only an add that is not replacing a saved snapshot
can download from the moving `HEAD` URL; it warns and records no commit.
See [GitHub sources](./remotes.md#sources) for details.

Use `@HEAD` to track the default branch,
`@refs/heads/release/next` to track a named branch, `@refs/tags/v2` to select a
tag, or `@<full-commit-sha>` to select a fixed revision. The same ref forms
work in YAML `ref`, including nested declarations. An unqualified GitHub
name is looked up as both a branch and a tag when its type is not known. If
both exist, qualify the name; if neither exists or the API fails, enver stops
without falling back to `HEAD`. An `https:` source registered without a ref
stays unpinned, and the command says so.

A fetched file may declare its own `remotes:` records, and one fetch brings
the whole tree it declares. Fetching a provider that declares the base it
extends stores both under the record's path, and the summary indents the
subtree:

```
✓ remote "ollama" ← github:someone/ollama-profiles at ref v2
  profiles: ollama/glm-models
  commit: 1f0c9ab
  ✓ remote "ollama/claude" ← github:someone/claude-base at ref v1
    added
    profiles: ollama/claude/default
    commit: 90e77c1
```

`ollama/glm-models` extends `ollama/claude/default` with no local wiring. The
tree updates, lists and removes through the top-level record: `remote list`
indents each declared child under its declarer, `remote rm` removes the
record's whole stored subtree, and an update names the children it added,
re-pointed or removed. Nested records are not registered in any config, so
completion never offers one and a nested path cannot be addressed by name.

Argument completion offers the registered record names, so `enver remote update <Tab>`
lists what can be updated, and `enver remote rm <Tab>` what can be removed.
Registration writes the global config; `--local` writes the project's
`.enver.yaml` instead, so the record travels with the repo. Under `--file`
registration writes the file (see
[`config.md`](./config.md#working-on-one-file)). A remote's profiles load as
`<name>/<profile>`; `--no-prefix` stores them under their bare upstream names,
and a re-fetch never changes the mode a record was stored with. `remote rm`
removes the closest declaration in the merged view (`-g`/`--local` target an
explicit layer) and deletes the content only when no layer still declares the
name. A re-registration that changes the source or the mode of a record your
patches sit under is a takeover: the command warns and asks first, and `--force`
accepts it without asking; a re-fetch that would replace content the sidecar
says came from another source passes the same gate. Records, projection, the
fetch gate, the divergence warning and the patch flow are documented in
[`remotes.md`](./remotes.md).

## Sealed configs

`enver seal --file team.yaml -o sealed.yaml` [seals](./glossary.md#seal) a
config and its pulled remotes into one editable file. Use `--file sealed.yaml`
with `show`, `list`, `x`, `export`, `dotenv`, `validate`, `edit`, or `add`
without network access, the source file, or its store. `--force` replaces an
existing output and discards offline edits in it.

Sealing combines copies of the same profile name and preserves inheritance.
Expressions expand after composition, not when the file is written. When
remote declarations survive, the snapshot has `sealed: 1` and per-profile
`restricted` lists that preserve their [trust rules](./remotes.md#trust).
Use a version of enver that supports that format both to create and to read
the snapshot. Do not use a versioned snapshot as a global or project config
layer or publish it as a remote.

Check a versioned snapshot with `enver validate sealed.yaml` or
`enver validate --file sealed.yaml`. Either form checks it offline as a
standalone snapshot, without merging it with other config layers. Validation
checks ciphertext structure without a key. Malformed ciphertext is a config
error (exit 3), with or without `--strict`, and the diagnostic does not print
the value. A clean result identifies the file as a sealed snapshot; it does
not authenticate or decrypt ciphertext or verify that a key can open it.
`--strict` also makes warnings fail.

No key is needed to seal. Commands that decrypt snapshot values fail if the
key cannot open the ciphertext, including `show`. See the
[offline workflow](./remotes.md#a-self-contained-config-for-ci) for an example
and how to replace older snapshots.

## Removed forms

> **Breaking:** the bare forms `enver <profile> -- <command>` and
> `enver <profile>` (preview) were removed. Use `enver x <profile> --
> <command>` to run, and `enver show <profile>` to preview. `enver run` was
> renamed to `enver x`.

> **Breaking:** `enver init` was renamed to `enver add` — `init` implied
> initialization, but the command only adds a profile.

> **Breaking:** `enver pull` is now an alias of `enver remote update`. Its
> `--as`, `--no-prefix`, `--rm` and `--list` flags were removed: register a
> source with `enver remote add`, list records with `enver remote list`, and
> remove a record with `enver remote rm`. `enver pull --list` exits 2 with
> `enver: pull is an alias of remote update; list records with enver remote list`,
> and `enver pull --rm presets` exits 2 with `enver: pull is an alias of remote update; remove a record with enver remote rm`.
