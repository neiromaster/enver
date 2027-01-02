# Remotes

Remote configs: the `remote` command group (registering sources, prefix
projection, nesting, the fetch gate, trust), authoring a file to publish, and
`validate`. `enver remote add` and `enver remote update` (`enver pull` is an
alias of the latter) fetch and store content. `remote diff` and
`remote list --refresh` can contact sources without updating the store.
Layering and merge rules are in [`config.md`](./config.md); commands in
[`cli.md`](./cli.md).

## Remotes

A remote is a config file someone else publishes — typically in a GitHub repo —
that enver fetches on request and stores locally. Resolution never touches the
network: `show`, `x`, `list` and the TUI use only the copies on disk.

[Records](./glossary.md#record) live in the `remotes:` section of a config
file, layer-scoped like everything else:

```yaml
remotes:
  llm:
    url: github:someone/llm-profiles
    ref: v2
```

The record **name is the key** for everything: it prefixes the remote's
profiles, names the stored content file, and addresses the record in the
`enver remote` commands. A name is single-level (`[A-Za-z0-9][A-Za-z0-9_-]*`, no `/`);
record names that differ only in case, or match a reserved Windows device name,
are refused because the name becomes a file name.

Records merge across layers by name: a local record replaces the global one
**whole** — URL, ref, pull mode and `allow_keys` — while a record no higher layer redeclares
survives. The URL is not the key, so the same source may be registered under
two names (one pinned, one tracking a branch) and the two namespaces never
interact. The fields are:

- `url` — the source (required); see below for the accepted forms.
- `ref` — optional; selects a branch, tag or commit for a GitHub source, or a
  revision for a gist. On a plain HTTPS source it is only a label (see below).
- `no_prefix` — optional; the pull mode the content was stored under, `true`
  when `enver remote add --no-prefix` registered it.
- `allow_keys` — optional; the keys that can change what runs which you let
  this record's content set (see [Trust](#trust)).

### Sources

- `github:owner/repo[/path][@ref]` — one file in a public GitHub repo. `path`
  defaults to `enver.yaml` at the repo root. `@HEAD` tracks the default branch,
  `@refs/heads/release/next` tracks the named branch, `@refs/tags/v2` selects a
  tag, and a full 40-character commit SHA selects a fixed revision.
  Registered without a ref, the record is pinned to the repository's highest
  semver tag: a tag shaped `[v]N.N.N[-pre]` with the numbers compared
  numerically, a release above its own prerelease, prerelease identifiers
  compared field by field (numeric ones ranked below alphanumeric, a shorter
  prerelease below its prefix), other shapes ignored, and the lexicographically
  greater spelling of a tied version kept. If the list has no eligible tag,
  enver tries the commit behind `HEAD`. If the list cannot be fetched (for
  example, because of a rate limit), enver also tries `HEAD` and warns if it
  pins to that commit instead. If that lookup fails too, `remote add` without
  a ref can download from the moving `HEAD` URL only when it is not replacing
  a saved snapshot. It warns, leaves the record unpinned and records no
  commit. Once a tag is selected or a SHA is known, a subsequent lookup or
  download failure is an error, not a reason to fall back. Default pinning
  happens only at registration; an update never rewrites a record's ref.
- `gist:owner/id[/file][@revision]` — one file in a GitHub Gist; `file` defaults
  to `enver.yaml`. A gist has no branches, tags or HEAD, so `revision` must be
  full 40-character lowercase revision SHA. An explicit revision needs no API
  lookup. Without one, enver looks up the current revision and downloads from
  its revision-specific URL without pinning the declaration. If the lookup
  fails or returns no valid revision, enver tries the unpinned URL and records
  no commit. A secret gist works the same way: the raw file is fetched
  anonymously, and anyone holding the id can read it.
- `https://…` — used directly as the download URL. A trailing `@ref` is
  split into the record's `ref` at registration, but on a plain https source
  that ref is **label-only metadata**: it is compared by the divergence check
  and reported by an update, never appended to the URL — what such a source serves
  is whatever the address serves. A gist raw URL works as an ordinary https
  source and gets no revision tracking — the `gist:` form is what records the
  revision a fetch served. Registered without `@ref`, the record gets no ref,
  and the update warns that it is unpinned and its content is whatever the
  address serves.
- `file:<path>` — a local file read with no network, stored under a record
  like any source. The path is stored absolute: a relative path given on the
  command line is resolved against the current directory at registration, and
  a `file:` declaration elsewhere that carries a relative path is refused at
  fetch. A `file:` path takes no `@ref`, and a record that pins a ref on it is
  refused. It is meant for seeing a published file as a consumer would before
  publishing it: for the record, hosts contacted is empty and the host policy
  is not consulted, and the tree limits (record count, total bytes, depth) do
  not count the `file:` record itself — records declared inside the file are
  fetched over the network and checked by the usual rules. The read limit is
  8 MiB per file, and each fetch re-reads the file from disk. Its content and
  sidecar are stored like any record's.
- `http://` is rejected, and so is every other network scheme: enver fetches
  network sources over https only. `file:` is the one local exception.

`remote add` derives the record name from the source: `github:owner/repo`
takes the repository name (`presets`), `gist:owner/id` takes `gist-<id>`. An
`https:` or `file:` source has no derivable name, so `--as <name>` is required
for it. A derived name already held by a record is refused; pass `--as <name>`
to register it under another name. With an explicit `--as`, re-registering a
name is allowed.

An unqualified GitHub name such as `release/next` can be a branch or a tag.
When enver first needs to resolve it, it asks GitHub for that exact branch and
that exact tag, not a list of tags. If both exist, choose
`refs/heads/<name>` or `refs/tags/<name>` explicitly. If neither exists or a
lookup fails, the operation fails before writing that record; it does not fall
back to `HEAD`. A qualified name checks only the selected type. Once enver
records that type for a source, it does not switch a missing branch to a tag
with the same name, or vice versa.

When fetching a `github:` source, enver resolves `HEAD`, a branch, or a tag
(including an automatically selected tag) to a full commit SHA before
requesting the file at that SHA. If the branch moves between those requests,
it does not change which revision enver downloads. A full SHA in the
source or declaration goes straight to the download without a GitHub API
lookup for that ref. Apart from the initial registration fallback above,
a failed lookup or download stops the operation without replacing the
saved snapshot.

All network sources use the same HTTPS download rules and 8 MiB per-file
limit. When planning a fetch, enver checks host policy before looking up a
revision or downloading content. It resolves versions only for `github:` and
`gist:` declarations, and only when needed. It keeps the declared source form
rather than replacing it with the download URL. A literal HTTPS URL never
triggers a provider lookup or gains a recorded revision, even when it points
to the same raw file as a provider declaration.

Use these forms after `@` in a `github:` source, as a YAML `ref` (including
for nested records), or as the argument to `remote pin <name>`. Ref names take
letters, digits, `.`, `_`, `+`, `~`, and `-`; GitHub names can also contain
slashes between nonempty segments. Neither `.` nor `..` is a valid segment.
A gist revision must be the full 40-character lowercase SHA.

### Private addresses

`enver remote update` (and any other command that fetches) refuses to connect
to a private network address unless `--allow-private` is passed. The refused
ranges are loopback (`127.0.0.0/8`,
`::1`), link-local (`169.254.0.0/16`, `fe80::/10`, link-local multicast),
CGNAT (`100.64.0.0/10`), private (`10.0.0.0/8`, `172.16.0.0/12`,
`192.168.0.0/16`, `fc00::/7`) and unspecified (`0.0.0.0`, `::`). An
IPv4-mapped IPv6 address is judged as its IPv4 address.

The check is on the address the connection actually goes to, not on the host
name: a name that resolves to a private address is refused before anything
connects, a name that resolves to several addresses connects only to the
public ones, and a redirect whose target is a private literal address is
refused before it is followed. The message names the record and the address
it refused, and suggests the flag; the update leaves with exit code 5, a remote
problem:

```console
$ enver remote update llm
enver: remote "llm" points at a private address (10.0.0.5); pass --allow-private
```

`--allow-private` disables that address check for the current command. It is
not stored in the record. It is available on `remote add`, `remote update`
(and `pull`), `remote diff`, `remote list --refresh` and `remote pin` when it
looks up a named GitHub ref. `remote rm` does not accept it. The redirect
rules are unchanged by this flag: enver refuses redirects to plain HTTP or a
different host or port. Downloads at a specific GitHub commit or gist revision
also refuse redirects that change the request path or query.

### Prefix projection

At load, each remote's profiles are renamed `<name>/<profile>`: `llm` publishes
`ollama` and `qwen`, you address `llm/ollama` and `llm/qwen`. The rename happens
in memory, so the stored file stays byte-identical to what the source serves —
you can `diff` it against the URL and see exactly what you trust. A record whose
content was never fetched contributes no profiles, and nothing complains until
something names one: a reference to an unpulled remote's profile fails like any
missing profile, with the hint naming the `enver pull <name>` that supplies it
(see [`validate`](#validate)). A record nothing references yet
is silent by design. (A declared child with no stored content is the exception
— see [Nested remotes](#nested-remotes).)

- An `extends` target resolves inside the file's own namespace: a bare name one
  of its profiles defines, or a `record/...` name under a record that file
  itself declares. Everything else — your profiles, another record's
  projection, the name the file was pulled under — is out of namespace, and a
  target outside it is refused at fetch and errors at load, naming the file and
  the target. A base a file needs therefore travels with it: the author
  declares it in the file's own `remotes:` section (see
  [Nested remotes](#nested-remotes)). Composition across the boundary is yours
  to write: a local profile may extend a projected name, and a local profile
  with the same name as a projected one patches it per key — your keys win,
  the remote's other keys survive. The patch does not have to start blank:
  `add` and `edit` on a name only the remote provides open on the remote's
  keys, shown as inherited rows, instead of refusing, and save only the entries
  you made.
- `unset` entries are env keys, not profile names — never rewritten. A
  remote copy's `unset` counts like any other mention: your patch's own keys
  win over it, but a value your patch only inherits does not. With the remote
  `dev: {unset: [K]}` and your patch below, `K` stays unset even though `mine`
  sets it:

  ```yaml
  profiles:
    llm/dev:
      extends: mine     # mine sets K, the remote's unset still hides it
    mine:
      env:
        K: mine
  ```

  To keep the value, set `K` in the patch itself (`llm/dev: {env: {K: …}}`).
  `enver validate` warns about such an unset (`layer-semantics-changed`), since
  older releases let the inherited value through.
- Secret marks (`~KEY`) ride through untouched, so a patch you write over a
  marked remote value stays masked and remains an encrypt candidate.
- A remote's `default:` is discarded: which profile is default is your decision,
  not the author's.
- A `remotes:` section inside remote content declares that file's own subtree:
  a fetch stores each declared record under the fetching record's path, and
  projection drops the section, so the declarations never join your registry —
  your own `remotes:` section stays the only thing that registers a record you
  can address (see [Nested remotes](#nested-remotes)).
- Control characters are stripped from every remote-sourced name, value and
  comment — they reach terminals, error messages and completion candidates.

`enver remote add <source> --as <name> --no-prefix` stores the record without a
prefix, so its profiles keep their bare upstream names. That is deliberate
blending, for a team-standard config meant to merge into your namespace: an update
warns about every upstream name that collides with a profile you already have,
on every update, first or repeat. When two `--no-prefix` remotes define the same
name, the fold runs in sorted record order — the later record wins — and load
says so. A record's pull mode is stored in it, so re-fetching never re-asks.

### Nested remotes

A fetched file can declare its own `remotes:`, and one fetch of it — a
`remote add` or a `remote update` — brings the whole tree. A provider config
that declares the base it extends brings both:
its own `model` and the base's `default` land as `ollama/model` and
`ollama/claude/default`, with the `extends` between them rewritten to the
composed names. An update checks each fetched file and validates the composed
plan before applying it, so a fetch or validation failure leaves the store
and declarations unchanged. A failure during writes is different: changes
already written are not rolled back. See [Stored content, and what pull
guarantees](#stored-content-and-what-pull-guarantees) for recovery.

A fetched file may not declare a nested `file:` source: a fetch refuses such
a declaration, since a remote file must not make enver read local files. Only
a top-level record in your own config may be `file:`.

Scoping is lexical. A file sees its own profiles, bare names, and the subtrees
of the records its own `remotes:` block declares — nothing else: not your
profiles, not its siblings, not the name it was pulled under. Prefixes compose
at boundaries and never leak inward: every file is written in its own
coordinates, and it stays correct no matter what it is pulled under or how
deep. A `no_prefix` record inside a tree removes just that boundary's segment:
a no-prefix `claude` under prefixed `ollama` lands its profiles directly under
`ollama/`, and at the top level it lands them bare.

The stored tree mirrors the record paths — `remotes/ollama.yaml` plus
`ollama.meta`, and beside them a directory `ollama/` holding
`ollama/claude.yaml` plus `claude.meta` when the record declares a child.
Each record has its own sidecar, so a child carries its own commit and pull
time, and provenance names the exact record (`remote:ollama/claude`). A nested
record is not registered anywhere: your config's `remotes:` section holds
top-level records only, and the CLI addresses only those — `enver remote update ollama`
refreshes the whole subtree, `enver remote update ollama/claude` is not a thing,
and `enver remote rm ollama` removes the whole stored subtree with the record.

Renaming never touches a file. Register or update a provider under a different name
(`--as my-ollama`) and the whole subtree moves wholesale —
`my-ollama/claude/default` — with only the prefix changed: prefixes are
applied in memory, and the stored bytes stay byte-identical to what the
sources serve.

Each record has its own stored copy and freshness. A sibling that needs the
same base declares its own record. Within one tree update, records that need
the same download URL under the same redirect rules share one download.
A download under the ordinary HTTPS rules cannot stand in for one bound to a
specific revision. Sharing a download does not refresh kept copies:
`ollama/claude` and `zai/claude` can still sit at different revisions.

An update syncs the subtree to the parent's current declaration. Newly
declared children are fetched, as are children whose URL or ref changed. A
saved copy also cannot be kept if the sidecar records a different source form.
For example, `github:` and a literal HTTPS URL are different sources even
when they resolve to the same URL and ref. Children the declaration dropped
have their stored files deleted — they are reproducible cache, and each deletion
is listed in the update output. An unchanged child can be kept (`keep` in the
plan) even if its upstream branch moved. A fixed GitHub tag or commit can also
be kept at the top level. To keep a copy, the sidecar must match the declared
source, the file must match the saved checksum, and no write may be pending.
GitHub tags and full-SHA refs also require a verified revision, at any depth.
An unchanged nested branch or `HEAD` with known source identity can be kept
without verifying its revision or contacting GitHub. Keeping its bytes does
not verify its commit. If a copy cannot be kept, enver fetches a fresh one.
A declaration tree that loops back to the same source is refused, naming the
chain of records. A short GitHub ref and its qualified equivalent are the same
source once the ref type is known. A `github:` declaration and a literal HTTPS
child with the same raw URL and ref are distinct sources, so that match alone
is not a cycle. A chain deeper than 8 records is refused.

The 64-source limit and 16 MiB content budget are per tree and include kept
copies. They count distinct declarations by source form, normalized source URL,
and ref, not by download URL or resolved revision. A short GitHub ref and its
qualified equivalent count once after enver knows the ref type; a short ref
with no saved type still requires a branch-or-tag check. A branch and a tag
with the same name count separately even if they resolve to the same commit
and share a download. If a source is both kept and downloaded, the fresh
size counts, regardless of record order. Exceeding a tree limit stops the
plan before any writes. A `file:` record itself is not counted against the
record, byte or depth limits.

Loading never touches the network. A declared child whose stored content is
missing contributes no profiles and warns, naming the `enver pull` command
that fetches the subtree again.

### Stored content, and what pull guarantees

- **Content** lives in `$XDG_CONFIG_HOME/enver/remotes/` at each record's
  path — `ollama.yaml`, and `ollama/claude.yaml` for a nested record — one
  file per record, replaced whole whenever its bytes change (temp file plus
  rename). It is config, not cache: XDG cache is disposable by
  convention, and deleting it must never silently change what `enver x`
  exports. Under `--file` the same content and sidecars live in
  `.enver/<file>/` beside the file (see
  [Working on one file](./config.md#working-on-one-file)).
- **Provenance** lives in a machine-local [sidecar](./glossary.md#sidecar),
  `remotes/<name>.meta`: the fetched URL and ref, the source form (such as
  `github:` or literal HTTPS), the GitHub ref type when known, the recorded
  commit, the pull time, and the `sha256` checksum of the stored bytes.
  For a new `github:` fetch, a recorded commit means enver requested the file
  at that SHA, not at a moving ref. The checksum checks that the local file
  matches its sidecar; it is not a signature and does not authenticate the
  publisher or independently prove which commit served those bytes. The
  sidecar keeps machine-local state out of a checked-in `.enver.yaml`.
- **A fetch is the validation gate.** Before replacing anything a fetch checks the
  fetched file: it must parse, carry valid env names and unsets, have no
  profile that sets and unsets the same key, hold no in-file `extends` cycle, and contain only `enc:v4` encrypted values whose
  KDF parameters parse within the caps (with a count cap on encrypted values).
  A refused upstream fails the fetch and leaves the record, the content and the
  sidecar exactly as they were.
- **Config paths that overlap the remote store.** Before applying changes for
  a record, `remote add`, `remote update` (including `pull`), `remote pin`,
  and `remote rm` check for overlaps with the global or project config, or
  with the standalone config selected by `--file`. The check covers stored
  content, sidecars, `.pending` markers, and subtrees the operation would
  remove. It checks filesystem aliases, including hard links and symlinks used
  to reach the config. A detected overlap gives `config file overlaps its cache`
  before that record's changes are written. A config such as `custom.yaml`
  can still live inside the store if it does not overlap those paths. If you
  see this error, select or move the config to a non-overlapping path before
  retrying.
- **Concurrent config edits.** If `remote add` or `remote rm` needs to rewrite
  a declaration, it refuses the write if the target config has changed since
  it was read. For example, an add that was downloading does not overwrite a
  pin saved meanwhile. Review the current declaration before retrying. An add
  can report the conflict after writing stored content or sidecars; those
  writes are not rolled back.
- **Interrupted writes and mismatched bytes.** enver marks a replacement as
  pending before writing it and clears the marker after saving the matching
  sidecar. A pending copy or one whose bytes do not match its saved checksum
  is skipped during offline resolution, and an update refetches it instead of
  keeping it. Writes are not rolled back as a group: a failure can leave some
  files changed. Fix the cause of the failure, then run
  `enver remote update <name>` to recover, naming the top-level record even
  if the affected copy is nested.
- **Case-only renames.** Changing only the spelling's case (for example,
  `Team` to `team`) preserves pending and previously fetched tag selections.
  If the update is interrupted, retry using the name in the declaration;
  the selections survive the interruption. If the record changed in the
  meantime, review its current state before retrying.
- **Source divergence.** The offline check compares a copy's sidecar with its
  current declaration, including declarations inside a parent remote. After a
  change to the source form, URL or ref, a copy that still matches its checksum
  can serve with a warning until you update it. Content with a missing,
  unreadable, or invalid sidecar is skipped. Run `enver remote update <name>`
  for the top-level record to fetch a usable copy.

#### Migrating older stored copies

A checksum-free copy is not necessarily a legacy copy. If the sidecar records
`source_form`, `revision_verified: true`, or a non-empty `ref_kind`, the missing
checksum makes the copy unusable offline, even if its source matches the
declaration.

An older sidecar without `source_form` does not need to be rewritten just for
that field. A saved GitHub ref type still identifies a `github:` source. Without
that type or a `source_form`, an older copy can still load offline if it meets
the usual checks, but a `github:` update refetches it instead of keeping it.
For example, the old sidecar cannot tell whether a nested `HEAD` copy came from
`github:` or a literal raw HTTPS URL with a `HEAD` label. A fresh fetch records
the source form.

An older sidecar without `source_form` may also be ambiguous between `gist:`
and literal HTTPS, but only if a valid `gist:` source could produce the exact
URL and ref. On `https://gist.githubusercontent.com`, that means
`/owner/id/raw/file` with no ref, or `/owner/id/raw/revision/file` with a ref
identical to the 40-character lowercase hexadecimal revision in the path.
URLs with a query string, fragment, or invalid `gist:` path components do
not trigger this migration.
An otherwise usable copy can still load offline. Run `enver remote update
<name>` for its top-level record to refetch under the declared source's
redirect rules and record the source form. Once the update saves it, the
ambiguity no longer forces a refetch.

A genuine legacy sidecar without a checksum can still be used offline if its
saved source matches the current declaration and no separately selected tag
supersedes it. A saved commit or tag selection alone does not make the
sidecar modern. enver warns once per command when it uses one or more such
copies, including when you run bare `enver` in a terminal.
`enver remote pin <name>` cannot pin from their saved commits until those
copies have been updated and verified against their new checksums.

To repair a damaged copy or migrate a legacy one, run
`enver remote update <name>` for the affected top-level record (add
`--file <path>` if you use a separate config file), or omit the name to update
all records. The first applied update refetches copies without a checksum,
including nested ones, rather than calculating checksums from the old files.
A tracked branch may have moved since the previous fetch, so review what
changed before using the refreshed profiles. `--dry-run`, `remote diff` and
`remote list` do not migrate stored copies.

Older GitHub `HEAD`, branch, tag and full-SHA copies cannot supply a commit
for `enver remote pin <name>` without a ref unless their sidecar has
`revision_verified: true`. A saved commit and a matching checksum do not
show that enver downloaded the file by SHA.

Run `enver remote update <name>` to refresh the affected top-level record.
For `HEAD` or a branch, enver resolves the current tip and downloads by SHA.
For a tag or full-SHA record without revision verification, it downloads by
SHA before it can keep that copy on later updates. This includes copies
originally added by SHA and automatically selected tags that never recorded
a commit. An older automatic tag is resolved as `refs/tags/<name>` on update
or when re-adding the same tag. A successful fetch records revision
verification even if the bytes and commit are unchanged. Review the
refreshed content before pinning without a ref.

An otherwise usable copy can still load offline. Keeping an unchanged nested
branch or `HEAD` with known source identity does not verify its revision.

## The remote command group

```
enver remote add <source> [--as <name>] [--no-prefix] [--local|--global] [--file <path>] [--yes] [--dry-run] [--force] [--allow-private]
enver remote list [--refresh] [--allow-private]    merged view; never fetches without --refresh
enver remote update [name…] [--dry-run] [--force] [--allow-private]
enver remote diff <name> [--allow-private]         plan an update without applying it
enver remote rm <name>                             closest declaration, or -g/--local
enver remote pin <name> [ref] [--allow-private]    closest declaration, or -g/--local
enver pull [name…]                                 alias of remote update (same flags, same output)
```

`file:<path>` is described under [Sources](#sources); `--allow-private` under
[Private addresses](#private-addresses).

Registering with `remote add` writes the **global** config, because a record is usually personal
machine setup; pass `--local` to write the project's `.enver.yaml` instead, so
the record travels with the repository. Under `--file` registration writes
the file itself (see [Working on one file](./config.md#working-on-one-file)). Registering
globally a name the local file already declares is refused with that same
`--local` hint: the local record would override the global one anyway.
Re-registering a name prints the old and new source; when user-layer patch
profiles sit under that prefix, a changed source or pull mode is a **takeover**
— it changes what your credentials compose with, so the command asks first
(`--force` accepts without asking, and is the only non-interactive way through).
The same gate covers a re-fetch that replaces stored content the sidecar says
came from another source, including a change between `github:` and literal
HTTPS when the saved form is known. When `remote add` automatically picks a
GitHub tag with the same name as the stored branch, switching to that tag
also requires confirmation or `--force` if user patches are affected.
Re-adding the same stored tag is not a takeover on that basis. This gate
also catches a cloned project that re-declares one of your records.
Registering under `--no-local` does not read the project file, so that
takeover check never sees the patch profiles a hidden local layer holds.

### Trust screen and confirmation

`remote add` prints what the record brings after the plan is applied:

```console
✓ presets ← github:team/presets @ v1.2.0 (commit 1f0c9ab)
  profiles: presets/anth, presets/glm, presets/base
  new hosts: cdn.example.net
  keys that can change what runs: presets/dev/PATH
  needs from you: ANTHROPIC_AUTH_TOKEN (presets/glm), DATABASE_URL (presets/base)
  hint: enver edit presets/glm, or enver import <file> presets/glm
  next: enver x presets/glm -- <command>
```

To compute `needs from you`, `remote add` uses the same layer order as `enver x`:
top-level remotes are sorted by record name, each remote keeps its subtree in
parent-first order, and user config layers take precedence over remotes.

Lines with nothing to show are omitted. The screen is always printed: it is
information, not a question. `remote add` asks only for a new host (a host no
saved record knows) or a key that can change what runs; one question covers
both, printed in a terminal as `Add remote "presets"? [Y/n]`. Outside a
terminal the command refuses unless `--yes` is passed, with exit code 2:

```text
enver: remote "presets" declares a new host cdn.example.net
  hint: pass --yes to add the remote without confirming
```

or

```text
enver: remote "<root>" sets keys that can change what runs: <list>
  hint: pass --yes to add the remote without confirming
```

`--yes` accepts and still prints the screen with the `new hosts` line.

### Planning without writing

`--dry-run` on `remote add` and `remote update` prints the plan and writes
nothing. It skips confirmation prompts, but source lookup, fetch and validation
errors still stop the plan. `remote diff <name>` prints the same plan for one
registered record and writes nothing:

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
`new hosts:` and `warning:` lines appear only when there is something to show.

### Listing records

`remote list` reads saved state only and never touches the network. It prints
a tree with a dim comment per record:

```text
# remotes: 1
presets  github:team/presets at ref v1.2.0  # tag v1.2.0 · update available (v1.3.0) · commit 1f0c9ab · pulled 2026-12-01 (2d ago)
```

For GitHub sources the comment shows `branch <ref>`, `tag <ref>`,
`commit <ref>` or `unpinned` (including `HEAD`). An unqualified name with no
saved type shows `unknown <ref>`, not a pin. The comment also reports the
recorded commit, pull date and age, and `stored content came from <source>`
if the saved source differs. An empty registry prints
`# no remotes registered; register one with enver remote add <source>`.

`enver doctor` and the status shown by bare `enver` in a terminal also work
offline. If a matching stored copy has an unqualified GitHub ref whose type
is unknown, they show `unknown ref type` instead of `current` and suggest
`enver remote update <name>`. For a nested record, the hint names its
top-level record.

`--refresh` checks for `update available (…)` without writing any files. It
compares a named branch with that branch's current tip, `HEAD` or a record
without a ref with the default branch's tip, a commit pin with the default
branch's tip, and a semver tag with newer versions in the repository's tag
list. It skips non-GitHub sources and does not check non-version tags for newer
tags. It can identify an unknown type for that listing only. If the lookup
fails or the name is ambiguous, the row shows no comparison result rather than
falling back to the default branch. `remote list` reads the merged view and
refuses `-g`/`--local`.

A GitHub record can show the commit used for its last verified fetch.
Older GitHub copies without revision verification and unpinned fallbacks
have no usable commit to show. A gist can show the revision used for its
last fetch. If the current revision could not be resolved and the unpinned
download succeeded, the commit is empty. Plain HTTPS sources do not get
commit tracking.

### Pinning

`remote pin <name>` without a ref works offline. It pins the selected
record to its downloaded commit only if the stored download matches that
layer's source form, normalized URL and ref, has a usable commit, and passes
its checksum check with no write pending. A matching name alone is not enough.
If the source form, URL or ref has changed, or the stored copy came from a
different source declared under the same name in another layer, pin refuses
without changing the config, cached content, or sidecar. Older GitHub `HEAD`,
branch, tag and full-SHA copies without revision verification cannot supply a
commit, even if the sidecar lists one. The initial unpinned fallback also has
no usable commit.

Refresh the selected source with `enver remote update <name>` and review
what it downloaded before retrying. If a local `presets` declaration shadows
the global one, run `enver remote update --no-local presets` to refresh the
global source, then `enver remote pin --global presets` to pin it. A successful
pin updates the sidecar to match the pinned source and prints
`✓ pinned remote "presets" to <sha>`. The next update can keep that copy; it
still checks nested records separately.

`remote pin <name> <ref>` sets the selected record's ref without downloading
content or changing the stored copy's provenance. When an unqualified GitHub
ref resolves to a tag, enver keeps the short ref in the declaration and saves
the tag selection separately from what was downloaded. Different sources
registered under the same name in different layers keep their tag selections
independently. Updating another layer's source or pinning that layer to its
fetched commit does not erase the saved type of a short tag for another
layer. If enver needs to fetch a saved tag and the tag is gone, the update
fails rather than using a branch with the same name. An explicit tag pin
preserves a historical commit in the sidecar, but `remote pin <name>` without
a ref still cannot use an unverified GitHub commit.

A named GitHub ref, even when qualified, requires a GitHub API lookup;
`--allow-private` permits the lookup to connect to private addresses. `HEAD`
and a full commit SHA need no lookup. A branch selection is saved as
`refs/heads/<name>` and reported as tracking, not as a fixed pin. Use
`refs/tags/<name>` to select a tag explicitly, or a full commit SHA for a
fixed revision. Update the selected source to fetch the newly selected ref.

A pin without a ref and without a downloaded commit is refused with exit
code 3:

```text
enver: remote "presets" has no downloaded commit to pin
  hint: enver remote pin presets <ref>
```

### Removing records

`remote rm` removes the **closest declaration** in the merged view — the one
that controls the source right now — so a removal never fails on the wrong
layer; `-g`/`--local` target an explicit layer instead. The content file is
deleted only when no layer still declares the name, hidden ones included — a
record `--no-local` keeps out of view still needs its content; a surviving
declaration is reported with the source it now resolves to. Deleting the
content takes the record's whole stored subtree with it, since a nested
record's files live under its parent's directory. A removal also lists the
user profiles under the removed prefix: they survive as standalone profiles but
lose every inherited key.

### Updates and the pull alias

`remote update` plans an update for the named records, or every registered
record when no name is given. It fetches top-level GitHub branches and `HEAD`
on each update, but can keep revision-verified tags and commit pins. It checks
unchanged children separately; see [Nested remotes](#nested-remotes).
When an applied update fetches an older record with an unknown named ref, it
saves the resolved type in the sidecar without rewriting the declaration.
The command prints a per-record summary (`✓ remote "<name>" ← <source>`,
`commit:`, `profiles:` and `warning:` lines; nested children indented). `pull`
is the same command under another name: same flags, same output.

The old modes of `pull` are gone. `enver pull --list` exits 2 with
`enver: pull is an alias of remote update; list records with enver remote list`
and `enver pull --rm presets` exits 2 with
`enver: pull is an alias of remote update; remove a record with enver remote rm`;
`--as` and `--no-prefix` are unknown flags on `pull`.

Pulled content is never hand-edited. Changes live in your own layers, which are
always above:

```yaml
# ./.enver.yaml — patches the projected llm/ollama per key
profiles:
  llm/ollama:
    env:
      ~OLLAMA_API_KEY: sk-live
```

`enver add llm/ollama`, `enver edit llm/ollama` and
`enver import vars.env llm/ollama` are the bootstrap for this: on a name only
remote content provides, the two interactive commands open on the remote's keys
and all three write the patch into the write target instead of refusing. Every
later `edit` of that copy opens on the same keys — the remote's content stays
listed as inherited, the copy's entries stay marked as overrides — and all three
keep naming the remote they patch in their closing report. Under `--global` the
three refuse a record the global file does not declare, since the copy would
resolve differently outside this directory. The other mutators — `remove`,
`rename`, `duplicate`, `default`, `encrypt`, `decrypt` — point at that same
patch copy on a remote-only name, since remote content is a read-only base, and
removing remote content is `enver remote rm`, never `remove`. See
[`profiles.md`](./profiles.md#remote-projected-profiles) for the management
side.

Write marks fold over the layers *under* the target: for a local write that is
the global file and every pulled remote, and for a `--global` write only the
remotes — the local file never influences what a global write spells. A `~`
mark inherited from remote content through a patch therefore survives the
write, as an inherited mark from the other user layer does.

### Encrypted values in remote content

Publishing encrypted values in a remote is supported, not an error: a fetch warns
listing the encrypted keys, since they decrypt only for the author's key. That
is the distribution case — the author's own machines read them without edits,
and everyone else **patches** those keys with plaintext values in their own
layer, inheriting the mark so the replacement stays masked and
encrypt-eligible.

When a key's winning value is ciphertext a remote supplied, the profile degrades
per key rather than failing: `show` reports it (`(cannot decrypt: wrong key
(remote))`, and an `undecryptable` map in `--format json`), while `x`, `export`
and `dotenv` refuse loudly, naming the keys and this patch path — a secret
silently missing from a child is worse than a refusal. A value your **own**
layers supply that the key cannot read stays the hard key-mismatch error it
always was. Patch with **plaintext** while foreign ciphertext remains, and
encrypt only after every foreign value is replaced: your ciphertext beside the
author's puts two salts in one profile, which breaks passphrase recovery. The
full story is in
[`secrets.md`](./secrets.md#ciphertext-someone-else-wrote).

### Trust

Pulling a profile lets its author influence what runs on your machine: the
values reach every child you start under it. A remote controls hosts,
endpoints and registry URLs — everything your local secret attaches to — and
masking, marks and layer order do nothing about that. enver narrows what a
remote value can do; the rules apply to each key by the layer its winning
value came from, so a key you patch in your own layer is yours again.

Two kinds of content reach your machine without you writing them: what you
pull from a remote, and the `./.enver.yaml` of a repository you clone. Both
are matters of [trust](./glossary.md#trust). The project file can patch your
global profiles exactly as a remote can, so it loads only after you allow it,
and enver asks or skips it once its content differs; that rule is in
[Trusting `./.enver.yaml`](./config.md#trusting-enveryaml). The rest of this
section is about pulled content.

- **No process environment.** `$VAR` in a remote value sees the profile's own
  keys only: `${HOME}` in remote content expands to an empty string. That
  includes the value's own name: remote `V: "x$V"` expands to `x`, never to
  the `V` of your shell. Your own values keep reading the shell.
- **No secrets.** A remote value may refer to a key of the final profile only
  when that key is not a secret — not `~`-marked and not encrypted at rest,
  whichever layer set it. Otherwise the profile does not resolve, and enver
  exits with code 3:

  ```text
  enver: remote value of H (remote:llm) references secret API
    hint: patch H in your layer
  ```

  A plain key of yours is fair game: remote `URL: "https://h/${MODEL}"` with
  `MODEL: m` in your layer resolves to `https://h/m`.

  Unsupported braced forms such as `${API.foo}` stay literal: enver does not
  look up `API`. The same rules still block actual access to secrets and the
  process environment. If `API` is a secret, `${API}` still fails, as does
  `${MODE:-$API}` when enver evaluates the fallback. An unselected fallback
  is not evaluated.
- **No keys that change what runs**, unless you allow them. A remote value of
  one of these keys (case does not matter) refuses the profile with exit code 3:

  - shells and what they hand off to: `PATH`, `PATHEXT`, `COMSPEC`, `SHELL`,
    `HOME`, `ENV`, `BASH_ENV`, `ZDOTDIR`, `PROMPT_COMMAND`, `EDITOR`, `VISUAL`,
    `PAGER`, `MANPAGER`, `BROWSER`, `LESSOPEN`, `LESSCLOSE`, and any `XDG_*`;
  - interpreters, runtimes and build tools: `NODE_OPTIONS`, `NODE_PATH`,
    `NODE_EXTRA_CA_CERTS`, `NODE_TLS_REJECT_UNAUTHORIZED`, `RUBYOPT`,
    `RUBYLIB`, `PERLLIB`, `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS`,
    `JDK_JAVA_OPTIONS`, `RUSTC_WRAPPER`, `GOFLAGS`, and any `PYTHON*`,
    `PERL5*`, `GIT_*`, `NPM_CONFIG_*`, `CARGO_*`, `DOTNET_*` or `CORECLR_*`;
  - the dynamic loader and TLS: `GCONV_PATH`, `CURL_CA_BUNDLE`,
    `REQUESTS_CA_BUNDLE`, and any `LD_*`, `DYLD_*`, `SSL_CERT_*` or `*_PROXY`.

  The refusal holds until you patch the key in your layer or list it under
  `allow_keys:` of the record in your own file:

  ```yaml
  remotes:
    llm:
      url: github:team/llm
      allow_keys: [HTTPS_PROXY]
  ```

  The grant lives only in your files; a record a remote's content declares
  answers to your top-level record and cannot grant itself anything. A re-fetch
  of the same URL keeps the list (a new ref included); pointing the record at
  another URL drops it.
- **A remote `PATH` does not pick the program.** Even when allowed, a `PATH` a
  remote set reaches the child, but the command after `--` is looked up by the
  `PATH` enver was started with. A `PATH` from your own layer steers the lookup
  as before.

`enver remote add` and `enver remote update` warn about every such key in the
content they store, and `enver validate` reports each profile that would be
refused, before you run it.

- **Pin what matters.** `@HEAD` and named branches track upstream changes,
  including after a repository transfer or account rename. Use a full commit
  SHA (`@<sha>`) for anything secret-adjacent.
- **Watch provenance.** `show` marks every value a remote supplied with its
  `remote:<name>` layer, which is the fastest way to notice an endpoint that
  changed under you.
- **Same-name record takeover** is the sharp edge: a cloned project that
  re-declares your global record `llm` with its own URL now controls what
  content your global patches compose with. Registering or updating refuses to
  do that quietly — it warns and asks before fetching into a record whose
  patches would now compose with different content.

A dangling `extends` is an error whoever authored it. Strict scoping removed
the authorship grading: a remote file can no longer name a parent outside its
own namespace, so a reference no profile defines is a broken config, not one
waiting to be completed — `enver validate` reports every dangling `extends`
as an error, yours and a remote's alike. That is the merged mode: a named
local file is judged by what it declares itself, where a bare target that may
sit in one of its declared `no_prefix` records is a note, since the file mode
reads no pulled content to settle it. The hint survives where a fetch can
help: a parent whose record is declared but not yet pulled carries the
`enver pull <name>` that supplies it.

## Authoring a remote config

A file meant to be published says so itself:

    publish: true
    profiles:
      base:
        env: …

The mark is managed with `enver publish --file <file>`: with neither flag it
prints the file's state (`publish: true` or `publish: false`), `--set` adds or
corrects the mark, and `--clear` removes it. `--set` runs the soft check
itself — the candidate file, mark applied, is judged by the rules a consumer's
fetch applies and by the same health checks `enver validate` runs — and
writes only when that check reports no error; warnings still write the mark
and print the `enver validate --file <file>` line to re-check once they are
fixed, while an error leaves the file untouched. `--clear` does not check.
Only the top-level `publish` key changes: comments, key order and every other
section stay as they were, and a mark that arrives through a top-level merge
key, or one whose anchor other keys alias, is refused rather than rewritten.
The file must already exist and be an enver config; the global and local
configs are not publishable units.

`enver publish init` writes a starter file instead of marking an existing one:
`enver.yaml` in the current directory, or the file `--file` names. The file
carries the mark, one example profile with a `description`, a `requires` list
naming a secret (`~EXAMPLE_API_KEY`), and an endpoint — and it passes
`enver validate --strict` as written. The command prints the README section to
paste into the config repository: a badge, the install command for macOS/Linux
and Windows, and the `enver remote add` line. An existing file is never
overwritten: `init` leaves it as it is and exits 1.

`enver validate --strict <file>` checks it offline, by the rules a consumer's
fetch applies; a file without the mark that has an enver section is checked as a
local config, where a profile may be named `llm/ollama`; a file with neither
is skipped. `--strict` makes warnings fail, which is what stops a commit on a
`~`-marked key left in plaintext.

Add to `.gitignore`:

    .enver/

and a hook:

    pre-commit:
      commands:
        enver:
          glob: "*.yaml"
          exclude: "{,**/}.enver.yaml"
          run: enver validate --strict {staged_files}

The glob matches the project's own `.enver.yaml` too, at the root and nested.
That file is a layer, not a file to publish, and a named file is judged on its
own — a config extending a global profile would fail — so the recipe excludes
it and the merged mode covers it: `enver validate --strict` with no files. The
repository's other YAML is skipped as long as it has none of `profiles`,
`remotes`, `default`; a file that does carry one of those and is not meant as
an enver config needs an `exclude` of its own. Authoring happens through
`enver <command> --file <file>`, and `enver remote add --file <file> <source> --as
<name>` fetches what the file declares into `.enver/<file>/`.

To see the file the way a consumer's pull would, without pushing anything,
add it through the local `file:` source: `enver remote add file:./enver.yaml --as test`
reads the file from disk, gates it by the consumer rules and prints the trust
screen — the profiles that arrive under the `test/` prefix and the variables
they require. `enver remote update test` re-reads the edited file.

### Checking a pull request with the GitHub Action

The repository ships a composite action at its root that runs the same strict
check on a runner:

```yaml
- uses: neiromaster/enver@v0.21.0
  with:
    files: enver.yaml            # default; space-separated when several
```

The action installs enver with this repository's own installer
(`scripts/install.sh`, or `scripts/install.ps1` on Windows) into the runner's
temp directory, pinned to the release tag it runs at; `version:` names another
tag. It then runs `enver validate --strict --file` once per named file, so a
step fails on an error and on a warning — including a `~`-marked key left in
plaintext, which is what makes `--strict` the secret gate. The pre-commit
recipe above runs the same check locally.

## validate

`enver validate` audits config health: dangling `extends` and `extends`
cycles (errors); profiles with nothing to contribute — no env, no extends, no
unset, no requires (warning); the required variables a profile's `requires:` names that
neither the profile nor the process environment supplies (warning, per
profile); a resolution that changed with the current layer rule
(`layer-semantics-changed`, warning — see [`config.md`](./config.md)); and a `~`-marked key still stored in
plaintext (`plaintext-secret`, warning). It also checks the global file against
the remote content it sits on (a global profile may extend a remote-provided
name; extending a local-only one is flagged, since it is fine in this directory
and broken elsewhere). Exits with code 3 if any error is found.

Every dangling `extends` is an error: strict scoping leaves no authorship to
grade, since a remote file can no longer name a parent outside its own
namespace. The hint survives where a fetch can help — a parent whose record is
declared but not yet pulled carries the `enver pull <name>` that supplies it.

With file arguments, `enver validate [--strict] <file>...` checks every named
file offline — no store is read, no network is touched, no key is needed — by
the rules its own content declares:

- A file marked `publish: true` is checked by the rules a consumer's fetch
  applies: own profile names must be bare, `extends` only inside the file's
  own namespace or the records it declares, no in-file cycles, usable record
  declarations, encrypted values this build can read — plus the health checks
  above.
- A file with `sealed: 1` is checked as a standalone snapshot, not as a
  local or publishable config. `enver validate --file <file>` uses the same
  standalone rules for a versioned snapshot. Neither form merges in global,
  project, or cached remote config. Validation checks ciphertext structure
  without a key; it does not authenticate or decrypt ciphertext or verify a
  key. Malformed ciphertext is a config error (exit 3) even without
  `--strict`, and the diagnostic does not print the value.
- A file with an enver section (`profiles`, `remotes`, `default`) and no mark
  is checked as a local config, where a profile may be named `llm/ollama`.
- A file with neither is skipped and reported as such; it never fails the
  command, so one hook over `*.yaml` leaves the repository's other YAML alone.
- In a checked file, a `requires` name the same profile also sets or unsets is
  a warning (`requires lists "A", which the profile also sets`) that `--strict`
  fails.

Every finding is one line on stdout prefixed with the path as given
(`<file>: error: …`). A clean file gets `✓ valid for publication`,
`✓ valid as a local config`, or a separate success line identifying it as a
sealed snapshot. The summary (`enver: N of M files failed`) is the command's
error. Notes never fail. `--strict` makes warnings fail in both file and
merged modes — a `~`-marked key left in plaintext is a
warning, so `--strict` is what stops a commit on a forgotten `enver encrypt`.
Whether a declared source is reachable is not validate's job; the full
rehearsal is `enver remote add --file <file> <source> --as test`, which fetches the tree and gates
every file. The hook recipe and the `publish` flow live in
[Authoring a remote config](#authoring-a-remote-config).

Shell completion for the arguments is the shell's own file completion:
validate takes files, not profiles.

## A self-contained config for CI

A config repository — `team.yaml` with its records, pulled and patched — does
not travel by itself. The content pulled for a file lives in the store, which
is machine-local: under `--file`, in `.enver/<file>/` beside it, a directory
that belongs in `.gitignore`, and the sidecar beside each record carries
`pulled-at`. Reads never fetch, so a fresh checkout of the source alone
resolves nothing from its remotes: the records are declared, their content is
absent, and a profile that extends a projected name (`llm/base`) fails like any
missing profile, naming the `enver pull` that supplies it. `enver seal` writes
the file and the content pulled for it as one self-contained config. Read or
edit it offline with `--file`, without the source file or its store:

    enver seal --file team.yaml -o sealed.yaml
    enver seal --file team.yaml -o sealed.yaml --force   overwrite

The refresh cycle is to update the store, re-seal, and commit:

    enver remote update --file team.yaml --force
    enver seal --file team.yaml -o sealed.yaml --force

`pull` is a separate step and stays one: `seal` reads the store offline and
refuses if any declared record, including a nested one, has no usable stored
copy. This includes pending copies, checksum mismatches, missing or invalid
sidecars, and modern sidecars missing a checksum. A genuine legacy copy whose
sidecar matches its declared source can still be sealed with a warning; see
[Migrating older stored copies](#migrating-older-stored-copies). `--force` on `remote update`
(or its `pull` alias) accepts the takeover gate without asking — the only
non-interactive way through it — and on `seal` lets it replace the previous
sealed file. When one record fails partway, `pull` still prints its per-record
summary, so a CI log shows which records were refreshed.

What to commit is your call:

- **Layout A — the source and the sealed file.** CI checks out both and reads
  the sealed file alone, with no pull, no network and no store:
  `enver x --file sealed.yaml team/prod -- ./deploy.sh`. The key arrives as
  `ENVER_KEY` ([`secrets.md`](./secrets.md#the-key-in-ci)). This is the layout
  for a job that must not reach the sources, and the one that pins what CI
  runs: the sealed file is a snapshot you reviewed and committed.
- **Layout B — the source only.** CI runs `enver remote update --file team.yaml
  --force` first, then reads `team.yaml` with `--file`. That needs network
  access to every source, and the bytes it fetches are whatever the sources
  serve when the job runs: unpinned, unless the record is pinned to a commit
  sha. No sealed file to keep in sync, and nothing frozen either.

`seal` never prompts, and every refusal comes before the write, so a refused
run leaves the target as it was:

- `seal works on one config file; pass --file <path>` — there is no merged
  mode; `seal` freezes one file's view.
- `--out is required: name the file to write`.
- `--out must differ from --file: the sealed file drops the remotes and
  cannot replace team.yaml` — the sealed file is a different document; it
  cannot be the source.
- ``cannot seal team.yaml: no pulled content for "llm"``, then
  `  hint: enver pull --file team.yaml` — a declared record, possibly a nested
  child, has no usable stored copy. Run `enver remote update --file team.yaml`,
  then seal again.
- `--out must differ from the input cache` — the output cannot replace a
  pulled content file or its state file, even through a filesystem alias.
- `sealed.yaml exists`, then `  hint: pass --force to overwrite it, which
  discards hand edits` — the target is there and may hold edits of yours.

On success it prints `✓ sealed <N> profiles from team.yaml to sealed.yaml`.

### What the snapshot contains

The header identifies the source config and the remote copies loaded into
that snapshot, including nested remotes. It lists each loaded source and
its recorded commit when available. Unsafe source labels, such as HTTPS URLs
with user information, a query, or a fragment, appear as `[redacted]` without
a commit in the header. Source divergence warnings also redact unsafe labels.
Do not put secrets in URL or file paths: enver cannot reliably recognize
arbitrary secrets embedded in paths.

Sealing combines copies of the **same profile name**, but keeps `extends`,
descriptions, `unset` fences, `requires`, secret marks, and the default. It
drops remote registrations and the `publish:` mark.

For example, remote `team` supplies `BUILD_CMD`, `JOBS`, and `CC` in
`team/base`. A local patch of `team/base` supplies a replacement `CC`, and
the local `build` profile extends `team/base`. The snapshot contains:

```yaml
sealed: 1
profiles:
  team/base:
    env:
      BUILD_CMD: "$CC -O2"
      CC: cc
      JOBS: "4"
    restricted:
      team: [BUILD_CMD, JOBS]
  build:
    extends: [team/base]
    env:
      CC: /opt/compiler/bin/cc
```

`env` values remain scalars. Each profile's `restricted` map groups only
its own surviving remote declarations by full record path (for example,
`team/sub`). The local patch's `CC` is not listed, and `build` does not repeat
its inherited keys. `BUILD_CMD` uses the winning `CC` after composition, so
`build` gets `/opt/compiler/bin/cc -O2`. Expressions such as `a$b` and escapes
such as `$$x` stay in the file; `$$x` still produces the literal `$x` when read.
This also applies when combining multiple parents or passing multiple profile
names to `show` or `x`.

When no surviving declaration is restricted, `seal` writes an ordinary
config without `sealed: 1`. A versioned snapshot is accepted as an explicit
`--file` target or as a named file to `validate`, not as a global or project
layer, pulled content, or a publishable config. It cannot register or pull
remotes and ignores any store beside it. When enver scans config files for a
salt or ciphertext sample, only the file named by `--file` can be read as a
snapshot. The global and project paths are still scanned as ordinary config
layers; snapshots at those paths do not supply a salt or sample.

### Editing and trust

On the offline machine, use `enver edit --file sealed.yaml build` to change
build variables, the compiler path, or secrets. Use `enver add --file
sealed.yaml ci-build` to make a local profile that extends `build`. Neither
command needs the original config, the store, or another `seal`. A key for
ciphertext must be supplied separately.

Editing an existing restricted declaration keeps its restriction. When you
select an inherited restricted variable in `enver edit`, choose **Yes** at
`Start blank for a local override?` to enter a fresh value without the
restriction. The default **No** starts from the inherited value and keeps its
restriction, even if you edit the expression. Neither choice changes the
parent's declaration. To make an existing restricted declaration local, use
`enver edit --editor --file sealed.yaml` and remove just its name from the
appropriate `restricted` list. Leave `env` as it is. This changes trust for
that declaration only; other names in the list stay restricted.
Only do this in a snapshot you trust. The file is editable, not signed, and
the metadata is not proof of origin.

Restricted expressions still follow the remote [trust rules](#trust) after
profile composition. They cannot read process environment variables or
secrets, even through another expression. Sealing refuses a dangerous remote
key without the source record's `allow_keys` approval. The snapshot retains
that approval for the original key spelling and source only. An approved
restricted `PATH` can be passed to the child but does not choose the executable
for `enver x`. `seal --force` does not bypass policy checks.

`show --file sealed.yaml` reports the snapshot as the `file` layer. The header
records where the snapshot came from; `restricted` identifies the remote
source of each listed declaration. No key is needed to seal, and ciphertext
stays ciphertext. Unlike a live remote, where foreign ciphertext can appear
as an `undecryptable` note in `show`, the sealed file gives a hard error naming
the variable when a read command cannot decrypt it. To fix this before
re-sealing, replace the remote value in the source with a local patch you can
decrypt.

Before committing the sealed file, run `enver validate --strict --file
sealed.yaml` (see [validate](#validate)). Strict validation rejects plaintext
secret warnings, including `~`-marked plaintext and embedded URL credentials.
A clean structural check does not tell you whether the intended key can
open the ciphertext. To check that for a profile, run `enver show --file
sealed.yaml team/prod` with that key.

### Re-sealing an older snapshot

Older snapshots stored expanded remote values and cannot recover the original
expressions or restrictions. Use a version of enver that supports `sealed: 1`
to pull the original source's remotes and seal again. Update offline consumers
before deploying the new snapshot: older binaries may not enforce its
restrictions. Save any offline edits you need before using `--force`, or seal
to a new output file and reapply them after review.
