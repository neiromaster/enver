# enver

[![CI](https://github.com/neiromaster/enver/actions/workflows/ci.yml/badge.svg)](https://github.com/neiromaster/enver/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/neiromaster/enver.svg)](https://pkg.go.dev/github.com/neiromaster/enver)
[![license](https://img.shields.io/badge/license-MIT-blue.svg)](./LICENSE)

**One YAML store. Many environments. Your tool's own config stays untouched.**

Inject environment variables from named, layered YAML profiles into any child
command — without mutating the target tool's own configuration. Built for
running [Claude Code](https://github.com/anthropics/claude-code) against
different API keys / base URLs / model sets, but works for any command: enver
is a provider-agnostic exec shim that speaks plain YAML and plain env vars.

```console
$ enver show dev
# profile: dev → base-anthropic → opus-models
ANTHROPIC_API_KEY=sk-a…(len=27)  # from base-anthropic (global) ~ marked, not encrypted
ANTHROPIC_BASE_URL=https://api.anthropic.com  # from base-anthropic (global)
ANTHROPIC_MODEL=claude-opus-5  # from opus-models (global)
ANTHROPIC_SMALL_FAST_MODEL=claude-haiku-4-5-20251001  # from dev (local)

$ enver x dev -- claude          # all of it injected into this child only
$ enver x dev offline -- claude  # compose profiles: later one wins shared keys

$ enver export offline           # fencing drops keys instead of redefining them
export ANTHROPIC_BASE_URL='https://api.anthropic.com'
```

One global store at `~/.config/enver/config.yaml`, one optional project file
at `./.enver.yaml`, zero mutation of `~/.claude/` or anything else under your
tools' control.

## Install

**Homebrew** (macOS & Linux):

```sh
brew tap neiromaster/tap
brew trust neiromaster/tap       # required for third-party taps
brew install enver               # wires shell completions
```

The macOS binary is not notarized by Apple. The Homebrew cask clears the macOS
quarantine attribute during installation. For releases with attestations, verify
manual downloads with `gh attestation verify ARCHIVE -R neiromaster/enver`,
replacing `ARCHIVE` with the path to the downloaded release archive, not the
extracted binary.

`brew uninstall enver` keeps your data; `brew uninstall --zap enver` also
trashes `~/.config/enver` — including the encryption key, which then comes
back only from `enver keygen` with your passphrase. Your data is spared only
if `XDG_CONFIG_HOME` is an absolute path other than `~/.config` — then it
lives there and zap does not follow it.

**Go** (anywhere with a Go toolchain):

```sh
go install github.com/neiromaster/enver/cmd/enver@latest
```

**npm**:

```sh
npm install -g @enver-go/enver
```

**Standalone install and update** (no package manager):

Starting with the first stable release that includes installers, run this
command to install or update enver on macOS or Linux:

```sh
curl -fsSL https://github.com/neiromaster/enver/releases/latest/download/install.sh | bash
```

Piping to Bash means trusting the installer. To review it first, download
[install.sh](https://github.com/neiromaster/enver/releases/latest/download/install.sh),
read it, then run `bash install.sh`. On Windows (PowerShell 5.0+), download
[install.ps1](https://github.com/neiromaster/enver/releases/latest/download/install.ps1),
review it, then run `.\install.ps1`.

The stable release `v0.20.0` has neither installers nor signatures. Until the
first signed stable release with installers, download
[install.sh from main](https://raw.githubusercontent.com/neiromaster/enver/main/scripts/install.sh)
or [install.ps1 from main](https://raw.githubusercontent.com/neiromaster/enver/main/scripts/install.ps1)
and specify a signed release tag.

To update, rerun the installer with the same `ENVER_INSTALL_DIR` if you set
one. The defaults are `~/.local/bin` on macOS/Linux and
`%LOCALAPPDATA%\enver\bin` on Windows.

Without a version, the script skips an up-to-date install and refuses to
downgrade a newer one. To reinstall or downgrade deliberately, replace `TAG`
with the desired release tag in `bash install.sh TAG` or `.\install.ps1 -Version TAG`.
Both scripts also accept `ENVER_VERSION`; unset it to resume stable updates.

Every download must match the release's SHA-256 checksum. If `gh` is on
`PATH`, sign in first: the installer uses `gh attestation verify` to check
the archive against the repository, release workflow and tag. Otherwise, if
`cosign` is available, it verifies the signature on `checksums.txt`. A failed
verification stops installation, including for unsigned older releases. With
neither tool, the script warns and checks only SHA-256. These checks cover
the download, not the installer itself.

On Windows the installer also dot-sources the bundled
`completions/enver.ps1` from your `$PROFILE`; `ENVER_NO_COMPLETION=1` opts
out. Under a `Restricted` execution policy completions will not load — the
installer prints the fix:

```powershell
Set-ExecutionPolicy -Scope CurrentUser RemoteSigned
```

> **Piping a script to your shell runs it without review — read it first.**

Uninstall a script install — macOS/Linux, remove the binary; Windows, let the
installer undo what it added (binary, completion line, PATH entry):

```sh
# macOS/Linux
rm "$(command -v enver)"
```

```powershell
# Windows
$env:ENVER_UNINSTALL = "1"; irm https://raw.githubusercontent.com/neiromaster/enver/main/scripts/install.ps1 | iex
# or, on a script you saved first:
.\install.ps1 -Uninstall
```

Your user data lives in `~/.config/enver` — `config.yaml`, the encryption
key, pulled remotes — and survives the script uninstalls above; delete it
yourself if that is what you want. `brew uninstall --zap enver` removes it
along with the cask. With a custom `XDG_CONFIG_HOME`, see the Homebrew note
above.

**Update**:

```sh
enver update              # update via package manager or show manual steps
enver update --check      # exit 0 up to date, 1 update available, 2 error
```

`enver update` uses npm, Homebrew or `go install` when it detects the
package manager. Otherwise, when an update is available, it prints the
release URL and verification instructions and exits with code 1. Download
the archive for your platform, verify it with
`gh attestation verify ARCHIVE -R neiromaster/enver`, then extract it and
replace the binary yourself.
Version lookups use the GitHub API (60 requests/hour unauthenticated; set
`GITHUB_TOKEN` to raise the limit).

Build from source (`make build` → `./bin/enver`) or grab pre-compiled
linux/darwin/windows × amd64/arm64 archives with completions from the
[releases page](https://github.com/neiromaster/enver/releases).

## Why enver

`dotenvx` / `dotenv` load `.env` files local to the working directory;
`direnv` layers by directory but through a shell hook and per-dir files;
claude-specific switchers mutate `~/.claude/settings.json`. enver keeps one
store, inherits like code, and hands the result to a single child process.

| Feature | Doc |
|---|---|
| Layered configs: remote content ⊕ global store ⊕ project file, per-key overlay, no walk-up | [`config.md`](docs/config.md#layers) |
| Work on one config file as the whole config (`--file`), with the content pulled for it stored beside it in `.enver/<file>/` | [`config.md`](docs/config.md#working-on-one-file) |
| Ship a config repository to CI as one self-contained file: `enver seal --file team.yaml -o sealed.yaml` | [`remotes.md`](docs/remotes.md#a-self-contained-config-for-ci) |
| Edit the snapshot or add profiles offline with `enver edit --file sealed.yaml build` or `enver add --file sealed.yaml ci-build`, without the source config, cache, or another `seal` | [`remotes.md`](docs/remotes.md#editing-and-trust) |
| Check a config before publishing it: `enver validate --strict <file>`, from a pre-commit hook | [`remotes.md`](docs/remotes.md#validate) |
| Write a publishable config from scratch and check it in CI: `enver publish init`, the enver GitHub Action | [`remotes.md`](docs/remotes.md#authoring-a-remote-config) |
| Manage the `publish: true` mark from the CLI: `enver publish --file <file> [--set\|--clear]` | [`remotes.md`](docs/remotes.md#authoring-a-remote-config) |
| Remote configs: `enver remote add` a shared YAML, patch its profiles in place, keep working offline | [`remotes.md`](docs/remotes.md#remotes) |
| Multi-parent `extends`: mixins composed left-to-right, transitive inheritance | [`config.md`](docs/config.md#multiple-parents) |
| Run-line composition: `enver x base slot -- cmd` is an anonymous `extends` at launch | [`cli.md`](docs/cli.md#composing-profiles) |
| `unset` fences: keys enver must never set; shell values pass through untouched | [`config.md`](docs/config.md#suppressing-variables-unset) |
| Provenance: every value annotated `# from <profile> (<layer>)` in `show` | [`cli.md`](docs/cli.md#preview-and-masking) |
| Secrets encrypted at rest (argon2id + AES-256-GCM), transparent decrypt | [`secrets.md`](docs/secrets.md) |
| `~KEY` marks any variable a secret candidate, whatever its name | [`secrets.md`](docs/secrets.md#marking-arbitrary-values) |
| `.env` round-trip with comments, raw `$VAR` references, diff-marked import | [`dotenv.md`](docs/dotenv.md) |
| Shell hook: `eval "$(enver hook zsh)"`, then `enver use work`, `enver off`, `enver current` | [`cli.md`](docs/cli.md#shell-integration) |

## How it works

1. Load every pulled remote's stored content, overlay the global config, then
   the local `./.enver.yaml` — once you have trusted it with `enver allow`
   ([`config.md`](docs/config.md#trusting-enveryaml)).
2. Resolve the selected profiles — one, or several composed left to right.
   Each key is decided by its first mention from the top copy of a profile
   down, then by the profile's parents; a later parent wins a shared key
   ([`config.md`](docs/config.md#layers)).
3. For `enver x`: child env = current environment ⊕ the composed profile env,
   then exec with stdio connected and the exit code propagated.

## Full manual

- [`docs/config.md`](docs/config.md) — layers and copies, `extends`,
  suppressing variables
- [`docs/remotes.md`](docs/remotes.md) — `enver remote`, nesting, trust,
  authoring a config to publish, `validate`
- [`docs/profiles.md`](docs/profiles.md) — `add`, `edit`, remove/rename/
  duplicate/default
- [`docs/cli.md`](docs/cli.md) — command and flag reference, masking,
  removed forms
- [`docs/dotenv.md`](docs/dotenv.md) — `.env` import/export
- [`docs/secrets.md`](docs/secrets.md) — encryption, key management, threat
  model
- [`docs/glossary.md`](docs/glossary.md) — layer, copy, patch, fence, record,
  projection, sidecar, seal, trust
- [`docs/contributing.md`](docs/contributing.md) — local checks, hooks,
  conventions

MIT — see [LICENSE](./LICENSE).
