# Config

Config formats and layering rules. For commands see [`cli.md`](./cli.md);
remote configs live in [`remotes.md`](./remotes.md).

Global config lives at `$XDG_CONFIG_HOME/enver/config.yaml`
(default `~/.config/enver/config.yaml`). See
[`config.example.yaml`](../config.example.yaml) for a commented skeleton.

enver writes every file atomically (a temp file renamed into place) and
creates new config files with mode `0600` and new directories with `0700`,
since a config may hold plaintext secrets. Rewriting an existing file keeps
its mode, and a symlinked config is written at its target. `enver validate`
warns when a file other users can read holds `~`-marked values in plaintext.

```yaml
default: anth

profiles:
  anth:
    env:
      ~ANTHROPIC_API_KEY: sk-ant-...
      ANTHROPIC_BASE_URL: https://api.anthropic.com
      ANTHROPIC_MODEL: claude-sonnet-5

  local-proxy:
    extends: anth                 # inherit anth's env, override below
    env:
      ANTHROPIC_BASE_URL: http://localhost:8082
```

## Layers

enver resolves against a fixed stack, lowest first:

1. **remote content** — the pristine file of every pulled remote, projected
   into that remote's namespace (see [`remotes.md`](./remotes.md));
2. the **global** config above; and
3. the **local** `./.enver.yaml` in the current directory (no walk-up — only
   that one file).

The order holds no matter which layer declares a remote's record: a remote
never rises above your own config, so pulling one cannot silently change what a
hand-authored global profile resolves to.

Between the two user layers, env keys overlay per-key (local wins) and
`extends` lists concatenate as `[global…, local…]` (deduped), so local mixins
compose with rather than replace global ones. Use the local file for
project-specific overrides, or for profiles that extend global ones:

```yaml
# ./.enver.yaml — a project profile built on the global `anth`
profiles:
  dev:
    extends: anth
    env:
      ANTHROPIC_MODEL: claude-opus-5   # override just the model
```

### Trusting `./.enver.yaml`

The local file loads only while you trust it. A `./.enver.yaml` arrives with
every clone and every `git pull`, and it can patch your global profiles key by
key — send the request your API key goes with to another host, change the
default, set `PATH`. So enver remembers the exact content you allowed (a
SHA-256 in `trust.json` beside your config, mode 0600) and reads the file only
while it still has that content:

```text
enver allow                       trust ./.enver.yaml as it is now
enver allow ../app/.enver.yaml    trust another project's file
enver deny                        stop trusting it
enver trust list [--prune]        what you trust; --prune drops deleted files
```

`allow` prints what you are signing off: the file's profiles, its default, the
global or remote profiles it patches with the keys it overrides, and keys that
can change what runs.

A file you have not allowed, or one changed since, is handled like this:

- **on a terminal**, enver asks `./.enver.yaml is not trusted. Trust it?
  [y/N/s]` — `y` trusts and loads it, `N` (or Enter) skips it for this run,
  `s` shows the content first;
- **otherwise** (scripts, CI, pipes), and always for `show --format json`,
  `list --format json`, `export`, `dotenv` and shell completion, the file is
  skipped with one line on stderr:

  ```text
  enver: ignoring untrusted ./.enver.yaml (changed since last allow)
    hint: enver allow
  ```

Skipping is not an error by itself; a profile only that file defines is
reported as not found, with the same hint. enver's own writes to the file
(`add`, `edit`, `import --local`, `pull --local` …) keep it trusted, and a
write to a file you have not allowed is refused with exit code 3 until you
review it and run `enver allow`. A file named with `--file` is always trusted:
you named it. There is no environment variable to switch the check off — in
CI, read the config with `--file` or run `enver allow` as a step. The key is
the file's real path, so a symlinked `./.enver.yaml` is trusted through its
target.

Layering rules: `default` is overridden when set; an empty local `default:`
never clears the global default — clear it in the layer that set it with
`enver default --clear`; profiles union; a profile name stands for all its
copies, and each key is decided by its first mention — a value or an `unset` —
from the top copy down; the parents of all copies combine as
`[global…, local…]`, so a local parent takes priority over a global parent on
a shared key, and a parent several copies list keeps the place the topmost
copy gives it.

## Working on one file

`enver <command> --file team.yaml …` (short `-f`) works on that file as if it
were the whole config. Nothing else is read: not the global config, not
`./.enver.yaml`. Reads resolve the file and the content pulled for it; mutators
write the file; completion offers its profiles. A relative `--file` resolves
against the current directory, or against the `--chdir` directory when
`--chdir` is given.

A file that does not exist yet is created by the first command that writes
it, along with any missing directories (`enver import --file new/team.yaml
.env p`, `enver publish --file team.yaml --set`). Commands that only read —
`x`, `show`, `export`, `dotenv`, `list`, `seal`, `validate` — fail with
`config file <path> does not exist` instead of reading it as empty.

The layer flags are errors together with `--file`: `--config`, `--no-local`,
`-g`/`--global`, and `pull --local`. There is one layer, so the flags that
choose among layers have nothing to choose.

The records the file declares are pulled into `.enver/<file>/` beside it, not
into `~/.config/enver/remotes/` — one directory per file, named by the file's
full name, laid out like the shared store:

    team.yaml
    .enver/
      team.yaml/
        claude.yaml
        claude.meta

Add `.enver/` to `.gitignore`; enver does not manage it. Renaming or deleting
the file leaves `.enver/<old name>/` behind; it is removed by hand. Hints that
spell a command line carry `--file <path>`.

Completion sees `--file` only when it stands left of the cursor:
`enver show --file team.yaml <Tab>` offers the file's profiles;
`enver show <Tab> --file team.yaml` offers the default config's.

## Multiple parents

A profile can extend several parents to compose mixins — small,
single-purpose profiles combined into one:

```yaml
profiles:
  proxy:        { env: { ANTHROPIC_BASE_URL: http://localhost:8082 } }
  opus-models:  { env: { ANTHROPIC_MODEL: claude-opus-5 } }
  dev:
    extends: [proxy, opus-models]
    env:
      ~ANTHROPIC_API_KEY: sk-...
```

Precedence: parents are applied **left-to-right, so a later parent overrides an
earlier one** on a shared key; the profile's own env overrides all parents;
inheritance is transitive. The common single-parent form (`extends: anth`) is
unchanged.

A diamond where two parents both extend a shared grandparent, and one overrides
a key the other only inherits, can let the later parent's inherited value win
over an earlier parent's explicit override. This is consistent with the
left-to-right rule and does not affect orthogonal mixins; `enver validate` does
not warn on overlaps.

**Authoring multiple parents:** `add` and `enver edit` compose the full list —
parents are picked in order and reordered in place (`<`/`>`, `←`/`→`);
confirming with none picked means no `extends` (in `edit`, it clears the
existing chain). Several can also be set by editing the YAML
(`extends: [a, b]`) or via `enver import <file> <name> --extends a,b`.

## Suppressing variables (`unset`)

Inheritance is additive — a child can override an inherited key but not remove
it. A profile can also list keys enver must not set in the resolved
environment:

```yaml
profiles:
  bare:
    extends: anth
    unset: [ANTHROPIC_API_KEY]   # never set this key from the config
```

`unset` accepts a single key (`unset: ANTHROPIC_API_KEY`) or a list. It keeps
the key out of the profile's resolved env (so `show`, `export`, and `dotenv`
drop it) and out of what `enver x` overlays on your shell. It does **not**
remove a key your shell already exports: `enver x bare -- claude` leaves a
live `ANTHROPIC_API_KEY` untouched, and `eval "$(enver export bare)"` assigns
nothing for it. To actually delete a variable, remove it from your shell before
running enver. Env key and unset names must be valid identifiers
(`[A-Za-z_][A-Za-z0-9_]*`), optionally preceded by one `~` marking the variable
a secret candidate (meaningless on an `unset` entry — see
[`secrets.md`](./secrets.md#marking-arbitrary-values)): names ride unquoted
inside eval'd export lines, so enver refuses anything looser at config load, at
every write boundary, and at TUI input time — the same rule `.env` import
applies; `.env` files never carry the mark.
`$VAR` interpolation sees the shell's live value through an unset: a key enver
does not set is simply absent from the resolved env, so a reference to it
expands to whatever the shell exports — matching what the child process gets.
enver's own `ENVER_*` variables are the exception: interpolation never sees
them, so `${ENVER_KEY}` expands to an empty string. A value from remote content
sees no shell variables at all, and none of your secrets; see
[`remotes.md`](./remotes.md#trust).

A value may name its own key. It then starts from what the shell already
holds for that name, so a profile can put one directory in front of your
`PATH` without spelling out the rest of it:

```yaml
profiles:
  dev:
    env:
      PATH: "/opt/tools:$PATH"   # /opt/tools, then the PATH you started from
```

On Windows, where `PATH` lists directories separated by `;`:
`PATH: 'C:\tools;$PATH'`.

The braced forms see the shell's value the same way: `${PATH:-/usr/bin}`
falls back only when the shell sets no `PATH`. Only the value's own name
works like that. A reference loop through other keys is still a cycle and
expands to an empty string.

Unsets are layered like everything else. A profile name stands for all its
copies — remote content, the global file, the cwd file — and a key is looked
up in those copies from the top layer down: the first mention, a value or an
`unset`, decides. Only when no copy mentions the key do the parents count. So
a key the cwd copy defines beats the global copy's unset, and a cwd unset
hides a key the global copy sets. An unset also hides what any parent brings,
whichever layer the parent comes from: to keep an inherited value a lower
copy unsets, set the key in the higher copy itself. Along extends chains a
profile's own unset strips what its ancestors supplied, while a sibling parent
listed alongside contributes fresh values regardless of unsets inside the
other parent's branch.

Author `unset` in YAML like multi-parent `extends` — a single name or a list,
never a mapping (`enver edit` manages the list too — see **Manage unsets** in
[`profiles.md`](./profiles.md#editing-profiles)). One copy may not both set
and unset a key: the file fails to load (`profile "dev" both sets and unsets
"K"; keep one`), and a pull refuses remote content that does it. A cross-copy
pair — say a local unset hiding a global definition — is the rule above and
draws no warning.

`enver validate` warns `layer-semantics-changed` where older releases resolved
a profile differently: one copy that sets and unsets a key (the warning names
the file the load refuses); several copies that list the same parent, which
now keeps the place the topmost copy gives it; and an unset in a copy that now
also hides a value a parent brings from a higher layer. On
Windows, where env names are case-insensitive, unset matching is
case-insensitive too.
