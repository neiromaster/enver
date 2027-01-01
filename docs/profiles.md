# Managing profiles

Interactive creation and editing, plus the non-interactive management
commands. Config format rules live in [`config.md`](./config.md).

## Creating profiles interactively

`enver add` walks you through a new profile and writes it into the write
target (see [Where changes are written](#where-changes-are-written)) — for a
new profile, the global config — keeping the keys and comments the profile
already holds, and leaving the file untouched when the session changes
nothing:

- **Profile name** — letters, digits, `-`, `_`; must start with a letter or
  digit. A bare name is your own; one `/` inside it names a remote's profile,
  `record/profile` (see [Remote-projected profiles](#remote-projected-profiles)).
  Pass it as an argument (`enver add glm`) to skip this prompt.
- **Extends** — one or more parents picked from a list of existing profiles,
  in inheritance order; reorder in place with `<`/`>` or `←`/`→`, confirm
  nothing picked for no `extends`. Skipped when no profiles exist yet. A pick
  that would form an `extends` cycle is rejected immediately; a chain value
  the picker cannot offer — a parent in the other layer, or a deleted one —
  shows up as a dimmed `(external)` row you keep or drop explicitly.
- **Variables** — for each, enter a name, a value, and an optional comment;
  leave the name blank to finish. A profile needs at least one variable or an
  extends.
- **Default** — optionally set as the default profile. The profile and its
  default setting are saved together; see [When a default change is refused](#when-a-default-change-is-refused).

The optional comment is stored as a YAML comment above the entry. It survives
`enver encrypt`, so you can keep a plaintext hint (e.g. a link to the secret
store) above an encrypted value — see [`secrets.md`](./secrets.md):

```yaml
profiles:
  glm:
    env:
      # get this token from https://vault.example/anth
      ~ANTHROPIC_API_KEY: enc:v4:argon2id:...
```

Env keys merge additively into an existing profile of the same name. If
nothing changes, `add` prints `no changes to profile "glm"` instead of a
write summary.

Adding to an existing profile merges: keys, comments and `unset` fences it
already holds stay, and the picked `extends` replaces the old chain. A save
that changes something lays out only the profile it writes the way the other
profile writers do — `env` keys in alphabetical order, quoting normalised, an
`unset` list on one line — while the comments above its entries and the other
profiles of the file stay as they were. Like `edit`, `add` refuses a new key in
a profile whose `extends` chain cannot be walked, and prints
`unset KEY lifted: a profile cannot both set and unset a key` when a typed key
defines a fenced one. A new profile left empty is refused:
`a profile needs at least one env var, an extends, or an unset`.

### Where changes are written

Mutating commands (`add`, `edit`, `remove`, `rename`, `duplicate`, `default`,
`import`, `encrypt`, `decrypt`) pick the file from the profile they change:

| Situation | File written |
|---|---|
| `--file <path>` | that file |
| `--local` / `--global` (`-g`) | `./.enver.yaml` / the global config |
| the profile is in one of the two files | that file |
| the profile is in both | on a terminal you pick the file; otherwise the command fails: `profile "dev" exists in both …; pass --local or --global` |
| a patch copy of a remote's profile | the global config, or `./.enver.yaml` when only that file declares the remote |
| a new profile, or no profile named (`encrypt` with no argument) | the global config |

`duplicate` writes the copy next to its source. `default --clear` clears the
file that sets a default (asking, or failing, when both do). A write or
removal summary names the file it changed: `✓ removed profile "glm" from
~/.config/enver/config.yaml`. A command creates the file it writes if it is
absent. When authoring locally, the `extends` picker lists
the merged view — local and global profiles plus the projected profiles of every
pulled remote; under `--global` it lists global profiles only (a global profile
must not extend a local one, which would break outside this directory), so a
remote-provided parent shows up there as a dimmed `(external)` row.

Profile completion follows the same split: read commands (`show`, `export`,
`dotenv`, `x`) complete against the merged view — both user layers plus every
remote-projected name — while mutating commands complete the profiles either
user file declares (the pinned one under `--local`/`--global`). `add` and
`edit` also offer the remote-projected names they can patch. On a read command every
position before `--` offers profiles (already-typed members drop out of the
candidates), so completion keeps working at every step of a composed run line.

## Editing profiles

`enver edit` opens a profile in an interactive menu where the profile's own
variables are listed and editable, while variables inherited through `extends`
are shown read-only (marked `(inherited)`) — change those in the profile they
come from. Nothing is written until you select **Done**. Press **Esc** in a
prompt to return to the menu. While the cursor is on a variable row, single
keys act on that row:
`e` (or Enter) opens its card, `d` deletes the variable, `~` toggles the
secret mark, and `u` toggles the
[unset fence](./glossary.md#fence-unset). An inherited row has no `d`; `~`
takes it over with its value, comment and sealed flag and the mark flipped
(the same takeover the **Secrets** menu makes) — a degraded row whose value
is a note is refused with `cannot decrypt: no key` — and `u` fences or
unfences it at once. On the profile's own row, `u` first asks the question
**Manage unsets** asks (answering yes deletes the variable and keeps the
fence), and deleting a variable whose fence stands prints the notice the
**Delete variable** picker prints. The cursor row shows its keys beside its
label, e.g. `enter/e edit · d delete · ~ mark · u fence`, in words that
follow the row's state (`~ unmark` when marked, `u unfence` when fenced, no
`d delete` on an inherited row). Everything is staged in the working copy
until **Done**; while the `/` filter is being typed these keys are plain
filter text, and in a multi-select picker they do nothing.

- **Add or edit a variable** — select an existing var to change its value or
  comment, or add a new one (name, value, optional comment, as in `add`).
- **Change extends** — pick one or more parents; the selection order is the
  inheritance order and can be rearranged in place (`<`/`>`, `←`/`→`).
  Confirming with nothing picked clears `extends`, a choice that would form
  an `extends` cycle is rejected when you commit, and chain values the
  picker cannot offer (other layer, deleted) show as dimmed `(external)`
  rows you keep or drop explicitly.
- **Toggle default** — set or clear this profile as the default. **Done**
  saves the default change together with any profile edits.
- **Secrets** — lists the profile's own variables (its marks open checked)
  plus the inherited ones it can take over. Selecting a parent's key
  materializes it as an own entry with its value, comment, and mark. A mark can
  be toggled here or with `~` on the row; typing the key without `~` into the
  card keeps the mark, since a plain name carries no information. Marks are
  staged like every other edit and saved with **Done**. Marked rows show
  their `~`. An own encrypted value is masked in its row (and decrypted first
  when a key resolves), while an inherited row carries no decryption state,
  so it may show the stored ciphertext. Select **Encrypt now** to request a
  separate encryption step after **Done**, even if the editor reports no
  changes. It does not run on cancellation or after removing the profile.
  With no key, enver asks on a terminal whether to create one; declining, or
  running without a terminal, leaves the values in plaintext and keeps their
  marks. If you did not select **Encrypt now**, a save that first marks a
  stored plaintext value offers to encrypt it, creating a key first if needed.
  See [`secrets.md`](./secrets.md#marking-arbitrary-values).
- **Delete variable** — remove one or more of the profile's own variables.
  Keys whose [fence](./glossary.md#fence-unset) would outlive them carry a
  `· unset` mark on their row, and deleting one says so before you leave the
  screen.
- **Manage unsets** — choose which keys this profile must never set. Declared
  fences open pre-checked at the top (`⊘ … (declared here)`); remaining own
  and inherited keys are candidates below. Inside the picker,
  `space`/`-`/`x` toggle. Declaring a fence shows in the menu immediately:
  a fenced key keeps its row but fades to dim — own rows and inherited ones
  alike stay listed, just visibly muted instead of active, while the value it
  no longer resolves to stays hidden from everywhere else (`show`, `x`,
  export). Fencing a key the profile also defines asks for confirmation —
  declining drops just that fence, not the rest of the pass. Adding or
  renaming a variable onto an already-fenced key lifts the fence with no
  question and says so (`unset KEY lifted: a profile cannot both set and
  unset a key`). Confirming with nothing checked removes every
  declared fence, behind its own confirmation. Leaving mid-edit offers to
  resume the toggles rather than discarding them. A fence outlives the
  variable it names — delete both separately if that is what you mean.
- **Delete profile** — remove the whole profile. It is refused while other
  profiles extend it, or if a YAML merge would keep the profile or restore an
  inherited default in the target file. If the profile is the default, a
  successful removal clears it (see `remove` below).

At the main menu, **Esc** exits if there are no unsaved edits. Otherwise,
answer yes to **Discard unsaved changes and exit?** to leave, or no to keep
editing. Cancelling writes nothing, creates no local patch, and prints no
save or patch summary.

**Done** reports `no changes to profile "glm"` if there is nothing to save.
If it saves changes, even if the only change is to the default, it reports
which profile and file it updated. If it removes the profile, it reports the
removal instead. Removing a local patch leaves the remote profile visible.

A profile must keep at least one variable, an `extends`, or an `unset`, so
**Done** is rejected on an empty profile.
**Done** also refuses a new key in a profile whose `extends` chain cannot be
walked (a parent no layer holds, or a cycle) — nothing can say whether the
key comes from a parent that stores it encrypted. The editor stays open and
prints the same refusal `enver import` gives; a key the profile already held
is saved as usual.

### When a default change is refused

`enver add` and interactive `enver edit` refuse to save a default change if a
YAML merge (`<<`) would leave a default in place when you try to clear it,
or if another entry refers to an anchor that would change or disappear.
The save stops before replacing the config file, so the original stays
intact. To retry, edit the YAML so `default` is a plain top-level entry:
move it out of the merge and replace any aliases to its anchor with
explicit values.

### If the config changes while you're editing

When `enver add` or `enver edit` (including `--editor`) tries to save,
enver checks whether the target file has changed, been removed, or been
created since it was opened. If so, enver refuses to save rather than
replacing the current file. If you're in the interactive edit menu, cancel
before running the command again. Reopen the current version and reapply your
changes. The file is not locked while you edit; avoid saving directly to it
from another editor at the same time.

### Editing a sealed snapshot offline

Use `enver edit --file sealed.yaml build` to change a build profile, or
`enver add --file sealed.yaml ci-build` to make a new profile that extends it.
The original config and pulled content are not needed. Supply the key
separately if you need to open or save encrypted values.

An edit to an existing restricted declaration keeps its restriction. A new
value you define explicitly in the child profile is local to that child.
Changing a secret mark is not the same as changing a restriction. To remove
a restriction from a declaration in a snapshot you trust, use `enver edit
--editor --file sealed.yaml` and delete the key's name from that profile's
`restricted` list without changing its `env` entry. See
[Editing and trust](./remotes.md#editing-and-trust).

### Editing the file in `$EDITOR`

`enver edit --editor` opens the file itself in `$EDITOR`, the way
`crontab -e` does, instead of the menu, and needs no terminal beyond the
editor's. With a profile named, the file is the one the profile lives in — or would
land in (see [Where changes are written](#where-changes-are-written)); with
no profile named, it is the default user config: the global config, or
`--local` / `--file` as pinned. That second form also repairs a config file
that no longer loads: `enver edit --editor` with no profile opens it anyway.

The editor works on a temporary copy, so the file stays as it was until the
document is accepted. When the editor exits 0, the saved document must pass
the check a load gives a user file and — when a profile was named — still
define that profile: removing or renaming a profile by hand is refused,
since `enver remove` and `enver rename` are the commands for it and also
rewrite what refers to the profile. A document that fails shows the reason
and, on a terminal, asks `Edit again? [y/N]`: `y` reopens the editor on the
same copy, with the refused edits in it so they can be fixed; anything else
cancels. Without a terminal there is nobody to ask, and the run ends at the
reason. A cancelled edit writes nothing and leaves with the code of the
problem (3 for a document that does not load or lost its profile); an
editor that exits non-zero or cannot be started saves nothing either.

A session that saves the bytes it was given changes nothing:
`no changes were made to ~/.config/enver/config.yaml`. A successful edit
prints `✓ saved ~/.config/enver/config.yaml`; the document is written
exactly as edited, comments and ordering included. `EDITOR` may carry the
program's arguments, split on white space with single or double quotes
holding a word together (`EDITOR="code --wait"`). Without `EDITOR` set the
command is a usage error (code 2) with a hint. A `./.enver.yaml` you have
not allowed is refused before the editor starts.

## Remote-projected profiles

A pulled remote contributes profiles under its record prefix (`llm/ollama`,
`llm/qwen`) without living in any file you edit: remote content is a read-only
base below your own layers. The rules that follow from that, and the commands
that carry them, are in [`remotes.md`](./remotes.md).

- **Patch with `add` or `edit`.** On a name only remote content provides, both
  open on the remote's keys: they are shown as inherited rows, the entries you
  make override them per key, and the save writes only your entries into the
  write target — the patch the feature exists for. A save that writes the
  patch names the remote in its summary. Once the copy exists the next `edit`
  opens on the same rows, and the copy's entries that override a remote key
  stay marked as overrides.
- **Remote content is never a write target.** The other mutators (`remove`,
  `rename`, `duplicate`, `default`, `encrypt`, `decrypt`) refuse a remote-only
  name and point at the patch copy; deleting remote content is
  `enver remote rm <record>`.
- **Patches in the other user layer keep the scope hint.** When the other user
  layer already declares the name, `add` refuses with the usual scope hint
  (re-run with `-g`, or without it) rather than writing a second patch that
  would shadow your own per key — a patch is written in the layer that owns it.
- **A prefixed name is addressed in full.** There is no bare-name matching:
  `enver x llm/qwen` runs it, and `llm/qwen` is what the pickers and completion
  offer.

Pulled content is replaced wholesale on every re-pull, so a patch is the only
way to make a remote profile yours: never hand-edit the stored file — it lives
in `$XDG_CONFIG_HOME/enver/remotes/` and the next pull overwrites it.

## Requires

A profile may declare the variables it expects its consumer to supply:

```yaml
profiles:
  presets/glm:
    requires: [~API_TOKEN, DATABASE_URL]
    env:
      K: v
```

`requires:` accepts a single name or a list; a leading `~` marks a variable
expected to be a secret. The launching commands — `enver x`, `enver export` and
`enver dotenv` — refuse before launching (exit code 3, stdout empty) when a
required variable is in neither the resolved profile nor the process
environment:

```console
enver x: profile "presets/glm" requires API_TOKEN, DATABASE_URL
  hint: enver edit presets/glm, or enver import <file> presets/glm
```

A variable exported in the shell closes the requirement silently. A `~` mark is
an expectation, not a prohibition: a required variable stored in the profile in
plaintext without the mark warns on stderr and the run continues:

```text
warning: profile "presets/glm" requires API_TOKEN as a secret; it is stored in plaintext
```

A marked or encrypted value warns nothing, and so does one supplied only from
the shell.

`enver show` prints a `# requires: ~API_TOKEN, DATABASE_URL` line under the
`# profile:` line when the composition requires anything; `show -k KEY` keeps
it. `show --format json` and `list --format json` carry a `requires` list
spelled as in the config (with `~`), omitted when empty.

`enver validate` reports, per profile, the required variables that neither the
profile nor the process environment supplies
(`warning: <profile>: requires API_TOKEN, DATABASE_URL`). In a checked file, a
`requires` name the same profile also sets in `env` or lists in `unset` is a
warning (`requires lists "A", which the profile also sets`), which `enver
validate --strict` fails. A profile that only declares `requires` is not
reported as empty. See [`remotes.md`](./remotes.md#validate) for the file
checks.

## remove · rename · duplicate · default

- **`enver remove [profile]`** — delete a profile. Refused while other
  profiles extend it (the error names the dependents); repoint or remove those
  first. If the profile is the default, a successful removal clears it. If a
  YAML merge would keep the profile or restore an inherited default in the
  target file, `remove` leaves the file unchanged and reports an error, not a
  removal. Pass `--yes` / `-y` to skip the confirmation prompt.
- **`enver rename [old] [new]`** — rename a profile and rewrite every
  reference in the same file: any `extends: old` in other profiles and the
  top-level `default` if it matches. Refused if the new name already exists.
  (References in the *other* layer are not rewritten; `validate` surfaces any
  extends that go dangling, and reports a default naming no profile.)
- **`enver duplicate <src> [new]`** — copy the source profile's own
  `description`, `extends`, `requires`, `unset`, and `env` entries, including
  secret marks and environment variable comments. The copy extends the same
  parents; their variables and requirements are inherited, not copied into
  the new declaration. The default profile does not change.
- **`enver default [profile]`** — with no argument, print the current default;
  with a name, set it in the file that holds the profile; `--clear` removes the
  default from the file that sets one. The
  effective default is the local file's `default` when set, otherwise the global
  file's — a project can pin its own default while keeping the user-level one as
  fallback. When the default that gets printed lives in the other file,
  `--clear` names that file and the command that reaches it instead of reporting
  nothing to clear.
