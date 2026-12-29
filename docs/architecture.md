# Architecture

enver is organized as a functional core wrapped in adapters, driven by use
cases, with a thin shell on top. Dependencies point inward only: the shell may
use anything below it, the core uses nothing above it.

```
┌────────────────────────────────────────────────────────────┐
│ Shell        cmd/enver · internal/ui (TUI) · output         │
├────────────────────────────────────────────────────────────┤
│ Use cases    internal/app                                   │
├────────────────────────────────────────────────────────────┤
│ Adapters     files and paths · YAML editing · network ·     │
│              key sources · exec · update APIs               │
├────────────────────────────────────────────────────────────┤
│ Core         domain types · layer resolution · remote rules │
│              · crypto primitives · interpolation · names    │
└────────────────────────────────────────────────────────────┘
```

| Layer | Does | Must not |
|---|---|---|
| **Core** | Pure logic: types, resolving a stack of layers with provenance, remote source and projection rules, encryption primitives, `$VAR` interpolation, env-name semantics | Touch the filesystem, network, or processes; import adapters, use cases, or the shell |
| **Adapters** | All I/O: config and key files, paths, YAML documents with comments, HTTP fetches, running the child, invoking package managers | Import use cases or the shell |
| **Use cases** | One scenario each (run, profiles, remotes, secrets, dotenv, publish); return structs and typed errors | Print, prompt, or import the shell |
| **Shell** | Flags, TUI screens, formatting output, exit codes | Hold domain logic |

## Packages today

The code is moving toward this layout step by step; some packages still mix
layers.

| Package | Layer | Notes |
|---|---|---|
| `internal/apperr` | core | The typed error a refusal travels as: its class (the exit code), the fact, the next step |
| `internal/crypto` | core | |
| `internal/varsubst` | core | |
| `internal/envname` | core | |
| `internal/envmap` | core | Env map with the platform's name rule |
| `internal/model` | core | Config document types and their YAML decoding |
| `internal/model/change` | core | The rules of editing one profile: a working copy and the operations that change it; knows nothing about files, layers or keys |
| `internal/remote/gate` | core | The pull gate: decodes fetched content into a document, decides whether it may be stored, and reports refusals and advisories; the rules are functions over the document |
| `internal/remote/plan` | core | Builds what a pull of one record would do: the steps to fetch or keep, stored records to sweep, hosts contacted and advisories; walks the declaration tree against the saved side and the network as interfaces, writing nothing |
| `internal/remote/project` | core | Moves a remote's document into its record's namespace; the namespace rule the pull gate shares |
| `internal/remote/source` | core | |
| `internal/resolve` | core | Resolves profiles over a stack of documents, with provenance |
| `internal/dotenv` | core | `.env` codec, no I/O; not yet covered by the lint rules |
| `internal/keys` | adapter | Which key a run uses: `--key`, `ENVER_KEY`, the system keychain, the key cache, or a passphrase on a terminal |
| `internal/remote/fetch` | adapter | Fetches a remote source over HTTP, resolves a gist's revision, follows redirects, refuses connections to private addresses unless allowed, and reads local `file:` sources |
| `internal/runner` | adapter | |
| `internal/store` | adapter | Config, remote and key paths; the one atomic file writer; key file I/O |
| `internal/update` | adapter | |
| `internal/xdg` | adapter | |
| `internal/yamldoc` | adapter | Comment-preserving edits of config documents as YAML node trees |
| `internal/config` | mixed | A thin façade: loads the layer stack, decodes and writes config files, the remotes store and health checks; resolution lives in `resolve`, the document model in `model` |
| `internal/remote` | mixed | Source spellings (URL, ref, gist) and their resolution to a fetch URL; still imports `config` for the record type |
| `internal/app` | use cases | |
| `internal/app/profiles` | use cases | Applies changes to a profile and writes the result: where a write goes, whether anything changed, and what must be sealed before anything reaches the disk; `Open` and `Save` serve the profile editor, the plan serves `import` for the fences its keys lift and for the keys it may set |
| `internal/app/remotes` | use cases | Applies a pull plan to the store: writes fetched content and sidecars, removes swept records, writes the registration; a second run of the same plan changes no file |
| `internal/workspace` | use cases | The session one invocation runs in: root flags resolved into the files to read and write |
| `cmd/enver` | shell | Commands are built by a `cli` value that holds the parsed flags and test seams; still carries some domain logic |
| `internal/ui` | shell | The terminal widgets: select, input, confirm, the variable card |
| `internal/tui` | shell | The interactive screens — the profile editor, its menu, pickers and the remote backdrop — and the working copy they change; the rules come from `internal/model/change`, the write from `internal/app/profiles` |
| `internal/version` | — | Build metadata |

## Dependency rules

These are the target rules. `golangci-lint` already enforces the core,
adapter and use-case rows with `depguard` (`.golangci.yaml`) for the packages
in those layers above; the other rows follow as packages move into place.

| Package | May not import |
|---|---|
| core | `os`, `net/http`, `os/exec`, adapters, use cases, the shell, `cobra` |
| adapters | use cases, the shell, `cobra` |
| use cases | the shell, `cobra` |
| TUI and output | file store, network fetch, `runner`; `internal/tui` is held to that row and may not import `cobra` |
| `cmd/enver` | — (but no domain logic) |

Existing violations, when there are any, are listed as exclusions marked
`debt:` in `.golangci.yaml`. New violations fail lint; the list only shrinks.

## Principles

- An interface is declared by its consumer, and only at an I/O boundary.
- No package-level mutable state outside `internal/version`; test seams are
  struct fields (in `cmd/enver`, fields of the `cli` value a test builds with
  `newCLI()`).
- Use cases do not print; only the shell renders output.
- A package is created when real code moves into it, not in advance.
