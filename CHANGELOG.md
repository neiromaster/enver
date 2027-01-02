# Changelog

## Unreleased

- **Fixed:** Short GitHub tags keep their identity when another layer updates
  a remote under the same name or pins it to a commit, and through case-only
  renames, even if the update is interrupted. When a saved tag needs to be
  fetched, a branch with the same name cannot replace it. Explicit tag pins
  preserve historical commits without making unverified commits usable for
  pinning without a ref.

- **Fixed:** When user patches are affected, re-registering a GitHub remote
  that automatically selects a tag in place of a same-named branch requires
  confirmation or `--force`.

- **Fixed:** Bare `enver` in a terminal warns once when it uses one or more
  legacy remote copies without checksums. Terminal status and `enver doctor`
  report `unknown ref type` instead of `current` for matching stored copies
  with unknown GitHub ref types and suggest updating the top-level record.
  Both reports stay offline.

- **Fixed:** Remote updates distinguish `github:` from literal HTTPS even
  when the URL and ref match. A known source switch triggers the existing
  takeover check when user patches are affected. A GitHub update refetches an
  older copy whose sidecar cannot establish its source form; an otherwise
  usable copy can still load offline.

- **Fixed:** A gist with a known revision downloads from its revision-specific
  URL. Downloads at a specific GitHub commit or gist revision reject redirects
  that change the path or query. Literal HTTPS URLs never trigger provider
  lookups or inherit revision metadata. An update refetches an older copy
  without `source_form` only if a valid `gist:` source could produce its exact
  URL and ref. A successful update saves the form, so this migration does not
  repeat.

- **Fixed:** A nested literal HTTPS source no longer causes a false cycle
  just because it matches an ancestor `github:` source's raw URL and ref.

- **Fixed:** A remote tree update can share downloads with the same URL and
  redirect rules, but counts source forms and refs separately toward its limits.
  A short GitHub ref and its qualified equivalent count once after resolving
  the type; same-named branches and tags count separately even at the same
  commit. When a source is both kept and downloaded, the fresh size counts.

- **Fixed:** An interrupted case-only rename of stored remote files can be
  retried without treating the incomplete write as a competing update.

- **Fixed:** `remote add`, `remote update` (including `pull`), `remote pin`,
  and `remote rm` refuse changes for a record if its affected store paths
  overlap a user config. This includes pending markers and subtrees being
  removed; non-overlapping configs can still live inside the store. Add and
  remove also refuse to overwrite a config changed since it was read, though
  an add that detects a conflict may already have updated stored files.

- **Fixed:** The remote guide now states the existing 8 MiB per-file limit
  for `file:` sources, separate from the 16 MiB network tree budget.

- **Fixed:** Unsupported braced substitutions such as `${API.foo}` stay
  literal without looking up `API`, so they no longer trigger a false policy
  error in remote values. Actual access to secrets and the process environment
  remains blocked for restricted values.

- **Fixed:** The `enver remote add` screen calculates `needs from you` in the
  same layer order as `enver x`, with remotes sorted by top-level record name
  and user config layers taking precedence. A new remote no longer hides a
  missing requirement just because it was added last.

- **Fixed:** `enver remote pin <name>` refuses to use a cached commit unless
  the cached content is verified and its saved source URL and ref match the
  selected declaration. A mismatch leaves the config, cache, and sidecar
  unchanged. Refresh the selected source with `enver remote update <name>`;
  use `enver remote update --no-local presets` for a global `presets` record
  shadowed by a local one. Pinning with an explicit ref leaves downloaded
  content and its provenance unchanged.

- **Breaking:** GitHub downloads now use a full commit SHA. `HEAD`, branches,
  and tags are resolved before download; a full SHA needs no API lookup for
  that ref. A failed lookup or SHA download leaves the saved snapshot alone.
  Only `remote add` without a ref can fall back to the moving `HEAD` URL, and
  only when no tag or commit was selected and no saved snapshot would be
  replaced. That fallback warns and records no commit. Retry when the API
  is reachable, or use a known full SHA. Older GitHub `HEAD`, branch, tag and
  full-SHA copies without `revision_verified: true` cannot supply a commit
  for `remote pin` without a ref, even if the sidecar lists one. Run
  `enver remote update <name>` and review the refreshed content before
  retrying. Update records revision verification even when the bytes and
  commit are unchanged. GitHub tags and full-SHA refs without revision
  verification are refetched, including nested copies and those originally
  added by SHA. Older automatic tags without a recorded commit are resolved
  as exact tags on update or re-add. Otherwise usable copies still load
  offline, and an unchanged nested branch or `HEAD` can still be kept without
  verifying its revision.

- **Breaking:** Named GitHub refs are resolved as branches or tags instead of
  being used as written. Add, update (including `pull`), and explicit `remote
  pin` fail if a required lookup fails; they do not fall back to `HEAD`.
  If a name is ambiguous, use `refs/heads/<name>` to track the branch or
  `refs/tags/<name>` to select the tag, after `@` in the source, in YAML `ref`,
  or with `enver remote pin <name> <ref>`. Use a full commit SHA if the
  revision must stay fixed. Run `enver remote update <name>` to refresh an
  existing top-level record and save its resolved type. Named top-level branches
  now fetch on each update, like `HEAD`, while unchanged verified children can be
  kept. Plain `remote list` is still offline; `--refresh` checks the selected
  branch without writing the resolved type.

- **Breaking:** Offline reads skip pending remote copies, copies with missing
  or invalid sidecars, and files whose bytes do not match the saved SHA-256
  checksum. `enver seal` refuses if any declared remote lacks a usable copy.
  Only genuine legacy copies without a checksum still load offline with one
  warning per command if their valid sidecar matches the declared source.
  A sidecar with `source_form`, `revision_verified: true`, or a non-empty
  `ref_kind` but no checksum is inconsistent and its copy is skipped.
  `enver remote pin <name>` cannot use a saved commit from a checksum-free
  copy. Run `enver remote update <name>` for the top-level record to recover or
  migrate. It refetches unverified copies, including nested ones, so a branch
  that has moved may bring different content. The checksum checks local
  consistency, not publisher authenticity.

- **Security:** `enver seal` records the sources it loaded, including nested
  remotes. Unsafe source labels, such as HTTPS URLs with user information, a
  query, or a fragment, appear as `[redacted]` without a commit in the snapshot
  header. Source divergence warnings redact unsafe labels too. Do not put
  secrets in URL or file paths; this check cannot reliably identify them.

- **Fixed:** `enver validate <file>` and `enver validate --file <file>` check
  `sealed: 1` files as standalone snapshots and identify them separately on
  success. Malformed ciphertext fails with exit code 3 even without `--strict`;
  the check needs no key and does not authenticate or decrypt ciphertext.
  Only an explicit `--file` snapshot can supply salt or ciphertext samples
  during a config scan; snapshots at global or project paths cannot.

- **Fixed:** Cancelling interactive `enver edit` no longer reports a save or a
  remote patch. `enver add` and interactive `enver edit` report when nothing
  changed instead of claiming a write. In `edit`, an explicit **Encrypt now**
  request still runs after **Done** even if there were no profile edits.

- **Fixed:** `enver remove` and interactive `enver edit` refuse to delete a
  profile if a YAML merge would keep it or restore an inherited default in
  the target file. They leave the file unchanged and report an error rather
  than claiming removal.

- **Fixed:** `enver add` and interactive `enver edit` save profile and default
  changes in a single config write, so a failed write leaves neither change
  applied.

- **Fixed:** `enver add` and `enver edit` (including `--editor`) refuse to
  overwrite a config file changed since it was opened. Reopen the current
  version before reapplying your edits.

- **Breaking:** `enver seal` keeps expressions and inheritance intact instead
  of freezing remote substitutions. Snapshots with remote declarations now
  use `sealed: 1` and per-profile `restricted` lists so those expressions
  cannot read process variables or secrets. Use an updated enver on both the
  online and offline machines. Pull the original config's remotes and re-seal;
  older snapshots cannot recover the original expressions or restrictions.
  Save offline edits before replacing a snapshot with `--force`. Use `--file`
  to read and edit the new snapshot offline, and remove a name from
  `restricted` only if you intend to trust that declaration as local.

- **Fixed:** `enver seal` preserves profile descriptions and requirements,
  including `~` secret marks. `enver duplicate` copies the source profile's
  own description and requirements while keeping its `extends` references;
  the default profile does not change.

- **Breaking:** `enver key move --to file` no longer creates the missing
  target of a dangling key-file symlink, even with `--force`. Before retrying,
  check where the link points and use a safe key-file path instead, or remove
  only the dangling link if its location is safe for the key file.

- **Fixed:** On macOS and Linux, `enver key move --to file` tightens the
  permissions of the matching key file it read, even when the path follows a
  symbolic link. It no longer risks overwriting a different file while
  fixing those permissions.

- **Security:** In Bash, child processes no longer inherit the shell hook's
  private state when `allexport` (`set -a`) is enabled. The hook leaves the
  option unchanged.

- **Security:** `enver show` and `enver diff` now mask values that incorporate
  a `~`-marked or stored-encrypted value through variable substitution, even
  across multiple references. Nonempty derived values show only their byte
  length. A secret used only to test a condition does not
  trigger masking. This applies to text and JSON unless `--no-mask` is passed.

- **Fixed:** `enver shim` refuses to overwrite a symbolic link even with
  `--force` and rejects commands that would resolve to the shim itself.
  Newly generated shims repeat the check at launch. Recreate older shims
  with `--force` to add the launch check; use the real command's absolute path
  or a different shim name to avoid self-lookup.

- **Security:** The key export guide now writes the plaintext key to a new
  private file outside the project and refuses to overwrite an existing file.

- **Fixed:** When creating a key without `--force` on Linux, `enver keygen`
  uses the key file and reports its path if D-Bus is running but Secret
  Service is absent. A keychain access denial or failed write still exits
  with code 4 without falling back to the file.

- **Fixed:** `enver key move` refuses to overwrite an unreadable destination,
  even with `--force`, and keeps the source if verification fails. On macOS
  and Linux it fixes overly broad permissions on a matching key file and
  checks the mode before deleting the keychain record. On Windows it no
  longer reports a POSIX file mode.

- **Fixed:** `enver import` removes a matching `unset` from the target profile
  when it sets a key, even if the `unset` entry starts with `~`. Comments on
  the remaining `unset` entries are preserved. Previously, an import could
  report success but leave the config unreadable.

- **Changed:** The installation docs explain macOS notarization, Homebrew cask
  quarantine handling, and how to verify attested release archives.

- **Breaking:** `enver update` no longer replaces directly installed binaries.
  When no package manager is detected and an update is available, it prints
  the release URL and exits with code 1. Download the archive from that URL,
  verify it with `gh attestation verify ARCHIVE -R neiromaster/enver`, then
  extract it and replace the binary. To let a package manager handle updates,
  install with Homebrew, npm or `go install` instead.

- Infra: every release archive and `checksums.txt` carry a GitHub
  build-provenance attestation, and `checksums.txt` is signed with cosign in
  keyless mode (`checksums.txt.sigstore.json`). `docs/contributing.md#releasing`
  tells how to verify a download with `gh attestation verify` and
  `cosign verify-blob`.

- **Changed:** Releases now include `install.sh` and `install.ps1`. Rerun the
  installer in the same `ENVER_INSTALL_DIR` to update a standalone install.
  By default it installs the latest stable release, skips an up-to-date
  install and refuses downgrades. Specify a tag to reinstall or downgrade.
  Both scripts check SHA-256 and use
  `gh` to verify the archive's attestation or, if `gh` is absent, `cosign` to
  verify the signed checksums. Verification failures stop installation. If
  neither tool is present, the installer warns and checks only SHA-256.

- Infra: the npm publish refuses every `0.0.0` version, not only the bare
  `0.0.0` placeholder: a test pre-release such as `0.0.0-rc.test` exercises the
  Release workflow and must never reach the npm registry.

## v0.21.0-beta.2 - 2026-12-28

- **New:** `enver shim <profile> <cmd> --as <name>` writes a small script that
  runs `<cmd>` with the environment of `<profile>`, the same as
  `enver x <profile> -- <cmd>` with the arguments the script is given. It goes
  to `~/.local/bin` (`--dir` picks another directory; the run notes on stderr
  when the directory is not on `PATH`) and embeds the absolute path of the
  enver binary, like the shell hook. On Unix it is a `#!/bin/sh` script that
  `exec`s enver; on Windows a batch file named `<name>.cmd`. An existing file
  is never overwritten without `--force`, and the refusal names that command
  as its hint.

- **New:** a bare `enver` on a terminal prints a short status instead of the
  help: the version, the config files with their profile counts, what
  `./.enver.yaml` contributes or why it is not loaded, each remote's pull
  state, the default profile and the key; a row with something to fix carries
  the command that fixes it as a `hint:` line. Redirected to a pipe or a file
  it still prints the help, and `enver --help` always does. `enver doctor`
  checks the setup the same offline way — version and install method, file
  paths and permissions, config validity, the key, remote state, completions,
  and whether `./.enver.yaml` overrides global profiles — with one row per
  check, a `hint:` fix command on any row that needs one, and exit 1 when a
  check fails. Neither the status nor `doctor` goes to the network.

- **New:** `enver publish init` writes a starter `enver.yaml` (or the file
  `--file` names) marked `publish: true` with an example profile carrying a
  `description` and a `requires` secret — it passes `enver validate --strict`
  as written — and prints a README section with a badge and the install and
  `enver remote add` commands. An existing file is never overwritten: init
  exits 1 and leaves it as it is. The repository also ships a composite GitHub
  Action at its root (`neiromaster/enver@<tag>`, input `files`, default
  `enver.yaml`): it installs enver with the repository's own installer and
  runs `enver validate --strict --file` on each named file, which fails on
  errors and on warnings alike — a `~`-marked secret left in plaintext
  included.

- **New:** shell hook: `enver hook bash|zsh|fish|pwsh` prints a shell function
  named `enver` that adds `enver use <profiles...>` (compose like `x`; no
  argument uses the default profile), `enver off` (unset what `use` set and put
  the shell's own values back) and `enver current` (the active profile label,
  or `none`). The scenario the function evaluates comes from `enver export
  --hook use|off --format bash|fish|powershell`; the state is kept in
  `ENVER_PROFILE`, `ENVER_EXPORTED` and `ENVER_SAVED`, not exported, so child
  processes do not see it. On a terminal `enver use` confirms with one
  `✓ <profile> applied (N variables)` line on stderr.

- **Fixed:** the npm packages of a pre-release went under a dist-tag named after
  the whole suffix (`beta.1` for `0.21.0-beta.1`), so every beta of every
  version claimed `beta.1` in turn and `@enver-go/enver@beta` resolved nothing.
  A pre-release now publishes under the first identifier of its suffix — `beta`
  for `0.21.0-beta.1`, `rc` for `0.21.0-rc.1` — a single channel across betas.

## v0.21.0-beta.1 - 2026-12-28

- **Changed:** marking a plaintext value now leads to encryption in one step.
  The save of `enver edit` and `enver add` that first marks a stored plaintext
  value asks `1 marked value is stored in plaintext. Create an encryption key
  and encrypt it now?` when no key exists, or `1 marked value is stored in
  plaintext. Encrypt it now?` with a key at hand that can seal — answering yes
  creates the key (the same protection question as `enver keygen`) and encrypts
  the marked values; declining leaves the marks, and the offer is not repeated
  for a mark already saved. `enver encrypt` on a terminal without a key asks
  `No encryption key found. Create one now?`, creates the key and encrypts,
  and prints `aborted` when declined; off a terminal it still refuses with
  `no key found` and exit code 4. The plaintext warning of `show` and
  `validate` now hints only the encrypt step (`hint: enver encrypt -g`, or
  `hint: run enver encrypt and enver encrypt -g` when both files hold marked
  values) and no longer prints `run enver keygen, then …`.

- **New:** interactive `enver keygen` first asks how the key should be
  protected — a passphrase (`1`, the default) or a random key (`2`); `--random`
  skips the question. A passphrase is checked for obvious weakness — minimum 12
  characters, not in the list of common passphrases, not mostly a keyboard
  sequence, not a repeated short fragment, and not a uniform character set
  (only digits, only lowercase or only uppercase letters up to 16 characters)
  — and refused with the reason and a hint; `--weak` accepts a weak phrase
  after a warning instead. Outside a terminal `keygen` without `--random`
  refuses with `enver: keygen is interactive; use --random`.
- **Changed:** `enver keygen` stores the key in the system keychain when one is
  available and in the key file otherwise, at a terminal and outside it, and
  prints `key stored in the keychain` or `key stored at <path> (mode 0600)`;
  `--key <path>` still names the key file even when a keychain is available. A
  script that looked for the key file on a machine with a keychain now finds
  the key in the keychain (`enver key status` shows where the key is). The
  editor's offer to create a missing key asks the same protection question and
  prints the same summary line.
- **New:** `enver key` commands, and the system keychain as a key source.
  `enver key status` prints one line — where the key comes from and whether it
  can encrypt (`key: available (keychain), can encrypt`, or
  `key: none (run enver keygen)`). `enver key move --to keychain|file` writes
  the key to the target, reads it back to check it, and only then removes the
  source copy; a target holding a different key is refused unless `--force`.
  `enver key export` prints the key and its salt as JSON (with a stderr warning
  when stdout is a terminal), and `enver key import` reads that JSON from stdin
  and refuses an existing key unless `--force`. The key is now looked up in the
  order `--key`, `ENVER_KEY`, the keychain, the key file, a passphrase prompt;
  a keychain that refuses access is exit code 4 and the key file is not tried
  after it. Passphrase recovery now asks `Keep the key so you are not asked
  again? [Y/n]` and writes nothing when the answer is no.
- **Breaking:** `enver pull` is now an alias of `enver remote update`. Its
  `--as`, `--no-prefix`, `--rm` and `--list` flags are removed and refused with
  exit code 2 (`enver: pull is an alias of remote update; list records with
  enver remote list`, and the matching sentence naming `enver remote rm`).
  Register a source with `enver remote add`, list records with
  `enver remote list`, and remove a record with `enver remote rm`.
- **New:** the `enver remote` group (`add`, `list`, `update`, `diff`, `rm`,
  `pin`): `remote add` prints a trust screen (profiles brought, new hosts, keys
  that can change what runs, needs from you, next command), asks before a new
  host or a dangerous key (or needs `--yes` outside a terminal), `--dry-run` and
  `remote diff` print the plan without writing, `remote pin` pins a record to
  its downloaded commit or to a ref, and `remote list --refresh` compares records
  with their source and marks updates available while a plain listing stays
  offline.
- **Breaking:** registering a `github:` source without `@ref` (through
  `enver remote add <source> --as <name>`) now pins the record to the repository's
  latest semver tag, or to the commit behind HEAD when the repository has no
  tag, instead of following the default branch. The command says so when it fell
  back to the commit or could not pin the record at all. To follow the branch as
  before, pass `@HEAD` or `@<branch>`. An `https:` source registered without a
  ref stays without one, and the command now warns that the record is unpinned.
- **Breaking:** `enver show --format json` now masks values marked with `~`,
  values encrypted at rest and credentials in a URL by default, with the same
  mask the text output prints. Pass `--no-mask` to print the real values, as
  before. `enver export` and `enver dotenv` stay unmasked.
- **Breaking:** every refusal now has its own exit code. Apart from a
  config/trust refusal (3) and a decrypt failure (4), refusals used to exit 1:
  usage mistakes, problems in the config (`enver validate` included), key
  problems other than a decrypt failure, and remote problems. A script that
  matched 1 for any of those must match the new code:

  - `0` success; `1` failure (a file could not be written, an internal
    error).
  - `2` usage mistake: an unknown command or flag; a flag without its value,
    or with a value it does not take; a wrong number of arguments; flags that
    cannot go together, such as `--file` with `--global` or `--local` with
    `--global`; `enver x` without `--`; `enver add` or `enver edit` started
    outside a terminal.
  - `3` problem in the config: a file that cannot be read or parsed; a
    profile that is not found; an `extends` cycle; a remote value that breaks
    the rules for pulled content; a write to a `./.enver.yaml` you have not
    allowed; a value in a format this version cannot read; `enver validate`
    finding errors, or finding warnings under `--strict`.
  - `4` key problem: no key while a profile holds encrypted values; a wrong
    key; a value encrypted for another key name; a `--key` file or
    `ENVER_KEY` that cannot be used.
  - `5` remote problem: a fetch that failed; content a pull refused; a
    declaration tree that cannot be walked.

  `enver x` still leaves with the exit code of the command it ran (126 and
  127 are its own), `enver update --check` keeps 0/1/2, and a cancelled
  `enver add` or `enver edit` still exits 0 and writes nothing. A CI step or
  git hook that runs `enver validate` and checks for 1 must check for 3, or
  simply for non-zero.
- **Breaking:** `enver show` without a key refuses with exit code 4 when the
  profile holds encrypted values, the way `show --format json` already did.
  It used to exit 0 and print the profile with
  `(cannot decrypt: no key — run enver keygen)` in place of each value it
  could not read. Nothing reaches stdout now. A script that ran `show` and
  checked for 0 gets 4 instead: pass the key (`--key`, or `ENVER_KEY`), or
  create one with `enver keygen`. The interactive `enver add` and `enver edit`
  still open without a key.
- **Security:** `enver remote add` and `enver remote update` refuse connections
  to loopback, link-local, CGNAT, private and unspecified addresses unless
  `--allow-private` is passed.
  The check is on the address of the connection, not on the host name, so a
  name resolving to one of them and a redirect to one are refused too; the
  message names the record and the address and suggests the flag. A fetched
  file may not declare a nested `file:` source, and no record may pin a ref on
  a `file:` source.
- **New:** `enver remote add file:<path> --as <name>` registers and pulls a local
  file as a remote record, with no network. The path is stored absolute; the
  record itself does not count against the tree's record, byte or depth
  limits, and records it declares are fetched as usual.
- **New:** `--allow-private` on `remote add`, `remote update`, `remote diff`
  and `remote list --refresh` turns off the refusal of private
  addresses for that fetch, explicitly and wholly. It is not stored, and it is
  not a flag of `remote rm` or `remote pin`.
- **Changed:** every refusal about a key states what went wrong on the first
  line and carries what to do next on a line of its own, as other refusals
  do. The remedy used to be spelled inside the first line. Three next steps
  cover the class. No key at hand, for `x`, `show`, `export`, `dotenv`,
  `encrypt` and `decrypt`:

  ```console
  enver: no key found (encrypted: API_KEY, DB_PASS)
    hint: enver keygen, or pass --key <file>, or set ENVER_KEY
  ```

  The same next step, with a first line of its own, on the refusals of a
  write that would put a marked value in the file unencrypted, by `add` or
  by `edit`: `refusing to write TOKEN in plaintext: no key is available`,
  or, when the value is already encrypted, `refusing to overwrite the
  encrypted value of TOKEN: no key is available`.

  A key that does not open the values, for `x`, `show`, `export` and
  `dotenv`:

  ```console
  enver: decryption failed: wrong key, or the values were encrypted for a different key name (encrypted: API_TOKEN, DB_PASS; cipher: message authentication failed)
    hint: pass the key that encrypted it with --key, or set it in ENVER_KEY; a new key (enver keygen --force) will not open it
  ```

  `enver encrypt` and `enver decrypt` refuse the same way when the key does
  not open what is already in the file, naming that file; both keep their
  exit code 1:

  ```console
  enver: existing encrypted values in /path/to/config.yaml use a different key
    hint: pass the key that encrypted it with --key, or set it in ENVER_KEY; a new key (enver keygen --force) will not open it
  ```

  A key passed in `ENVER_KEY` that cannot encrypt, for `enver encrypt`:

  ```console
  enver: ENVER_KEY carries no salt, so it cannot encrypt
    hint: pass --key <file>, or run enver keygen
  ```

  A key that cannot be used at all, one of the wrong length or not in the
  form a key is written in, still prints its first line alone. The next step
  is a sentence, not a command line, so it repeats no flags of the session.
- **Fixed:** seven refusals left with exit code 1 although the documentation
  already promises the code of their class. They now leave with that code;
  the messages did not change. Code 3 (a problem in the config) instead of
  1: `enver publish --set` on a file that holds more than one YAML document
  or one that cannot be parsed, and `enver import` when the file to import
  does not exist. Code 4 (a key problem) instead of 1: `enver encrypt` when
  `ENVER_KEY` is set, since it carries no salt and nothing can be encrypted
  under it; `enver encrypt` or `enver decrypt` when the key does not open
  the values already encrypted in the file; and `enver add` when a typed value
  would overwrite an encrypted value and no key is available. A script that
  matched 1 for one of these must match 3 or 4 now, or simply non-zero.
- **Changed:** refusals and warnings about pulled content state what happened on
  the first line and carry what to do next on a line of their own, as other
  refusals do. The next step used to follow the fact after a semicolon. It covers
  a remote value that references a secret or sets a key that can change what runs,
  a pull of a record that is not registered or that is declared in another config
  layer, the removal of a nested record on its own, a pull that gets a 404, a
  takeover accepted outside a terminal, and the refusals of `seal`. A step that is
  one command is printed as a command line with the global flags of the run, so it
  reads the same config:

  ```console
  enver: cannot seal team.yaml: no pulled content for "llm"
    hint: enver pull --file team.yaml
  ```

  A pull that gets a 404 keeps the name of the record it was made for:

  ```console
  enver: remote "acme": fetch <source>: 404 Not Found
    hint: is the repository private, is the file named something else (github:owner/repo/<path>), does the ref exist?
  ```

  The warnings a command prints while it loads the config do the same: the fact on
  the first line, the step on the second. They cover stored content that came from
  another source than its record names, content with no pull state to compare, a
  child record whose content was never pulled, content that cannot be read and
  content that no declared record reaches:

  ```console
  warning: remote "acme": content was fetched from https://example.com/old.yaml, but the record now points at https://example.com/llm.yaml
    hint: enver pull acme
  ```

  The step of the last of these warnings names every file the orphaned record left,
  where it used to name the first one only, so that following it ends the warning
  in one pass:

  ```console
  warning: remote "stray": stored content has no record declaring it, so its profiles are not loaded
    hint: remove ~/.config/enver/remotes/stray.meta, ~/.config/enver/remotes/stray.yaml or register the record
  ```
- **Changed:** the warning `enver keygen` prints before it overwrites a key
  that encrypted values still depend on states the fact on the first line and
  the next step on a line of its own. The step used to follow the fact on the
  same line, as a command in back quotes that repeated the flags of the run:

  ```console
  warning: overwriting the key makes existing encrypted values unreadable
    hint: run enver decrypt with the old key first to migrate
  ```

- **Changed:** the first-run message, the one `enver x`, `enver show`,
  `enver export`, `enver dotenv` and `enver default` print when no profile is
  defined, is now two lines: what is wrong on the first, what to do next on a
  line of its own. It used to be one line with two commands in back quotes.
  The next step offers two commands, so it is a sentence: it names the
  commands without the flags of the run, even when `--config` or `--file` was
  given:

  ```console
  enver: no profiles defined yet
    hint: run enver add, or enver import <file> <profile>
  ```

  `enver list`, which is not refused, prints the same sentence in place of
  `Create one with ...`:

  ```console
  $ enver list
  (no profiles defined)

  run enver add, or enver import <file> <profile>
  ```

  The exit codes are unchanged (3 for the refusals, 0 for `enver list`), and
  `enver list --format json` still prints a bare empty array.

- **Changed:** the lead to encrypting, the one `enver show` and `enver validate`
  print while a `~`-marked value is stored in plaintext, is now a warning: how
  many values are in plaintext on the first line, and the next step on a line
  of its own. It used to be one line that counted the values inside the step
  and spelled each command in double quotes:

  ```console
  $ enver show work
  hint: run "enver encrypt -g" to encrypt 1 marked value(s)
  ```

  ```console
  $ enver show work
  warning: 1 marked value is stored in plaintext
    hint: enver encrypt -g
  ```

  When a key has to be created first, or both the global and the local file
  hold one, the step is a sentence, and each command of it repeats the flags of
  the run (`--chdir`, `--config`, `--file`, `--key`) the way the one command
  does, so that following it writes the files that were shown:

  ```console
  warning: 2 marked values are stored in plaintext
    hint: run enver keygen, then enver encrypt and enver encrypt -g
  ```

  It is a warning, not a refusal: the exit codes are unchanged.

- **Changed:** `enver import` with a wrong number of arguments now prints its
  usage line, `usage: enver import <file> [profile]`, instead of an argument
  count. The full table of exit codes is in `docs/cli.md`.
- **Changed:** `enver import` refuses to add a new key to a profile whose
  `extends` chain cannot be walked — a parent no layer holds, or a cycle —
  and leaves with exit code 3, writing nothing. On such a chain nothing can
  say whether the key comes from a parent, where it may be stored encrypted.
  A key the profile already holds is still imported. The import used to write
  the key and leave with 0:

  ```console
  $ enver import app.env app
  enver: cannot set B, NEW in app: its extends chain cannot be walked (profile "missing-parent" not found)
    hint: fix the extends chain of the profile, then set the key
  ```

  To import anyway, point `extends` at a profile that exists first, for
  example with `enver import app.env app --extends real`.
- **Changed:** a missing profile is now refused in two lines: what happened
  on the first, what to do next on a line of its own, with a suggested
  command that can be copied into the shell as it is. It used to be one line,
  `enver: profile "glmm" not found; did you mean "glm"?`, and is now:

  ```console
  enver: profile "glmm" not found
    hint: did you mean "glm"?
  ```

  The list of available profiles and the remote whose content is not pulled
  work the same way; the last one suggests `enver pull llm` instead of
  spelling the step out around it. A suggestion that is a command repeats
  `--chdir`, `--config`, `--file` and `--key` right after its verb, so it
  reads the same config and opens the same values as the run that refused,
  for example `enver pull --chdir DIR --config FILE llm`. Every refusal of
  `enver x` itself now starts with `enver x:` instead of `enver:`, so a
  caller can tell enver's own message from the output of the command it ran:

  ```console
  enver x: no key found — run `enver keygen` or set --key/ENVER_KEY (encrypted: TOKEN)
  ```

  The exit codes and stdout are unchanged, and `--format json` still prints
  nothing on stdout when a command refuses. Other messages that spell the
  next step inside the line keep their wording (apart from that `enver x:`
  name); the report of `enver validate` gained its own `hint:` lines later
  in this section. A script or a git hook that matched the old text exactly,
  for example `grep 'not found; did you mean'`, must match the two lines now.
- **Changed:** `enver x` without the `--` that ends the profile list is now
  refused in two lines: what is missing on the first, the shape of the line
  on the second:

  ```console
  enver x: missing `--` before the command
    hint: enver x <profile> -- <command>
  ```

  The second line is the same whatever the command line was. It does not
  repeat the line you typed: that one is already in the shell history, and
  a word of it — one with a space, an empty one, one with a quote — would
  come out in a form the shell may read back as other words. Being a shape
  and not a command, it repeats no global flags. It used to be one long
  line that explained how the line was read. With no command at all —
  `enver x dev`, `enver x` or `enver x --` — the refusal is one line,
  ``enver x: a command is required after `--` ``, without the sample line it
  used to carry. The exit code (2) and stdout are unchanged.
- **Changed:** a command that falls back to the default profile now refuses
  in two lines when no default is set: what happened on the first, the
  command that sets the default on a line of its own. It used to be one line
  with that command in back quotes after the fact:

  ```console
  enver: no default profile set; set one with `enver default <profile>`
  ```

  and is now:

  ```console
  enver: no default profile set
    hint: enver default <profile>
  ```

  `enver show`, `enver export`, `enver dotenv` and `enver x` without a profile
  work the same way, with `no profile specified and no default set in config`
  as the fact. The suggested command repeats `--chdir`, `--config`, `--file`
  and `--key` right after its verb, as the other suggested commands do. The
  exit code (3) and stdout are unchanged. A script or a git hook that matched
  the old text exactly, for example `grep 'set one with'`, must match the two
  lines now.

- **Changed:** a profile that only a `./.enver.yaml` you have not allowed
  defines is now refused in the same two lines as any other missing profile,
  with the command that lets the file load as its next step. It used to be
  one line that also named the file and the command, followed by a second
  line suggesting a profile with a similar name:

  ```console
  enver: profile "mine" not found; ./.enver.yaml defines it but is not trusted (hint: enver allow)
    hint: did you mean "miner"?
  ```

  Now the refusal is the fact alone, and the similar name is no longer
  suggested: the profile asked for exists, in the file that was skipped, so
  a different profile is not what to do next. The notice about the skipped
  file is printed before the refusal, as before:

  ```console
  enver: ignoring untrusted ./.enver.yaml (never allowed)
    hint: enver allow
  enver: profile "mine" not found
    hint: enver allow
  ```

  The exit code (3) and stdout are unchanged. A missing profile that no file
  defines is still refused with `did you mean` or `available:`, as before.
- **Changed:** a value in a format this version does not read (`enc:v3:`) is
  now refused in two lines: what happened on the first, the two steps that
  work on a line of their own. The steps used to follow the fact on the same
  line, as commands in back quotes:

  ```console
  enver: unsupported encrypted value "enc:v3:"; this enver version no longer reads enc:v3 — run `enver decrypt` with an earlier release, then `enver encrypt` with this one
  ```

  and are now:

  ```console
  enver: unsupported encrypted value "enc:v3:"
    hint: this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one
  ```

  `show`, `x`, `export`, `dotenv`, `encrypt` and `decrypt` all refuse this
  way. The step is two steps and not one command, so it repeats no global
  flags. A report of `enver validate` is still one line per finding, so there
  the two steps follow the fact on the same line:

  ```console
  global: error: work: "TOKEN": unsupported encrypted value "enc:v3:"; this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one
  ```

  The exit code (3) and stdout are unchanged. A script or a git hook that
  matched the old text exactly, for example `grep 'run `enver decrypt`'`,
  must match the new wording.
- **Changed:** a write to a `./.enver.yaml` you have not allowed (`enver add`,
  `enver edit`, `enver import --local`, `enver pull --local` …) is now refused
  in two lines: what was not done on the first, what to do about it on the
  second. It used to be one line with the command in back quotes:

  ```console
  enver: ./.enver.yaml is not trusted, so enver will not write to it; review it and run `enver allow` first
  ```

  Now:

  ```console
  enver: ./.enver.yaml is not trusted, so enver will not write to it
    hint: review it, then run enver allow
  ```

  The second line is review first and then a command, so it is a sentence and
  repeats no global flags. The exit code (3) is unchanged, and the refused
  write still leaves the file as it was.
- **Changed:** the error `enver validate <file>` reports for a value in a
  format this version cannot read now states what to do as a plain sentence:
  the commands of the step come without back quotes, and the sentence repeats
  no flags of the run, even when `--chdir`, `--config` or `--file` was given.
  The step used to be spelled inside the line as commands in back quotes, and
  each of them repeated the flags of the run. The report is still one line
  per finding, with the step after the fact on the finding's own line:

  ```console
  $ enver validate --chdir /work f.yaml
  f.yaml: error: a/TOKEN carries enc:v3:, which this enver build cannot read; run enver decrypt with a release that reads that format, then enver encrypt with this build
  ```

  The same report for a file that mixes such a value with one this version
  reads states its step the same way (`re-encrypt every value with this
  enver build`). The line of a file marked for publication does not change,
  and neither does what `enver pull` prints when it refuses such content: one
  line, as before. The exit codes are unchanged.
- **Changed:** a value in a format this version does not read, other than
  `enc:v3:` (for example `enc:v2:`), is now refused in the same two lines:
  what happened on the first, the two steps that work on a line of their
  own. The advice used to follow the fact on the same line, and it sent the
  reader in a circle: a release that reads the value cannot write the format
  this version reads. The refusal used to be one line:

  ```console
  enver: unsupported encrypted value "enc:v2:"; this enver build cannot read it — re-encrypt with a compatible version
  ```

  and is now:

  ```console
  enver: unsupported encrypted value "enc:v2:"
    hint: run enver decrypt with a release that reads that format, then enver encrypt with this build
  ```

  `show`, `x`, `export`, `dotenv`, `encrypt` and `decrypt` all refuse this
  way. The step is two commands, the first of them run by another release, so
  it is spelled as a sentence and not as one command to copy. A report of
  `enver validate` is still one line per finding, so there the step follows
  the fact on the same line. The report line used to be:

  ```console
  global: error: dev: "OLD": unsupported encrypted value "enc:v2:"; this enver build cannot read it — re-encrypt with a compatible version
  ```

  and is now:

  ```console
  global: error: dev: "OLD": unsupported encrypted value "enc:v2:"; run enver decrypt with a release that reads that format, then enver encrypt with this build
  ```

  The exit code (3) and stdout are unchanged. A script that matched the old
  text exactly, for example `grep 'compatible version'`, must move to the
  new wording.
- **Fixed:** the value of a global flag in a suggested command is now quoted
  whenever a shell would not read it back as it was typed. It used to be
  quoted only when it held a space, so a copied hint broke or did something
  else as soon as the value held another such character. A config under a
  name with an apostrophe, for example:

  ```console
  enver: profile "team/x" not found
    hint: enver pull --config "it's.yaml" team
  ```

  Copied before, the line ended at the apostrophe and the shell reported an
  unterminated string. A value with a semicolon, an ampersand, a pipe, `<` or
  `>` was worse: the shell took the rest of the line as another command or as
  a redirection. On POSIX a backslash was lost from the value.

  A value stays bare when every character of it is a letter, a digit, `.`,
  `-`, `_` or `/` (on Windows `\`, `:` and `~` too), so ordinary names and
  paths look the same as before. Two values are quoted but still do not come
  back through a POSIX shell: one with `$` and one with a backtick, because
  double quotes do not protect them.
- **Fixed:** the messages `enver` prints when something needs attention now
  escape control and format characters, so a name read from a file or taken
  from the command line cannot drive the terminal. Until now five of them
  were printed without that escape: the warnings and notes printed while the
  config loads, the reason the editor gives when it refuses to save, the
  warning of `enver allow` about a file that does not load, the path in
  the header of the file shown before you trust it, and the warning of
  `enver keygen` about overwriting a key. A control character in
  such a name now shows as its escape, for example `\x07`. One kind of
  output is not escaped yet: the reports some commands print, such as that
  of `enver validate`.
- **Changed:** the file `enver` shows before you trust it (the answer `s` at
  the trust question) is shown as lines, the way `cat` shows a file: its last
  line ends with one line break whether or not the file has one, and empty
  lines at its end stay. A control character in it is shown as its escape of
  a fixed width, the same as in every other message, so a bell is `\x07` and
  a carriage return is `\x0d`; they used to be shown as `\a` and `\r`.
- **Changed:** `enver` no longer looks for one of its own commands inside the
  words of a message, to rewrite the text and add the global flags of the
  run: the next step is carried as data and printed as it is. In the report
  of `enver validate`, a finding whose next step is a command now takes two
  lines: the fact on the report line, then the command on the next line,
  starting with two spaces and `hint: `. The command repeats the global flags
  the run was started with, right after its verb. A finding whose next step
  is a sentence (reasoning, or two steps that are not one command to copy)
  keeps its one line, with the sentence after the fact on the same line.
  A profile that extends a parent in a remote whose content was never pulled
  used to report:

  ```console
  global: error: dev: extends "team/base" which does not exist (remote "team" is declared but its content is not pulled, so run `enver pull team` to fetch it)
  ```

  and is now:

  ```console
  global: error: dev: extends "team/base" which does not exist (remote "team" is declared but its content is not pulled)
    hint: enver pull team
  ```

  The exit code (3) and stderr (`enver: config has errors`) are unchanged.

  Three refusals that used to spell their command inside the first line do
  the same: a `--file` that names a file that does not exist, a profile that
  comes from pulled content and has no copy in your own files (for `remove`,
  `rename` and `duplicate`), and `pull --as` given without a source. A
  missing config file used to refuse with:

  ```console
  enver: config file missing.yaml does not exist; create it with `enver add --file missing.yaml`
  ```

  and now prints:

  ```console
  enver: config file missing.yaml does not exist
    hint: enver add --file missing.yaml
  ```

  For other commands that refuse such a profile, the fact line keeps its
  second half and only the command moves to the `hint:` line. The last line
  of the summary of `enver pull --rm` and of `enver import` no longer puts
  the commands in backquotes; the text and the flags are the same. A script
  or a git hook that matched the old one-line text of these messages exactly
  must match the two lines now.
- **Fixed:** the file-mode warning of `enver validate` (a config file readable
  by other users that holds marked values in plaintext) used to spell its two
  commands inside the report line, with `chmod 600 <path>` bare, so with a
  space in the path the copied command addressed other files. The commands
  are now printed as a choice on the `hint:` line, and the path is quoted by
  the same rule as the value of a global flag (quoted only when a shell would
  not read it back as typed). The encrypt of the step now addresses the file
  the finding is about: `-g` when the finding is about the global config, as
  a bare `enver encrypt` encrypts the local `./.enver.yaml` and would leave
  the global file as it was; `--file <path>` when it is about a named file,
  which the step named before as well. A named file under a path with a
  space used to warn:

  ```console
  /home/me/project/with space/x.yaml: warning: dev: "TOKEN" is marked secret but stored in plaintext
  /home/me/project/with space/x.yaml: warning: /home/me/project/with space/x.yaml is readable by other users (mode 0644) and holds plaintext secrets; run `chmod 600 /home/me/project/with space/x.yaml` or `enver encrypt --file "/home/me/project/with space/x.yaml"`
  ```

  and now prints:

  ```console
  /home/me/project/with space/x.yaml: warning: dev: "TOKEN" is marked secret but stored in plaintext
  /home/me/project/with space/x.yaml: warning: /home/me/project/with space/x.yaml is readable by other users (mode 0644) and holds plaintext secrets
    hint: run chmod 600 "/home/me/project/with space/x.yaml", or enver encrypt --file "/home/me/project/with space/x.yaml"
  ```
- **Fixed:** `enver publish --set` printed the line about warnings under a
  file that has none, when the path of the file holds the word `warning:`
  followed by a space, as a directory of that name does. The line was
  printed when any line of the report held that word, and the path opens
  every line of the report. A clean file under such a path used to print:

  ```console
  /home/me/project/warning: dir/clean.yaml: ✓ valid for publication
  ✓ publish mark set
  fix the warnings, then run: enver validate --file "/home/me/project/warning: dir/clean.yaml"
  ```

  and now prints:

  ```console
  /home/me/project/warning: dir/clean.yaml: ✓ valid for publication
  ✓ publish mark set
  ```

  A file with warnings keeps the line.
- **Changed:** `enver edit` now leaves the file alone when the session changed
  nothing: no variable, comment, mark, sealed flag, `extends`, `unset`, default
  toggle or profile deletion was touched. The file's bytes and its modification
  time stay as they were, and the closing line still reports the profile as
  updated. It used to rewrite the file (and so the layout of unchanged keys)
  whenever the session closed with Done, including a session that only opened
  a profile whose values are held encrypted and closed it again.
- **Changed:** `enver edit` now refuses to save a new key into a profile whose
  `extends` chain cannot be walked — a parent no layer holds, or a cycle. The
  editor stays open on the menu with the refusal printed above it and writes
  nothing; the wording is the one `enver import` prints for the same profile:

  ```console
  cannot set NEW in work: its extends chain cannot be walked (profile "ghost" not found)
  ```

  A key the profile already held is still saved. The edit used to write the key
  and leave a profile that would not load again.
- **Changed:** `enver add` now leaves the file alone when the session changed
  nothing: no variable added to an existing profile, or every typed variable
  matching what the profile already holds. The file's bytes and its
  modification time stay as they were, and the closing line still reports the
  profile as written. It used to rewrite the file whenever the session finished.
  When the session does change the profile, the profile is laid out by the
  profile writer — its `env` keys in alphabetical order with quoting
  normalised, and its `unset` list on one line (`unset: X` rather than
  `unset: [X]`) — while the comments above its entries and the other profiles
  of the file stay as they were.
- **Changed:** `enver add` now refuses to save a new key into a profile whose
  `extends` chain cannot be walked — a parent no layer holds, or a cycle — with
  the wording `enver import` and `enver edit` print, and leaves with exit code
  3:

  ```console
  cannot set NEW in work: its extends chain cannot be walked (profile "ghost" not found)
  ```

  A key the profile already held is still saved. The add used to write the key
  and leave a profile that would not load again.
- **Changed:** `enver add` now prints a note when a typed key defines a key the
  profile's `unset` fences:
  `unset X lifted: a profile cannot both set and unset a key`. The fence is
  lifted with the note, as `enver edit` does; the add used to lift the fence
  silently. A new profile left empty is now refused with the same wording the
  editor uses — `a profile needs at least one env var, an extends, or an
  unset` — instead of `a profile needs at least one env var or an extends`.
- **New:** rows of the `enver edit` menu answer to single keys: `e` (or
  Enter) opens the row's card, `d` deletes the variable (own rows only), `~`
  toggles the secret mark, and `u` toggles the unset fence. The cursor row
  shows its keys beside its label, e.g.
  `enter/e edit · d delete · ~ mark · u fence`, with the words following its
  state (`~ unmark`, `u unfence`, no `d delete` on an inherited row). `~` and
  `u` on an inherited row take it over the way the **Secrets…** menu does,
  and deleting an own variable whose fence stands keeps the fence and prints
  the notice the **Delete variable** picker prints.
- **New:** when **Encrypt now** in `enver edit` finds no key at all (no key
  cache, no `--key`, no `ENVER_KEY`) and a terminal is there, it now asks
  `No encryption key found. Create one now?` (default Yes) and, on yes, runs
  the passphrase keygen and goes on to encrypt once the key is written.
  Declining, or a run without a terminal, notes the plaintext and leaves the
  marks in place as before.
- **Changed:** the one-variable card of `enver edit` (Add variable, or an own
  or inherited row) now says `blank name finishes without changes` — and
  `(blank finishes without changes)` after the invalid-name rule — because a
  blank name leaves the profile as it was. The collection card of `enver add`
  keeps `blank name finishes`.
- **New:** `enver show` answers for single keys: `-k` / `--only KEY`
  (repeatable) shows just those keys, in text and JSON; the plaintext-secret
  warning then counts only the keys shown. An unknown key is refused before
  anything is printed, with the nearest key or the list of keys there are as
  its next step. `--keys-only` prints the names of the keys the profile sets,
  one per line, without values or a warning; it cannot be combined with
  `--format json`.
- **New:** `enver list` now shows every layer a profile has a copy in
  (`local, global`, `remote:<name>`, `file` under `--file`), how many keys the
  profile sets itself and how many its resolved chain carries (`?` in TOTAL
  when the chain does not resolve), and the profile's `description:`. In
  `--format json` the listing gains `layers` and `description` fields.
- **Changed:** the text table of `enver list` replaces the `VARS` column with
  `LAYER`, `OWN` and `TOTAL` columns and adds a `DESCRIPTION` column, with two
  spaces between columns: `PROFILE EXTENDS LAYER OWN TOTAL DESCRIPTION`. A
  long `EXTENDS` list is cut with `…`.
- **Security:** the text output of `enver show` and `enver list` now escapes
  control and format characters in keys, values, comments, profile names,
  layers and descriptions (`\xNN` / `\uNNNN`), so a YAML scalar that spells
  ESC or a bidi override reaches the terminal as text. JSON, `export` and
  `dotenv` keep their bytes.
- **New:** `enver edit --editor` opens the file a profile lives in in
  `$EDITOR`, the way `crontab -e` does, instead of the interactive menu.
  With no profile named it opens the default user config (global, or
  `--local` / `--file`), which repairs a file that no longer loads. The
  editor works on a temporary copy; the saved document must pass the same
  check as a load and, when a profile was named, still define it. A refused
  document names the reason and, on a terminal, offers `Edit again? [y/N]`:
  `y` reopens the editor on the same copy, anything else leaves the file as
  it was with exit code 3. A session that changes nothing does not rewrite
  the file. `EDITOR` may carry arguments (`EDITOR="code --wait"`); without it
  the command is a usage error (code 2) with a hint.
- **New:** `enver diff <a> <b>` shows what differs between two resolved
  profiles: keys only one of them sets (`-K=V` for the first, `+K=V` for the
  second) and keys both set to different values (both lines). Profiles that
  resolve to the same env print nothing and exit 0. Values are masked as in
  `enver show` unless `--no-mask` is passed; `--format json` carries the
  same differences in structured form (`a`, `b`, `only_in_a`, `only_in_b`,
  `changed`).
- **Breaking:** a remote declaration tree may now nest 8 records deep instead
  of 16; a deeper tree is refused before anything is written. The refusal
  spells the chain out by record path (`deep -> c -> …`) instead of by source
  URL.
- **Changed:** a pull no longer re-downloads a pinned remote whose stored
  content and sidecar still match its declaration, and it rewrites content,
  sidecars and the config record only when they differ, so repeating a pull
  that changes nothing touches no file.
- **New:** a profile can declare `requires:` — variables it expects its
  consumer to supply, a scalar or a list, each name optionally marked with `~`
  for a secret expectation. `enver x`, `enver export` and `enver dotenv` refuse
  to launch (exit code 3, stdout empty) when a required variable is in neither
  the profile nor the process environment, naming the missing variables and
  the `enver edit` / `enver import` commands in the hint; a variable exported
  in the shell closes the requirement silently. A `~` requirement stored in the
  profile in plaintext warns on stderr and the run continues. `enver show`
  prints a `# requires:` line, `show --format json` and `list --format json`
  carry a `requires` field, `enver validate` lists unmet requirements per
  profile, and `validate --strict` fails an author's file whose `requires`
  names a key the same profile sets or unsets.
- **Changed:** `enver validate` no longer reports a profile that only declares
  `requires:` as empty, and a file's `requires` may name only variables the
  profile does not set or unset itself (`validate` warns and `--strict` fails
  the conflict).
- Infra: a tag with a pre-release suffix (`v0.21.0-beta.1`) publishes a GitHub
  release marked as a pre-release, so `enver update` and the installers keep
  resolving the last stable release, and the Homebrew cask is not updated for
  it; its npm packages go under the suffix's dist-tag (`beta`) rather than
  `latest`.

## v0.20.0 - 2026-12-07

- **Breaking:** this release changes how layered profiles resolve, which
  files enver reads, and how values are encrypted. Values an earlier release
  encrypted (`enc:v3`) are no longer readable, and no command rewrites them
  in place, so decrypt them **before** upgrading, with the release you have
  now:

  ```console
  enver decrypt   # before upgrading, in every config that holds encrypted values
  ```

  Then upgrade and run:

  ```console
  enver encrypt   # in the same configs: the new format
  enver validate  # what resolves differently now, and what no longer loads
  enver allow     # once in every project that has a ./.enver.yaml
  ```

  - `enver decrypt` and `enver encrypt` take each config that holds encrypted
    values: the global config, and `--local` or `--file <path>` for the
    others. The `~` marks stay, so `encrypt` seals the same keys again. If you
    upgraded first, install the previous release again, decrypt, then upgrade.
    A remote whose content still holds `enc:v3` values is refused at
    `enver pull` until its author does the same.
  - `enver validate` lists every profile an older release resolved another
    way (`layer-semantics-changed`), every copy that sets and unsets one key
    (the file no longer loads until you keep one), and every profile a remote
    value now refuses (`remote-policy`).
  - `enver allow`: `./.enver.yaml` loads only while its content is what you
    allowed. In CI, run it as a step or read the file with `--file`.
  - Encrypted values are now bound to their key name. Rename a key through
    `enver edit` rather than by hand, or it stops decrypting.

  The entries below describe each change in detail.
- **Changed:** a value that references its own key now starts from the
  shell's value of that name: `PATH: "/opt/tools:$PATH"` gives
  `/opt/tools:<your PATH>`. It used to expand to an empty string, as a
  reference loop does. Loops through other keys are unchanged, and a value
  from remote content still reads no shell variable, its own name included.
- **Breaking:** encrypted values are now written as `enc:v4`, bound to the
  name of the key they sit under (as the file spells it, without `~`).
  Ciphertext copied into another key no longer decrypts: enver exits with
  code 4 and says the value was encrypted for a different key name. Renaming
  a key in `enver edit` seals the value again under the new name. Values an
  earlier release encrypted (`enc:v3`) are no longer read: `show`, `x`,
  `export`, `dotenv`, `encrypt` and `decrypt` refuse with
  `unsupported encrypted value "enc:v3:"`, and `enver validate` reports each
  one as an error. Decrypt them with the earlier release before upgrading,
  then run `enver encrypt` again (see the first entry). New keys derive with
  256 MiB of argon2id memory.
- **Security:** remote ciphertext that your own key decrypts now draws a
  warning (`remote value decrypts with your key`): a remote's author seals with
  their key, so such a value is most likely your own, copied from a config you
  published.
- **Breaking:** `./.enver.yaml` loads only after you trust it. A project file
  arrives with every clone and pull and can patch your global profiles, so
  enver records the content you allowed and skips the file while its content
  differs: on a terminal it asks (`y` / `N` / `s` to show), elsewhere it skips
  the file with `enver: ignoring untrusted ./.enver.yaml` and a hint. After
  upgrading, run `enver allow` once in every project that has a
  `./.enver.yaml` (and as a step in CI, or read the file with `--file`).
  enver's own writes keep the file trusted; a write to a file you have not
  allowed exits with code 3. New commands: `enver allow [path]`,
  `enver deny [path]`, `enver trust list [--prune]`.
- **Breaking:** `show`, `x`, `export` and `dotenv` resolve layers with a
  simpler rule: a profile name stands for all its copies (remote content,
  global config, `./.enver.yaml`), a key is looked up in those copies from the
  top layer down and the first mention — a value or an `unset` — decides; only
  when no copy mentions the key do the parents count. What changes:
  - an `unset` in a lower copy now hides the key even when a parent brings it
    from a higher layer. For example, a remote profile `dev` with
    `unset: [K]` hides `K` from your patch `llm/dev: {extends: [mine]}` even if
    `mine` sets `K`. To keep the value, set `K` in the higher copy itself
    (`llm/dev: {env: {K: …}}`);
  - when several copies list the same parent, its place comes from the
    topmost listing: global `dev: {extends: [a, b]}` with local
    `dev: {extends: [a]}` now gives `a` the last word;
  - a copy that both sets and unsets the same key no longer loads
    (`profile "dev" both sets and unsets "K"; keep one`). Keep the value or
    the `unset`; to hide an inherited value, unset it without setting it;
  - profile names are checked when a file loads: `/`-separated segments of
    letters, digits, `-` and `_`, each starting with a letter or digit. Remote
    content and files marked `publish: true` allow at most one `/`.
  `enver validate` warns `layer-semantics-changed` for each profile the first
  three points affect, and `enver pull` refuses remote content with a copy
  that sets and unsets one key.
- **Breaking:** values from remote content are held to stricter rules, and a
  profile that breaks them does not resolve — `x`, `show`, `export`, `dotenv`
  and `seal` exit with code 3:
  - `$VAR` in a remote value no longer reads the shell: remote
    `X: "${HOME}"` now gives an empty string. Set the value in your own layer
    to keep it;
  - a remote value may refer only to keys that are not secrets (not
    `~`-marked, not encrypted): `remote value of H (remote:llm) references
    secret API; patch H in your layer`. Patch the key in your layer;
  - a remote value of a key that can change what runs (`PATH`, `HOME`,
    `SHELL`, `NODE_OPTIONS`, `LD_*`, `XDG_*`, `NPM_CONFIG_*`, `*_PROXY` and the
    others listed in `docs/remotes.md`) is refused
    unless your record lists it under the new `allow_keys:` field, or you patch
    the key yourself;
  - a `PATH` from remote content still reaches the child, but the command is
    looked up by the `PATH` enver was started with.
  `enver pull` warns about such keys in the content it stores, and
  `enver validate` reports the profiles that would be refused.
- **Changed:** `enver seal` resolves values from remote content by the remote
  rules and stores them with `$` escaped, so the sealed file reads back exactly
  what the remote value resolved to.
- **Changed:** an `extends` cycle error names the whole loop
  (`extends cycle: a -> b -> a`).
- **Changed:** `enver seal` writes each profile as one copy that stands for
  all its copies under the rule above: the parents of every copy, and each
  key's first mention from the top layer down, a value or an `unset`.
- **Fixed:** `enver import` into a profile that unsets an imported key no
  longer writes a file that fails to load: the import lifts the profile's own
  `unset` of that key and says so (`unset A lifted: …`), as `edit` does.
- **Changed:** `enver edit` no longer saves a profile that both sets and
  unsets a key. Adding or redefining a variable lifts the profile's own
  `unset` of it, with a note; unsetting a variable the profile defines asks
  whether to delete the variable or drop the new `unset`.
- **Changed:** `add`, `edit` and `import` preview and mark a profile by the
  same rule: the copies of the profile in lower layers count as what your copy
  overrides. Editing your `./.enver.yaml` copy of a global profile now lists
  the global copy's keys as inherited rows, and secret marks come from them
  too. A `--global` copy still ignores remote content whose record only the
  local file declares.
- Infra: the Release workflow gives each job only the permission it needs,
  tests and builds without a cache shared with other runs, and publishes the
  npm packages through the repository's `npm` environment. Publishing the npm
  packages again by hand takes them from the released tag, not from the branch
  the run starts on. Before the release job publishes anything, it checks that
  the Homebrew tap token is still accepted, so an expired token costs a re-run
  instead of a half-published release. goreleaser is pinned to one exact
  release, CI audits its own workflows, and Dependabot waits a week before
  picking up a new dependency release.

## v0.19.0 - 2026-12-05

- **Breaking:** mutating commands choose the file from the profile they
  change instead of writing `./.enver.yaml` by default:

  | Situation | Before | Now |
  |---|---|---|
  | profile only in the global config | `./.enver.yaml` (refused: not found) | the global config |
  | profile only in `./.enver.yaml` | `./.enver.yaml` | `./.enver.yaml` |
  | profile in both | `./.enver.yaml` | asks on a terminal; otherwise fails with `pass --local or --global` |
  | new profile, or none named | `./.enver.yaml` | the global config |
  | patch copy of a remote's profile | `./.enver.yaml` | the file that declares the remote (global first) |

  The new `--local` flag pins `./.enver.yaml`, as `-g/--global` pins the global
  config. To keep writing new profiles into the project file, add `--local`
  (`enver add --local dev`, `enver import --local .env dev`). Every success
  message names the file it changed, and completion for these commands offers
  the profiles of both files.

## v0.18.0 - 2026-12-05

- **New:** `enver completion install` writes the completion script where
  your shell loads it from — bash's `bash-completion/completions`, the first
  writable `$fpath` directory for zsh (else `~/.zfunc`, with the line to add),
  fish's `completions`, or a script dot-sourced from PowerShell's `$PROFILE`.
  The shell comes from `$SHELL` unless `--shell` names it; `--print-path`
  only shows the path. Running it again just refreshes the script.

- **Changed:** reading a `--file` that does not exist is an error:
  `x`, `show`, `export`, `dotenv`, `list`, `seal` and `validate <file>` say
  `config file <path> does not exist` instead of treating it as an empty
  config (`seal` used to write an empty sealed file). Writers create the file
  and any missing directories: `publish --file new.yaml --set` creates a
  marked file with an empty `profiles:` section instead of failing, and
  `publish --clear` on a missing file has nothing to do.

- **Security:** writing pulled content refuses a Windows directory junction
  inside the remote store, as it already refused a symlink there.

- **New:** the TUI's Name/Value/Comment form masks the value of a secret —
  an entry already marked, or a name typed with `~` — so it is not on screen
  while you edit it. `ctrl+r` shows and hides it.

- **New:** `enver show` and `enver validate` end with a hint when your own
  files hold `~`-marked values in plaintext:
  `hint: run "enver encrypt -g" to encrypt 1 marked value(s)` — naming
  `enver encrypt` for the local file, `-g` for the global one, and starting
  with `enver keygen` when there is no key yet. It goes to stderr.

- **Fixed:** `enver x` errors no longer repeat the binary name:
  ``enver: enver x: no `--` before the command`` is now
  ``enver: no `--` before the command``.

- **Fixed:** `enver x` sends the `claude code` terminal title, which switches
  VS Code's terminal into agent mode, only when the command is `claude`.
  Other commands get just the profile title.

- **New:** `enver x` sets `ENVER_PROFILE` in the child's environment to the
  profile label (`work`, or `base+slot` for a composition), so a status line
  or prompt can show the active profile; `docs/cli.md` has recipes for the
  Claude Code status line and starship. A profile's own `ENVER_PROFILE` is
  overridden, with a warning.

- **Breaking:** new config files are created private: `config.yaml`,
  `.enver.yaml`, pulled remote content and its directories get mode `0600`
  (`0700` for directories, `~/.config/enver` included) instead of `0644`/`0755`.
  Existing files keep their mode. To tighten files created before, run
  `chmod 600 ~/.config/enver/config.yaml .enver.yaml` and
  `chmod 700 ~/.config/enver`; `enver validate` now warns when a file others
  can read holds `~`-marked values in plaintext.
- **Changed:** every config write is atomic and synced to disk (a temp file
  renamed into place), so a crash mid-write leaves the previous file. A
  symlinked config is written at its target instead of being replaced by a
  regular file.

- **New:** a mistyped profile name gets a suggestion —
  `profile "prdo" not found; did you mean "prod"?` — or, when nothing is
  close and there are at most ten profiles, the list of available ones.

- **New:** short aliases for common commands — `run` for `x`, `ls` for
  `list`, `rm` for `remove`, `mv` for `rename`, `cp` for `duplicate`. A
  profile with one of these names stays reachable as before: `enver x run --
  cmd` (or `enver run run -- cmd`) selects it.

- **Changed:** `enver --help` groups the commands under Run, Profiles,
  Remotes, Secrets and Other instead of a hand-written list, and every command's
  help now shows example invocations. A subcommand's help lists only its own
  flags; the global ones are one line away, in `enver --help`.

## v0.17.1 - 2026-12-04

- **Security:** after recovering the key from your passphrase, enver now
  says where it cached it: `enver: key cached at <path> (mode 0600); delete it
  to forget the key`. The cache used to appear silently, leaving key material
  on a machine — a shared or borrowed one, say — without the user knowing.

- **Security:** a remote's ref can no longer be `.` or `..`. Path segments
  were already checked, but the ref is a segment of the raw URL a `github:`
  source resolves to, so `github:owner/repo@..` (or a record whose ref is
  `..`) fetched from outside the pinned repository.

- **Security:** `enver update` caps what it reads from the network — 1 MiB
  for release metadata and `checksums.txt`, 64 MiB for the archive — and
  refuses a release whose tag is not a plain version (`v1.2.3`,
  `v1.2.3-rc.1`). A hostile or broken server could otherwise make it buffer an
  unbounded response, or steer download URLs with a tag like `../x`.

- **Security:** `enver export --format powershell` now escapes every
  character PowerShell accepts as a single quote. Only the apostrophe used to
  be doubled, so a value containing a typographic quote (`‘ ’ ‚ ‛`) could end
  the string early and run the rest as code under `| iex`. Each of them is now
  doubled like the apostrophe.

- **Security:** `enver dotenv` escapes every `$` in a quoted value except
  the reference forms enver expands (`$VAR`, `${VAR}`, `${VAR:-x}` and the
  other operators), and escapes backticks. `$(…)` and backticks used to be
  written raw, so loading the file with `set -a; . .env` ran them as commands;
  so did bash arithmetic such as `$[A]` or `${X:A}`, which evaluates another
  variable's value and runs command substitutions in its array subscripts. One
  crafted value in any layer, remote ones included, executed code in the
  sourcing shell. For zsh, which subscripts `"$A[i]"` the same way, a
  reference directly before `[` or a non-ASCII character is written as
  `${A}`. `enver import` reads the
  escapes back.

- **Security:** `$VAR` interpolation no longer sees enver's own `ENVER_*`
  variables. A profile value such as `TOKEN: "${ENVER_KEY}"` used to expand to
  the decryption key and hand it to the child under another name, even though
  `enver x` withholds `ENVER_KEY` itself; it now expands to an empty string.
  The note `enver x` prints when it drops the key says so. A profile's own
  `ENVER_`-prefixed keys can still be referenced.

- **Security:** the TUI renders values it does not control — a remote or gist
  profile's values reach the edit screens as they were fetched. `x/ansi` is
  bumped to v0.12.0, which bounds-checks the escape-sequence parser: a CSI
  sequence with more than 32 parameters used to panic the renderer with an
  index-out-of-range error, so one crafted line in a fetched config could crash
  `enver edit` or an `enver x` run. `bubbles` moves to v2.2.2 as well;
  `bubbletea` stays at v2.1.2 because v2.2.0 and v2.1.3 add a 500ms terminal
  query drain on shutdown that the pty tests cannot answer.

## v0.17.0 - 2026-11-30

- **New:** `enver publish --file <file> [--set|--clear]` shows, sets, and clears
  a named file's `publish: true` mark without opening it in an editor. `--set`
  validates the candidate — the file with the mark applied — by the rules a
  consumer's pull applies and by the same health checks `enver validate` runs:
  an error leaves the file untouched, while a warning still writes the mark and
  prints the `enver validate --file <file>` line to re-check once it is fixed.
  `--clear` removes the mark without checking. Comments, key order, and every
  other section stay as they were; only a mark supplied through a top-level
  merge key, or one whose anchor other keys alias, is refused, since it cannot
  be rewritten in place.

## v0.16.0 - 2026-11-30

- **New:** `enver seal --file <file> -o <out> [--force]` writes a config file
  and the content pulled for it as one self-contained config that every read
  command takes with `--file`, offline and with no store beside it — the file
  a CI job consumes with `ENVER_KEY`. Values are copied as they stand and no
  key is needed; a record with no pulled content is refused, naming the pull.
  A value encrypted under another key, which the source only degrades per key,
  is a hard error from the sealed file, naming the key; patch such values in
  the source and re-seal. The sealed file is an ordinary, editable config;
  `--force` overwrites it.
- **Fixed:** `enver validate` warns on a value that embeds URL credentials and
  is stored in plaintext, not only on a `~`-marked one, so `--strict` catches
  a forgotten `enver encrypt` for `DATABASE_URL`-style values.
- **Fixed:** `enver pull` prints its per-record summary when one record fails
  partway through, so a CI log shows which records were refreshed.
- **Fixed:** `enver import` into a name only a remote provides writes the same
  patch copy `add` and `edit` do, and its summary now says which remote it
  patches; under `--global` it refuses a record the global file does not
  declare, as they do, instead of writing the copy regardless.
- **Fixed:** `enver default --clear` names the file that holds the default the
  command shows and the command that reaches it, instead of reporting nothing to
  clear in the write target.
- **Fixed:** `enver edit` on an existing patch copy of a remote profile opens
  on the remote's keys again — listed as inherited, the copy's overrides
  marked — instead of starting blank, and `edit`, `import` and `add` keep
  naming the remote they patch after the first save.
- **Fixed:** the `Extends` pickers in `add` and `edit` list the config's other
  profiles again, so a parent can be chosen instead of only skipped; a parent
  the picker cannot offer stays as a dimmed external row behind them.

## v0.15.0 - 2026-11-28

- **New:** `enver edit llm/ollama` (and `enver add llm/ollama`) on a name only
  a remote provides opens on that remote's keys instead of refusing or starting
  blank: the remote content is shown as the patch backdrop, your entries
  override it per key, and the save writes a minimal patch copy of your entries
  alone. The closing report names the patched remote. Completion offers those
  names to `edit` and `add`; `remove`, `rename`, `duplicate`, `default`,
  `encrypt` and `decrypt` still refuse them. The
  publish mark gates nothing at write time — a `publish: true` file accepts the
  write — and `enver validate` reports the non-bare profile name a publish-marked
  file is left with.

## v0.14.0 - 2026-11-28

- **Breaking:** a key's name no longer makes it a secret. `enver encrypt`
  seals `~`-marked values and values with credentials in a URL; other
  plaintext stays plaintext. `show` masks marked values, values with URL
  credentials, and any value stored as ciphertext. Values sealed by an
  earlier version under an unmarked key stay sealed and masked, but
  `decrypt` returns them unmarked — add `~` before re-encrypting.
- **New:** `enver --file <path>` (short `-f`) works on one config file as the
  whole config. Reads, writes and completion come from that file alone, and
  the content pulled for it is stored in `.enver/<file>/` beside it, laid out
  like the shared store. `--config`, `--no-local`, `-g`/`--global` and
  `pull --local` are errors together with `--file`.
- **Breaking:** `keygen` loses the `-f` shorthand, which `--file` takes;
  `--force` stays.
- **New:** `enver validate [--strict] <file>...` checks named files offline.
  A file says what it is: `publish: true` means it is checked by the rules a
  consumer's pull applies; a file with an enver section and no mark is checked
  as a local config, where a profile may be named `llm/ollama`; a file with
  neither is skipped as not an enver config. `--strict` fails on warnings.
  The lefthook recipe in `docs/config.md` excludes the project's own
  `.enver.yaml` — a layer, judged by the merged mode, not by its file.
- **New:** Windows installs get PowerShell completions wired by
  `install.ps1` (dot-sourced from the profile; `ENVER_NO_COMPLETION=1`
  opts out), and `install.ps1 -Uninstall` removes the binary, the
  completion wiring and the PATH entry. `brew uninstall --zap` now removes
  `~/.config/enver`.

## v0.13.0 - 2026-11-25

- **New:** read commands compose profiles at launch. `enver x base slotA --
  claude` (and the same profile list in `show`, `export`, `dotenv`) resolves
  each member with its own `extends` chain and folds the members left to
  right — an anonymous `extends`: later members win shared keys, sibling
  unsets never hide sibling values (only a member's own chain fences), and
  the config `default` applies only when the list is empty. The composed
  label `base+slotA` names the run in the tab title, JSON `profile` field
  and dotenv header; completion offers profiles at every position before
  `--` — already-typed members excluded — and falls back to the child
  command's file completion after `--`.

## v0.12.0 - 2026-11-24

- **New:** a fetched remote config can declare its own `remotes:` records, and
  one pull brings the whole tree: the provider config and the base it extends
  are fetched, gated and stored together, nested under the record's path
  (`remotes/ollama.yaml` beside a directory `ollama/` holding
  `ollama/claude.yaml`, each record with its own sidecar, commit and pull
  time). Scoping is lexical — a file resolves only its own profiles and the
  records its own `remotes:` block declares — and prefixes compose at
  boundaries without leaking inward, so pulling a provider under another name
  (`enver pull <source> --as my-ollama`) moves the whole subtree wholesale and
  rewrites nothing inside the files. `no_prefix` on a record drops just that
  boundary's segment. A re-pull syncs the subtree to the parent's current
  declaration: newly declared children are fetched, dropped children's stored
  files are deleted as reproducible cache and listed in the output, a child
  whose declaration changed URL or ref is fetched fresh, and an unchanged
  child is kept untouched. `pull --list` renders the tree with nested rows indented
  under their parent, and loading never touches the network: a declared child
  with no stored content contributes no profiles and advises the re-pull. A
  declaration tree that loops back to a source is refused at pull naming the
  chain, and a tree deeper than 16 records is refused loudly rather than
  truncated.
- **Breaking:** the passthrough form of remote `extends` is gone. A remote
  file whose `extends` named a target it did not define used to resolve that
  target against the pulling user's namespace — how a remote extended a
  profile you provide, and how cross-remote extends composed. An
  out-of-namespace target in any remote file, top-level or nested, now refuses
  at pull and errors at load; `enver validate` reports every dangling
  `extends` as an error, with no more authorship grading, and `list --format
  json` carries no `skipped` array. A remote that needs a base now declares it
  in its own `remotes:` and the pull fetches it; user-side composition is
  unchanged — a local profile extends `record/profile` as before, and a local
  profile with the same name as a projected one patches it per key, local keys
  winning while the remote's other keys survive.

## v0.11.0 - 2026-11-17

- **New:** `gist:owner/id[/file][@revision]` remote sources — one file in a
  GitHub Gist, `enver.yaml` by default, pinned by the full 40-character
  revision sha (a gist has no branches, tags or HEAD, so an abbreviated or
  uppercase sha is refused at parse time). An unpinned gist pull resolves the
  revision the gist serves through the gist API before fetching, so the
  sidecar records the revision the stored content came from; a down or
  rate-limited API costs that record, not the pull. An `https://` URL to a
  gist raw file keeps working as an ordinary https source, without revision
  tracking.

## v0.10.0 - 2026-11-16

- **New:** a leading `~` on an env key marks the variable a secret candidate —
  `~PROJECT_PATH: /home/anna/enver` is encrypted by `enver encrypt` and masked
  by `enver show` even though its name matches no secret heuristic. The mark is
  file and display syntax only: `x`, `export`, `dotenv` and `show --format
  json` keep the bare name, the mark survives `encrypt` and `decrypt` so the
  variable stays a candidate, and a closer unmarked definition (a local
  `.enver.yaml` overriding a shared global entry) makes it plaintext for that
  resolution only. Marking never encrypts on its own: a marked value still in
  plaintext is masked and annotated `~ marked, not encrypted`, and `enver
  validate` warns `plaintext-secret`. `add` and `edit` accept `~` in the
  variable-name field, and `edit` gains a **Secrets…** menu that stages marks
  for own and inherited variables, with an **Encrypt now** step that runs after
  the commit.
- `enver edit` decrypts encrypted values when a key resolves and re-encrypts
  them on save under the file's own KDF era, so editing a sealed value no
  longer needs `enver decrypt` first and its plaintext can no longer land in
  the file. Without a key the ciphertext is left untouched and its card stays
  shut; under `ENVER_KEY`, which carries no salt, a profile holding encrypted
  values cannot be saved at all, and Encrypt now saves the marks without
  encrypting and says so.
- Writers no longer drop a mark they were not told about: `import`, `add` and
  `duplicate` keep an existing `~KEY` entry's mark, including a mark only an
  ancestor profile carries, and `edit` seeds the inherited mark into any
  override it materializes. Previously an upsert appended `K` beside `~K` —
  which the loader rejects — or silently declassified the key for the next
  `encrypt`.
- `enver show` in text mode degrades when no key source resolves: an unreadable
  value prints `KEY=(cannot decrypt: no key — run enver keygen)` and the
  command exits 0, while `--format json`, `export`, `dotenv` and `x` still fail
  and name the keys that blocked them. `add` refuses to overwrite an encrypted
  value without a key, and a mutating command now fails on a corrupt other
  layer instead of writing the key unmarked.
- **New:** remote configs — a config layer can declare `remotes:` records that
  fetch a config file from `github:owner/repo[/path][@ref]` or a plain `https`
  URL and fold it into the merged view as the lowest-priority layer, so
  personal or team configs live in a repository and follow you across machines.
  `enver pull` registers, fetches and pins a record, `enver pull <name>`
  re-fetches, `enver pull --rm <name>` removes it, and `enver pull --list`
  shows each record with its URL, ref and last-pulled commit and time. Remote
  profiles surface as `<record>/<profile>` with their same-file `extends`
  rewritten, so they never shadow a user profile; `no_prefix: true` inlines
  them bare with load-time collision warnings.
- Pulling gates content before it lands (YAML sanity, env names, extends
  cycles, KDF parameter caps, foreign ciphertext) and refuses cross-host
  redirects, protocol downgrades and bodies over 8 MiB. Unpinned GitHub
  content is pinned by commit sha, and a re-fetch whose stored content came
  from another source warns and asks before replacing it while your patch
  profiles exist for the prefix. A value the local key cannot read degrades
  per key in `show` (with an `undecryptable` report in JSON), while `x`,
  `export` and `dotenv` refuse and name the keys; your own wrong-key values
  still fail everywhere.
- `enver add <record>/<profile>` bootstraps a patch profile that composes over
  a remote without shadowing it, and writers fold marks over the full
  under-stack, so a remote's `~KEY` reaches a patch of it. `validate` grades a
  remote's dangling `extends` as a warning naming the record while your own
  stay errors, a reference into a declared-but-unpulled remote suggests the
  pull, and `list --format json` reports skipped remote-dangling profiles in a
  `skipped` array.

## v0.9.5 - 2026-11-09

- The Homebrew cask is published from the shared `neiromaster/homebrew-tap`
  repository now instead of the enver-only tap, so the install snippet is
  `brew tap neiromaster/tap` followed by `brew trust neiromaster/tap` and
  `brew install enver`. The old `neiromaster/enver` name still redirects to the
  moved repository.
- Infra: the npm publish is retried across transient CDN errors when it fetches
  the release assets, and it runs as its own release job that can be dispatched
  for an already-published tag — re-running a failed tag build used to redo
  goreleaser, which fails on the assets it already uploaded.

## v0.9.4 - 2026-11-08

- The Homebrew cask is now generated with Homebrew's current
  `postflight_steps` stanza. The deprecated `postflight` one it replaced made
  every `brew` command print a deprecation warning for anyone with the tap
  installed. Clearing the macOS quarantine attribute is also guarded to macOS
  now — the cask serves Linux too, where `/usr/bin/xattr` does not exist.

## v0.9.3 - 2026-11-08

- **Security:** `ENVER_KEY` no longer reaches the child environment. `enver x`
  used to copy `os.Environ()` wholesale, so anything it ran — the documented
  CI pattern hands the key over as an env var — could read the master key and
  decrypt every profile. Nested enver workflows (make → `enver show`) that
  need it back can set `ENVER_FORWARD_KEY=1` to re-export the resolved key to
  the child; a set key that is dropped says so on stderr.
- **Security:** decrypt persists the plaintext config `0600` instead of the
  umask default, the key cache is re-tightened to `0600` when overwriting an
  existing looser file, and a relative `XDG_CONFIG_HOME` is ignored per the
  XDG spec instead of silently writing the key into the cwd.
- `enver x` resolves the child command against the merged environment's
  `PATH`, so a profile that sets `PATH:` works with a bare command name
  instead of exiting 127; lookup failures other than not-found surface
  verbatim, and in the wait path (coverage builds, Windows) a child killed by
  a signal exits `128+signal` instead of 255.
- `enver x prod ls` without `--` now echoes the interpreted split — the token
  taken as the profile and the text dropped — instead of only demanding a
  command after `--`.
- Nested references inside braced operands expand correctly
  (`${A:-${B}}`): the closer is matched by brace depth, so a set default no
  longer leaves a stray `}` in the value and an unset one no longer ships the
  inner reference literally.
- Password prompts: `Ctrl-C` cancels cleanly into the normal prompt loop (the
  terminal is no longer left with echo off), and line-discipline control
  bytes (`^W`, `^R`, `^V`, `^S`, `^Q`, `^O`) are consumed faithfully instead
  of being appended to the passphrase.
- Prompts render on stderr, matching `Password:` — `enver rename p > log`
  captures neither TUI frames nor raw-mode escape sequences, only the
  command's own output.
- `enver edit` survives its error paths: a commit-time validation failure
  (an extends cycle) keeps the session open with the message instead of
  exiting and losing unsaved edits — cycles are also bounced at pick time
  like in `add` — a real menu failure exits non-zero instead of silently
  succeeding, and `*` under an active filter clears only the visible ranks
  instead of the whole `extends` chain.
- `enver rename` and `duplicate` re-prompt on an invalid prompted name like
  `add` does, instead of hard-erroring the whole command.
- "No default profile set" guards now carry the next-step hint every sibling
  guard has (`enver default <profile>`).
- **New:** `enver import --extends` completes profile parents for the
  trailing comma-segment, skipping parents already picked; `--format` on
  `show`, `list`, and `export` completes its enum without falling through to
  filename completion.
- YAML configs whose env keys spell booleans (`TRUE:`, `False:`, `on:` …)
  load through the struct path but were invisible to the node-tree writers —
  an upsert appended a duplicate mapping key that bricked every subsequent
  read, and delete silently no-oped. Writers now match any scalar key tag.
- `enver update` refuses to run from a from-source build (version `v0.0.0`)
  instead of always reporting an update and replacing the local binary with
  the latest release.
- `scripts/install.sh` extracts into a work dir and swaps the binary in by
  rename, so an interrupted install can no longer leave a truncated `enver`
  clobbering a working one, and reinstalling over a running binary avoids
  ETXTBSY.
- Infra: the CI test matrix runs on macOS too; publishing a release requires
  a green test run; `go mod tidy` is verified to leave no diff in both
  modules; every GitHub Actions ref is pinned to a commit SHA; runs group by
  ref with cancel-in-progress on CI; the generated shell completions are
  committed with a drift check; `docs/contributing.md` matches the CI gates
  (`make cover-gate`, `make shim`).

## v0.9.2 - 2026-09-09

- **New:** `add` and `enver edit` compose multi-parent `extends`
  interactively. The picker preserves selection order — parents are ranked as
  picked (`1`, `2`, …), `<`/`>` or `←`/`→` move the cursor row within the
  order, and confirming reports the chain in inheritance order. Previously
  both commands handled a single parent; multi-parent chains required YAML or
  `enver import`. In `edit`, confirming with nothing selected clears
  `extends`; the unused `ui.SelectDefault` helper was removed. Chain values
  the picker cannot offer — a parent in the other layer or a deleted one —
  appear as dimmed `(external)` rows instead of being dropped on confirm;
  `add` rejects a pick that would form an `extends` cycle, and its inherited
  summary keeps the healthy parents' keys when one ancestor is unresolvable.
- **Breaking:** encrypted values now use `enc:v3:argon2id:<t>:<m>:<p>:...` with
  KDF parameters embedded in each value. Only `enc:v3:` is readable; values
  with other `enc:` prefixes fail loudly, as do configs mixing values from
  different keys or KDF-parameter eras (decrypt and re-encrypt to unify).
  Decrypt existing `enc:v2:` values with the previous enver version before
  upgrading, then re-run `enver encrypt`. The key file is compatible as-is.
- **New:** profiles can list env keys enver must not set in the resolved
  environment (`unset: TOKEN` or a list). Unset keys drop out of `show`,
  `export`, `dotenv`, and what `enver x` overlays on your shell; values your
  shell already exports pass through untouched and stay visible to `$VAR`
  interpolation. Unsets apply where they are written: a later layer's
  definition beats an earlier layer's unset, a chain profile's unset still
  strips its ancestors' value under any local file, and the closest mention
  of a key wins. Names must be valid identifiers; matching is
  case-insensitive on Windows.
- **New:** provenance for resolved values. `enver show` annotates each key
  with `# from <profile> (<layer>)`; `--format json` reports a per-key
  `sources` map.
- `enver validate` flags a profile that both defines and unsets the same key
  in one layer (`contradictory-unset`, warning); a cross-layer pair resolves
  by ordering instead and draws no warning.
- `enver edit` manages unsets interactively: a **Manage unsets…** action opens
  a picker of candidate keys with the declared fences pre-checked (`space`,
  `-`, or `x` toggles). Fence state renders live in the menu as a faded row:
  fenced own vars and inherited keys alike stay listed, visibly dimmed
  instead of carrying a marker, so suppression is visible where it happens
  while resolution (`show`, `x`, export) still omits them. Every route into a
  same-layer define+unset pair confirms first like the `validate` warning
  suggests: picking such a key asks — declining drops just the disputed
  fences, not the rest of the pass — adding or renaming onto an
  already-fenced key asks (declining lifts the fence), and confirming a full
  wipe asks before it lands. Leaving the picker mid-edit offers to resume the
  pending toggles rather than discarding them silently; the delete picker
  marks keys whose fence would outlive the deletion; the Done row's
  unsaved-changes flag compares unset edits order-insensitively; duplicate
  entries in hand-written `unset:` lists collapse at load. `edit` previously
  round-tripped the unset list untouched.
- Env key names are validated everywhere they enter a config — YAML load,
  every write boundary, dotenv parsing, TUI input — rejecting anything outside
  `[A-Za-z_][A-Za-z0-9_]*`: names ride unquoted inside eval'd export lines.
- `enver import` marks keys fenced by the target profile's unset list as `!`
  and asks before removing fenced keys or clearing unset entries; decline
  aborts, `--force` skips the prompt, and a non-interactive pipe without
  `--force` errors instead of answering silently.
- Windows fixes: overlaying, deleting, and unsetting env names match all case
  spellings of a variable, so a stale case-variant can no longer survive an
  override or fence; extends composition stays byte-exact so `[prod]` and
  `[Prod]` remain distinct profiles everywhere.
- Crypto hardening: `keygen` verifies a typed passphrase against existing
  encrypted values before writing anything — a typo errors out instead of
  stranding them; decrypt pre-checks the key and encrypt/decrypt errors name
  the remedy; `encrypt` refuses to write values under a salt different from
  encrypted values already present in the profiles it touches, and new values
  join the KDF-parameter era of same-salt values anywhere in the file, so a
  per-profile encrypt cannot split it into two eras under one passphrase.
