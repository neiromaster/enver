# CLI reference

All commands and global flags. Behavior details: [`config.md`](./config.md),
[`remotes.md`](./remotes.md), [`profiles.md`](./profiles.md),
[`dotenv.md`](./dotenv.md), [`secrets.md`](./secrets.md).

## Commands

```
enver x [profiles...] -- <command> [args...]  Run command with the composed profiles' env
enver show [profiles...] [-k key ...] [--keys-only] [--no-mask] [--format text|json]  Preview resolved env (masked by default)
enver diff <a> <b> [--format text|json] [--no-mask]  Show what differs between two resolved profiles (masked by default)
enver export [profiles...] [--format bash|fish|powershell] Print `export K=V` (unmasked, for eval)
enver dotenv [profiles...] [-o file] [--no-header] [--force]  Write the composed profiles to a .env file (with comments)
enver import <file> [profile] [--replace]              Import a .env file into a profile (--extends, --force)
enver list [--format text|json]          List profiles
enver add [name]                          Interactively add a profile
enver edit [profile] [--editor]           Edit a profile in the menu, or open its file in $EDITOR
enver remove [profile] [-y]               Delete a profile
enver rename [old] [new]                  Rename a profile (rewrites extends/default refs)
enver duplicate <src> [new]               Copy a profile (extends, env, comments)
enver default [profile] [--clear]         Set, show, or clear the default profile
enver validate [files...] [--strict]      Check config health, or named files by their own rules
enver pull [<source>|<name>] [--as name]  Fetch a remote config (--local, --no-prefix, --rm, --list, --force, --allow-private)
enver seal --file <file> -o <out> [--force]  Write the file and its pulled remotes as one self-contained config
enver publish --file <file> [--set|--clear]  Show, set, or clear the file's publish mark (--set validates softly)
enver allow [path]                        Trust ./.enver.yaml (or path) as it is now, so it loads
enver deny [path]                         Stop trusting ./.enver.yaml (or path)
enver trust list [--prune]                List trusted project files; --prune drops deleted ones
enver keygen [--random] [--force]         Passphrase-derived key; --random for a random key (CI)
enver encrypt [profile] [--all]          Encrypt secret candidates (--all: every value)
enver decrypt [profile]                   Decrypt values back to plaintext
enver update [--check]                    Update the enver binary; --check reports (0/1/2 exit codes)
enver completion <shell>                  Print the completion script for bash, zsh, fish, or powershell
enver completion install [--shell <shell>] [--print-path]  Install the completion script for your shell
```

Aliases: `run` = `x`, `ls` = `list`, `rm` = `remove`, `mv` = `rename`,
`cp` = `duplicate`.

Go install, npm and `install.sh` users run `enver completion install` once:
it writes the script for the shell in `$SHELL` where that shell loads it
from (`--shell` picks another, `--print-path` only shows the path). To wire
`enver completion <shell>` by hand instead, users
follow their shell's instructions; Homebrew and
`install.ps1` wire them automatically.

On an interactive terminal, `enver x` primes the tab title with the profile
label — the composed `base+slotA` when several profiles are given — before
exec, so the child's own title replaces it as soon as it sets one.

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

`enver update` applies the latest release, dispatching to the package
manager that owns the install (npm, brew, go install) or replacing a
directly-installed binary from GitHub releases after verifying its SHA-256.
Exit codes: 0 up to date, 1 update available (`--check`), 2 error. The new
binary is used on the next launch.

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

## Global flags

```
enver --global / -g                       Write to the global config (see "Where changes are written" in profiles.md)
enver --local                             Write to ./.enver.yaml
enver --config <path>                     Override the global config file (read path; --global writes)
enver --key <path>                        Key file (or ENVER_KEY env)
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
| 2 | Usage mistake | Unknown command or flag; a flag without its value or with a value it does not take; a wrong number of arguments; flags that cannot go together; `x` without `--`; `add`, or `edit` without `--editor`, outside a terminal; `edit --editor` with `EDITOR` unset or naming an editor that cannot be started |
| 3 | Problem in the config | A file that cannot be read or parsed; a profile that is not there; an `extends` cycle; an import that would add a new key to a profile whose `extends` chain cannot be walked; a remote value that breaks the rules for pulled content; a write to a `./.enver.yaml` you have not allowed; an edited document that does not load or lost the profile named on the command line; a value in a format this version cannot read; `validate` found errors, or warnings under `--strict` |
| 4 | Key problem | No key when a profile holds encrypted values; a wrong key; a value encrypted for another key name; a `--key` file or `ENVER_KEY` that cannot be used |
| 5 | Remote problem | A fetch that failed; content the pull refused; a declaration tree that cannot be walked |
| 126, 127 | Only `x` | The command was found but cannot run (126), or was not found (127) |

`enver update --check` keeps its own codes: 0 up to date, 1 update available,
2 error. A cancelled `add` or `edit` leaves with 0 and writes nothing.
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

Values are masked as in `show` — a `~`-marked value, ciphertext at rest and
credentials in a URL — unless `--no-mask` is passed. The comparison runs on
the values, so two secrets that mask to the same text are still reported as
different. A key whose ciphertext cannot be read shows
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
carries `layers` and `description` beside the counts.

### JSON output

`--format json` carries the same provenance as a
structured `sources` map plus an `unsets` map with the same profile/layer
shape, so a machine reader can tell a deliberately unset key from an
accidental absence. A key whose ciphertext this key cannot read is reported
per key instead of rendered: `show` shows `(cannot decrypt: …)` on its row,
`--format json` carries an `undecryptable` map (`key → reason`) and leaves
those keys out of `env` entirely. Values are masked as in text — a `~`-marked
value, ciphertext at rest and credentials in a URL — unless `--no-mask` is
passed; `enver export` and `enver dotenv` stay unmasked. No key at all is a
refusal in both formats, with nothing on stdout. A key that is present but
cannot read a value a remote supplied is the exception — it degrades per key in
both formats (see [`secrets.md`](./secrets.md#ciphertext-someone-else-wrote)).
`enver list` marks a profile whose chain cannot resolve the same way — its
TOTAL cell reads `?` — while `--format json` errors instead of listing a
partial config.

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
Masking applies to both `show` formats: the text listing and `--format json`
print the same mask, and `--no-mask` reveals the value in either; a marked
key whose value is still plaintext is masked and, in text, annotated
`~ marked, not encrypted`, while the file itself stays as it is.
`enver validate` reports a URL credential stored in plaintext the same way it
reports such a marked key — a `plaintext-secret` warning, which `--strict`
turns into a failure.

### Export formats

`enver export` is always unmasked so `eval "$(enver export <profile>)"` applies
to the current shell. `--format fish` emits `set -gx K 'V'` for fish
(`enver export <profile> --format fish | source`); `--format powershell`
emits `$env:K = 'V'` for PowerShell
(`enver export <profile> --format powershell | iex`); `bash` is the default.
`show`/`list` also accept `--format json` for machine-readable output;
`show --format json` masks the same values as text unless `--no-mask` is
given, while `export` and `dotenv` are always unmasked.

Profile names may collide with subcommand verbs (`x`, `show`, `export`,
`dotenv`, `import`, `list`, `add`, `edit`, `remove`, `rename`, `duplicate`,
`default`, `validate`, `pull`, `seal`, `publish`, `keygen`, `encrypt`, `decrypt`,
`update`, `completion`); `enver x <name> -- <command>` addresses such a profile
directly.

## Remotes

`enver pull` is the only command that fetches config: it fetches a source,
validates it, and stores it as the lowest layer, so `show`, `x`, `list` and the
TUI keep working offline against the stored copy. (Only `enver update` reaches
the network otherwise, and never for config.)

```
enver pull github:someone/llm-profiles --as llm  register a source and fetch it
enver pull gist:someone/abc123 --as llm          register a source and fetch it
enver pull file:./enver.yaml --as test           pull a local file as the consumer would
enver pull llm                                   re-fetch one remote
enver pull                                       re-fetch every registered remote
enver pull --list                                list records with their source and last pull
enver pull --rm llm                              remove the record and its content
enver pull llm --allow-private                   allow connections to private addresses
```

A `file:<path>` source reads a local file with no network; the path is stored
absolute. `--allow-private` turns off the refusal of private network addresses
for that pull; it is not stored in the record and is refused with `--list` and
`--rm`. Both are described in [`remotes.md`](./remotes.md).

Registering a `github:` source without `@ref` pins the record to the
repository's latest semver tag, or to the commit behind HEAD when the repository
has no tag, and the pull says so when it fell back to the commit or could not
pin the record at all; pass `@HEAD` to follow the branch as before. An `https:`
source registered without a ref stays unpinned, and the pull says so.

A fetched file may declare its own `remotes:` records, and one pull fetches
the whole tree it declares. Pulling a provider that declares the base it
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
tree re-fetches, lists and removes through the top-level record: `--list`
indents each declared child under its declarer, `--rm` removes the record's
whole stored subtree, and a re-pull names the children it added, re-pointed or
removed. Nested records are not registered in any config, so completion never
offers one and a nested path cannot be addressed by name.

Argument completion offers the registered record names, so `enver pull <Tab>`
lists what can be re-fetched or removed. Registration writes the global config;
`--local` writes the project's `.enver.yaml` instead, so the record travels with
the repo. Under `--file` registration writes the file (see
[`config.md`](./config.md#working-on-one-file)). A remote's profiles load as
`<name>/<profile>`; `--no-prefix` stores them under their bare upstream names,
and a re-pull never changes the mode a record was stored with. `--rm` removes
the closest declaration in the merged view (`-g`/`--local` target an explicit
layer) and deletes the content only when no layer still declares the name.
`--list` is the read-only freshness view:
each record with its source, whether it is pinned, and the commit and time of
its last pull. A re-registration that changes the source or the mode of a record
your patches sit under is a takeover: pull warns and asks first, and `--force`
accepts it without asking; a re-fetch that would replace content the sidecar
says came from another source passes the same gate. Records, projection, the pull
gate, the divergence warning and the patch flow are documented in
[`remotes.md`](./remotes.md).

## Sealed configs

`enver seal --file team.yaml -o sealed.yaml` [seals](./glossary.md#seal) a
config: it writes that file and the content pulled for it as a single
self-contained config, so a CI job reads it with `--file` offline, with no
store beside it. The sealed file is an ordinary, editable config; `--force`
overwrites an existing target, discarding the hand edits in it.

Every read command takes the result with `--file` — `show`, `list`, `x`,
`export`, `dotenv`, `validate` — and resolves each profile exactly as the
source did, since every profile of the view is written into it: the local ones
and the projected ones (`llm/base`) alike, each with the `extends` it resolves
through and the `unset` fences the view attributes to it. Its provenance
collapses to one layer (`file`), so the per-record `remote:<name>` annotations
the source showed are gone, and ciphertext a remote encrypted for its author —
a per-key `undecryptable` note in the source — becomes a hard error naming the
key: patch such keys with plaintext in the source before sealing. Values are
copied as they stand and no key is needed to seal. The refresh cycle, the two
repository layouts, every refusal and the `validate --strict` gate are in
[`remotes.md`](./remotes.md#a-self-contained-config-for-ci).

## Removed forms

> **Breaking:** the bare forms `enver <profile> -- <command>` and
> `enver <profile>` (preview) were removed. Use `enver x <profile> --
> <command>` to run, and `enver show <profile>` to preview. `enver run` was
> renamed to `enver x`.

> **Breaking:** `enver init` was renamed to `enver add` — `init` implied
> initialization, but the command only adds a profile.
