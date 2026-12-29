# Contributing

enver is a thin, domain-agnostic shim by design — features that encode
knowledge of the launched command (e.g. API health probes) belong elsewhere.
Bug reports, docs and tests are welcome.

How the code is layered and which package may import which is described in
[`architecture.md`](./architecture.md).

## Local checks

```sh
make vet lint test   # fast feedback
make cover-gate      # the coverage gate CI enforces (MIN_COVER=78)
make shim            # npm shim tests (node --test)
```

A pre-commit hook (via [lefthook](https://github.com/evilmartians/lefthook))
auto-formats staged Go files and runs golangci-lint. Enable it once after
cloning — lefthook and
golangci-lint are pinned as Go tool dependencies in the isolated `tools/`
module (reached through `go.work`), so nothing global is required:

```sh
make hooks   # runs `go tool lefthook install`
```

Keep `tools/` free of .go files: the tools module must stay invisible to
`go build`/`go test`/`go vet` run from the repo root.

The `use` order in `go.work` matters too: the repo root must stay first so
release tooling treats it as the main module.

`completions/` is generated (`make completions`) and committed: CI fails when
a cobra or command-tree change would alter it.

CI also runs `gofmt`, `golangci-lint`, and `go mod tidy` checks, so
unformatted or untidy code won't merge. It audits its own workflows and the
Dependabot config with [zizmor](https://docs.zizmor.sh/) as well: a workflow
change that widens a token's scope, runs unpinned code, or loses the version
comment next to a pinned action fails the lint job. Keep that comment exact
(`# v7.0.1`, not `# v7`) — Dependabot reads it to update the pin.

Commits follow [Conventional Commits](https://www.conventionalcommits.org/).

## Releasing

Before tagging, cut the changelog: rename the `Unreleased` section to the
new version with its date and start a fresh empty `Unreleased` above it —
the section is never cut automatically. Then tag `vX.Y.Z` and push the tag;
the Release workflow runs the tests first, then publishes the GitHub
release, the Homebrew cask, and the npm packages.

Before it publishes anything, the release job checks that the
`HOMEBREW_TAP_GITHUB_TOKEN` secret — a fine-grained token that can push to the
Homebrew tap — is still accepted there. A token that expired or was revoked
fails the run before anything is released: replace the secret and re-run the
failed job. The check cannot tell whether the token was created with write
access; that shows when the cask is pushed.

The npm job publishes through the `npm` repository environment, which the
npm trusted publisher is bound to, so it runs from `v*` tags and from `main`
only. To publish the npm packages again for a tag that is already released —
after a failed publish, for example — run the Release workflow by hand from
`main` with that version: the packages are cut from the tag, never from the
branch the run starts on.

A pre-release tag — `vX.Y.Z-beta.N`, `vX.Y.Z-rc.N` — is cut the same way and
pushed the same way. The configuration marks the GitHub release as a
pre-release, so it stays out of `releases/latest`, which `enver update` and
the installers read: those keep resolving the last stable release. The
Homebrew cask is not pushed for it, and the npm packages are published under
the suffix's dist-tag (`beta`, `rc`), not `latest`.

Every release is signed. Each archive listed in `checksums.txt` and
`checksums.txt` itself carry a GitHub build-provenance attestation, and
`checksums.txt` is signed with cosign in keyless mode: the signature and the
short-lived certificate that names this repository's Release workflow and the
tag are in `checksums.txt.sigstore.json`. No key is stored in the repository.

To check a downloaded file:

```sh
gh attestation verify enver_<version>_<os>_<arch>.tar.gz -R neiromaster/enver
```

and the signature over the checksums:

```sh
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp 'https://github.com/neiromaster/enver/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
```
