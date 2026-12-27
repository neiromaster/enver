# Glossary

The words this manual uses for enver's own concepts, each with a link to where
the full story lives.

## Layer

One source of configuration. The layers form a fixed stack, lowest first: the
stored content of each pulled remote (`remote:<name>`), the global config
(`global`), and the project's `./.enver.yaml` (`local`). With `--file`, the
named file (`file`) replaces the two user layers. A remote never rises above
your own files. See [Layers](./config.md#layers). (The
[architecture](./architecture.md) page uses the same word for the tiers of
the code itself, which is a different thing.)

## Copy

One layer's entry for a profile name. `dev` may have a `global:dev` copy and a
`local:dev` copy. A profile name stands for all its copies: they are read from
the top down, and the first mention of a key — a value or an `unset` — decides
it. See [Layers](./config.md#layers).

## Patch

A copy in your own file of a profile a remote provides: `llm/ollama` in the
global config over the remote's `ollama`. It overrides the keys it names and
leaves the rest of the remote's profile as it is. Writing such a copy — by
hand, or through `enver add` and `enver edit` — is called patching. See
[The remote command group](./remotes.md#the-remote-command-group).

## Fence (`unset`)

An `unset` entry in a profile copy. The key is left out of the profile's
resolved environment, so `show`, `export`, `dotenv` and `enver x` do not set
it. A fence hides what the profile inherits and acts only inside its own
branch: a sibling parent is not fenced by it. It does not remove a variable
your shell already exports. A fence and an `unset` are the same thing; the
editor's menus and the `.env` notes say "fence". See
[Suppressing variables](./config.md#suppressing-variables-unset).

## Record

A remote's declaration in the `remotes:` section of a config file: its `url`,
an optional `ref`, and the pull mode and grants it was registered with
(`no_prefix`, `allow_keys`). The record name is the key for everything — it
prefixes the remote's profiles, names the stored content, and addresses the
remote in the `enver remote` commands. A record a higher layer declares replaces one of the
same name below it, whole. See [Remotes](./remotes.md#remotes).

## Projection

The renaming of a remote's profiles into its record's namespace, done in
memory at load: remote `llm` publishing `ollama` is addressed as
`llm/ollama`. The stored file stays exactly what the source served. A record
pulled with `--no-prefix` keeps the bare names. See
[Prefix projection](./remotes.md#prefix-projection).

## Sidecar

The small machine-local file beside a remote's stored content
(`remotes/<name>.meta`) that remembers the fetched URL, the resolved ref, the
commit sha and when the pull ran. Resolution compares it with the record and
warns when the two disagree. It is never written into a config file. See
[Stored content, and what pull guarantees](./remotes.md#stored-content-and-what-pull-guarantees).

## Seal

`enver seal` writes everything a config resolves — your profiles and the
remote's, each with the `extends` and `unset` it resolves through — as one
self-contained config file, which a CI job reads offline with `--file`. Your
values are copied as they stand; a value a remote supplied is expanded and
each `$` in it doubled. The sealed file is an ordinary, editable config. See
[Sealed configs](./cli.md#sealed-configs).

## Trust

Two different things go by this name:

- **Trusting `./.enver.yaml`.** The project file arrives with every clone and
  can patch your global profiles, so it loads only after `enver allow`
  recorded its exact content, and stops loading once the content differs. See
  [Trusting `./.enver.yaml`](./config.md#trusting-enveryaml).
- **The rules for remote content.** What a value a remote supplied may not do
  on your machine: read your environment or your secrets, or set a key that
  changes what runs. See [Trust](./remotes.md#trust).
