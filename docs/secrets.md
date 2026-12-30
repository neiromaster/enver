# Secrets at rest

Secrets in the config can be encrypted so the config is safe to commit to a
dotfiles repo. Only individual secret values are encrypted — keys, structure
and non-secret values (base URLs, model names) stay plaintext. "Secret" means
what you mark with a leading `~` on the key, or a value that embeds
credentials in a URL (see [Marking arbitrary values](#marking-arbitrary-values)).

```sh
enver keygen                    # choose a passphrase or a random key (asks on a terminal)
enver keygen --random           # non-interactive: random key, stored in keychain or key file (for CI)
enver key status                # where the key comes from, and whether it can encrypt
enver key move --to keychain    # move the key into the system keychain (or --to file back)
enver encrypt                   # encrypt ~marked values and URL credentials
enver encrypt glm --all         # encrypt every value in the "glm" profile
enver decrypt                   # restore plaintext (the ~ marks stay)
```

To copy a key to another machine, see
[Transfer a key to another machine](#transfer-a-key-to-another-machine).

## Key generation

On a terminal, `enver keygen` first asks how the key should be protected:

```text
How should the key be protected?
  1. Passphrase — recover it on any machine
  2. Random    — stronger, but you must keep the key yourself
Choose [1]:
```

Enter takes the first choice, a passphrase; `2` takes a random key of 32 random
bytes. `--random` skips the question and takes the random choice directly.

A passphrase is typed twice and checked for obvious weakness; the first rule
that fires refuses it:

```text
enver: passphrase is in the list of common passphrases
  hint: choose a longer or less common passphrase, or pass --weak to accept it
```

The rules, in order: shorter than 12 characters
(`passphrase must be at least 12 characters`); in the built-in list of common
passphrases, case-insensitive (`passphrase is in the list of common passphrases`);
mostly a keyboard sequence, a run along one row or the alphabet covering at
least half the phrase (`passphrase is mostly a keyboard sequence`); one short
fragment repeated to make the whole phrase
(`passphrase repeats a short fragment`); or a phrase of at most 16 characters
that uses only digits, only lowercase letters, or only uppercase letters
(`passphrase uses only digits`, `passphrase uses only lowercase letters`,
`passphrase uses only uppercase letters`). A refused passphrase is a usage
mistake, exit code 2. The check catches obviously weak phrases and is not a
dictionary estimator; the argon2id derivation (`enc:v4`) stays the second line
of defence. `--weak` accepts a weak passphrase after a warning on stderr:

```text
warning: weak passphrase (in the list of common passphrases); anyone who gets the config can guess the key
```

The same passphrase always derives the same key (argon2id; the salt comes from
your encrypted values), so the key can be regenerated from memory on any
machine. When the configs already hold encrypted values, the passphrase is
verified against them — a typo errors out instead of silently deriving a key
that cannot read them. A passphrase that *does* decrypt them is never treated
as stranding, so `enver keygen --force` with the original passphrase is the
recovery path for a lost or rotated key. After a passphrase key is stored on a
terminal, keygen still prints the Recovery line, telling you to run
`enver x <profile> -- <command>` on a new machine and enter your passphrase
when prompted.

When creating a key without `--force`, `enver keygen` uses the system keychain
if the keychain is reachable and has no key. If the keychain is unavailable,
it uses `~/.config/enver/key` (JSON, mode `0600`). On Linux that includes a
working D-Bus session with no Secret Service. If the keychain denies access,
or a write to the selected keychain fails, keygen exits with code 4 instead
of writing a key file. The same rules apply at a terminal and outside it.
`--key <path>` names the key file to use even when the keychain is available.
The one-line summary says where the key went:
`✓ key stored in the keychain` or `✓ key stored at <path> (mode 0600)`. After
a random key stored in the file it adds
`Keep this file private. Commit encrypted configs, never the key.` A key that
already exists is refused unless `--force` is given:
`key already exists in the keychain (use --force to overwrite)` or
`key already exists at <path> (use --force to overwrite)`.

`enver keygen --random` writes a random key instead — non-derivable, for CI and
other non-interactive setups. Outside a terminal `enver keygen` without
`--random` is refused with exit code 2:
`enver: keygen is interactive; use --random`. There is no non-interactive way
to give a passphrase, since a passphrase in a pipe would stay in shell
history: scripts use `enver keygen --random` or `ENVER_KEY`.

`enver keygen --force` refuses to overwrite silently: when the configs contain
encrypted values and the new key differs from the current one, the interactive
path asks for confirmation and `--random` prints a warning, since an
overwritten key makes the existing ciphertext unreadable:

```text
warning: overwriting the key makes existing encrypted values unreadable
  hint: run enver decrypt with the old key first to migrate
```

Run `enver decrypt` with the old key first if you need to migrate them.

When the editor's offer to create a missing key on the spot runs keygen, it
asks the same protection question and prints the same summary line.

## The keychain and the `enver key` commands

The system keychain (macOS Keychain, Windows Credential Manager, or Secret
Service on Linux) can hold the key instead of `~/.config/enver/key`. It stores
one record — the key and its salt together, in the same JSON the key file uses.
A run reads the key from the first source that has one, in this order: the
`--key <path>` flag, the `ENVER_KEY` variable, the keychain, the key file, then
a passphrase typed on a terminal. A source that answers wins and the ones after
it are not read.

`enver key status` prints one line: where the key comes from and whether it can
encrypt. `ENVER_KEY` carries no salt, so it shows `decrypt only`:

```console
$ enver key status
key: available (keychain), can encrypt
$ ENVER_KEY=AAECAw… enver key status
key: available (env), decrypt only
$ enver key status --key ~/backup/key
key: available (flag), can encrypt
$ enver key status          # no key anywhere
key: none (run enver keygen)
```

To move the key between stores on this machine:

```sh
enver key move --to keychain   # write to the keychain, read it back, then delete the key file
enver key move --to file       # verify the key file before deleting the keychain record
```

`enver key move` looks up the key in the same order as a run. Before removing
the source, it reads the destination back and verifies that the key and salt
match. To replace a different key at the destination, pass `--force`. If the
destination cannot be read, for example because the keychain is unavailable or
access is denied, the move exits with code 4 and leaves both stores unchanged,
even with `--force`. If verification fails after a write, the source is kept.

If the key-file path itself is a symbolic link to a missing target,
`enver key move --to file` refuses to create that target, even with `--force`.
Check where the link points before retrying. Use a safe key-file path instead,
or, if the original path is safe, remove only the dangling link and retry
so enver can create the key file at that path.

On macOS and Linux, `enver key move --to file` checks that the file grants no
group or other permissions before removing the keychain record. If a matching
key file has broader permissions, the command sets its mode to `0600` in
place, even when that file is already the source. If the key path is a symbolic
link, the permission change applies to the file the command read through the
link. On Windows, the command verifies the key and salt but does not check
Windows access permissions or report a POSIX mode.

### Transfer a key to another machine

`enver key export` writes the master key and its salt as unencrypted JSON to
stdout. If stdout is a terminal, enver writes `warning: this prints the master
key; redirect it to a file or a pipe` to stderr first, but the key still ends
up in the terminal's scrollback. On macOS or Linux, run this in Bash with your
home directory outside the project:

```bash
(
  case ${HOME-} in
    /*) ;;
    *) printf '%s\n' 'HOME must be an absolute path' >&2; exit 1 ;;
  esac
  umask 077 || exit
  set -C || exit
  dir=$(mktemp -d "$HOME/enver-key.XXXXXXXX") || exit
  enver key export > "$dir/key.json" || exit
  printf '%s\n' "$dir/key.json"
)
```

On success, this prints only the absolute path to the export. The directory
has mode `0700`, the file has mode `0600`, and the redirect refuses to overwrite
an existing regular file. On Windows, use a new file in a private directory
outside the project whose Windows access control list (ACL) gives access only
to the intended account; the Unix modes do not apply.

Transfer the file over an encrypted channel into a private directory on the
other machine. Import it with `enver key import < "/path/to/private/key.json"`
(in Bash, substituting the destination path). After verifying that the new
machine can read your encrypted config, delete the temporary copies on both
machines. Remove any empty directories you created for the transfer, and never
commit the export.

`enver key import` refuses when a key already exists, unless `--force` is given;
on a machine whose keychain is available and holds a key it replaces that
record, otherwise it writes the key file.

**Availability.** Whether the keychain is used is decided by trying it, not by
the OS name: on Linux it needs a D-Bus session bus (a headless server, a
container or CI has none), and that counts as no keychain — the chain moves on
to the key file. On macOS and Windows the keychain is always present; the first
access from a new binary lets the OS ask `enver wants to use your confidential
information` — that prompt is the system's, and allowing it lets the key be
read. A keychain that is present but refuses access is a key problem (exit code
4), and the key file is not tried after it: a refused read is not "no key", and
falling back would offer a passphrase for a key that exists.

**Passphrase recovery** asks whether to keep the key it derived:
`Keep the key so you are not asked again? [Y/n]`, yes by default. Yes stores it
in the keychain when it is available, else in `~/.config/enver/key`, and says
where; no keeps it in memory for that run only and writes nothing.

## Marking arbitrary values

Encryption and masking select by the `~` mark and by values that embed URL
credentials; a key's name plays no part. A leading `~` on an env key marks any
variable a secret candidate — a path carrying a username, a login, an
internal hostname:

```yaml
profiles:
  work:
    env:
      ~PROJECT_PATH: /home/anna/enver
      API_BASE: https://api.example.com
```

`~` is file syntax, not part of the name: this entry defines the runtime
variable `PROJECT_PATH`, and `x`, `export`, `dotenv` and `show` only ever spell
the bare name. Exactly one `~` is allowed, the rest of the key must be a valid
variable name (a bare `~` is rejected), and one profile cannot spell the same
variable both ways — `~K` beside `K` is an error. On an `unset:` entry the mark
is accepted and ignored: a fence has nothing to encrypt.

A marked value stays plaintext in the file until you run that encrypt step
yourself; `show` masks it whatever its name, and flags the plaintext state, so
the file never looks safer than it is. The step is the warning on stderr: what
is stored in plaintext on the first line, what to run on the second.

```console
$ enver show work
PROJECT_PATH=/hom…(len=16)  # from work (global) ~ marked, not encrypted
warning: 1 marked value is stored in plaintext
  hint: enver encrypt -g
```

One command is printed ready to be copied, with the flags of the run after its
verb, so it writes the file that was shown. When both the global and the local
file hold one, the step is a sentence, and each command of it repeats the flags
of the run too:

```console
warning: 2 marked values are stored in plaintext
  hint: run enver encrypt and enver encrypt -g
```

The hint names only the encrypt command: `show` and `validate` do not ask
whether a key already exists — a missing key is handled by `enver encrypt`
itself.

`enver encrypt` seals a marked key the profile spells out itself under its
marked spelling (`~PROJECT_PATH: enc:v4:…`), under the same key and KDF-era
rules as any other value, and the annotation disappears once the value is
ciphertext. `enver decrypt` restores the plaintext and **keeps the mark**, so a
marked variable stays a candidate and the next `encrypt` picks it up again.
Remove the `~` to drop the key from the candidate set for good — a value that is
already sealed stays sealed and masked until you `decrypt` it, so un-marking is
not un-encrypting. While a marked key is stored in plaintext, `enver validate`
reports a warning (`"PROJECT_PATH" is marked secret but stored in plaintext`),
and the same warning fires for a value that embeds credentials in a URL
(`"DATABASE_URL" embeds URL credentials but is stored in plaintext`); warnings
do not change its exit code (0) unless `--strict` is given, which makes it 3.

An entry that only reaches a profile through an env-level merge key
(`env: {<<: *anchor}`) is outside that scope: `enver encrypt` walks the entries
the profile spells out, so it leaves the merged value plaintext and counts it as
no work, while `enver validate` keeps warning about the marked key. Write such a
value as the profile's own env entry when it has to be encrypted — sealing it
where it stands would rewrite a definition other profiles read through the same
anchor, which is a different decision than encrypting this profile.

### The mark follows the winning entry

A mark belongs to an entry, so the closest definition wins it along with the
value — across the layers and along an `extends` chain alike. The idiom for
a machine-local value that should stay readable is therefore a closer unmarked
definition: the shared global entry keeps the key sealed and masked, while the
local file writes it without `~`.

```yaml
# ./.enver.yaml
profiles:
  work:
    env:
      PROJECT_PATH: /Users/anna/projects/enver
```

`enver show work` prints that path in the clear and stops flagging it, and
`enver encrypt` leaves it alone: the winning entry is not a candidate.

### Marking from the interactive commands

`add` and `edit` accept a leading `~` in the variable-name field, and `edit`
sets marks through its **Secrets…** menu, which covers own and inherited
variables; the `~` key on a variable row toggles the same mark, and on an
inherited row it takes the row over with the inherited value and flips the
mark. Confirming stages the toggles and only **Done** writes them. The
menus spell a marked key as `~KEY`, so the mark is visible where it is set: the
file keeps the spelled key, while the runtime name stays bare in `x`, `export`,
`dotenv` and `show`.

The save that first turns a stored plaintext value into a marked one asks one
question right after the file is written:

```text
1 marked value is stored in plaintext. Encrypt it now?
```

with a key at hand that can seal, or

```text
1 marked value is stored in plaintext. Create an encryption key and encrypt it now?
```

when no key exists yet (`N marked values are stored in plaintext` for a plural
count). Answering yes creates the key if needed — the same protection question
and summary line as `enver keygen` — and seals the marked values; declining
leaves the marks and the note. The question is asked only when the save marks a
value that was not already marked plaintext before the session, so a mark whose
offer was declined is not asked about again. Under `ENVER_KEY` the key cannot
seal, and no offer is made.

The menu's **Encrypt now** runs the encrypt step after the same commit, without
a second question; when no key exists at all, a terminal is offered to create
one on the spot (`No encryption key found. Create one now?`), the keygen runs
with the same protection question and summary line as the command, and the
encrypt step then continues, while declining, or a run without a terminal,
leaves the marks and the note.

`enver edit` decrypts encrypted values when a key resolves and re-encrypts them
on save, so changing a sealed value no longer needs an `enver decrypt` round
trip first. Without a key the ciphertext stays as it is and its card refuses to
open (`cannot decrypt: no key`); `add` likewise refuses to overwrite an
encrypted value it cannot reproduce. A marked value that is still plaintext
stays editable either way. Under `ENVER_KEY` the key carries no salt, so it
decrypts but cannot seal: `enver encrypt` refuses on that ground, Encrypt now
saves the marks without encrypting and says so, and a profile holding encrypted
values cannot be saved from `edit` at all until a salted key (the keychain
record, the key file, or `--key`) is available.

### Without a key

When no key source resolves, every command that needs the key refuses with the
code of a key problem and nothing on stdout: `show` in text and as JSON,
`export`, `dotenv`, `x` and `decrypt`. The refusal names the keys that stayed
unread and carries the next step on its own line:

```
enver: no key found (encrypted: API_KEY, DB_PASS)
  hint: enver keygen, or pass --key <file>, or set ENVER_KEY
```

`enver encrypt` is the exception on a terminal: instead of refusing it asks
`No encryption key found. Create one now?`, and on a yes creates the key with
the same protection question as `enver keygen` and then encrypts; declining
prints `aborted` and changes nothing. Without a terminal it refuses like any
other command. The interactive `add` and `edit` still open: a value they
cannot read keeps its ciphertext and stays closed until a key is at hand.

A key that is present but **wrong** is judged by who wrote the value it cannot
read. A value from your **own** layers is a key mismatch about your own file —
a misconfiguration that fails everywhere, early and loud. A value a **remote**
supplied is most likely its author's ciphertext, which your key was never meant
to open; it degrades per key instead.

### Ciphertext someone else wrote

Publishing encrypted values in a remote config is a distribution feature, not an
error: the author's own machines read them with the author's key, and everyone
else patches the keys they cannot read. Pull says so, listing the encrypted keys
it landed.

On a key whose winning value a remote supplied:

- `show` reports it per key — `(cannot decrypt: wrong key (remote))` in text,
  plus an `undecryptable` map in `--format json`, whose entries are left out of
  `env`. (`list` never decrypts — a listing is read-only — so it says nothing
  about ciphertext one way or the other.)
- `x`, `export` and `dotenv` **refuse**, naming the keys and the patch path. A
  child process or an exported file missing a secret silently is worse than a
  loud refusal.

Patch those keys with **plaintext** values in your own layer while any foreign
ciphertext remains:

```yaml
# ./.enver.yaml — a plaintext patch of a key the author sealed
profiles:
  llm/ollama:
    env:
      ~OLLAMA_API_KEY: sk-live
```

A patch written through `enver add` inherits the mark the remote's entry carries
for that key, so the replacement stays masked and remains an `encrypt`
candidate; spell `~KEY` yourself in a hand-written patch, since the closer
unmarked definition is what the mark follows. Encrypt only after every foreign
value is replaced: your ciphertext beside the author's puts two salts in one
profile, which breaks passphrase recovery (see
[Value format and era rules](#value-format-and-era-rules)). Pull's warning says
the same thing in the same words, so the path is never folklore.

The opposite case is suspicious: remote ciphertext that **your** key opens.
The author seals with their key, so such a value is most likely your own
ciphertext copied out of a config you published, under a key the remote
decides where to send. It still resolves, with a warning:
`remote value decrypts with your key: OTEL_HEADERS; …`.

## Value format and era rules

Encrypted values are
`enc:v4:argon2id:<t>:<m-KiB>:<p>:<base64(salt||nonce||ciphertext)>`
(AES-256-GCM, argon2id). Each value is bound to the name of the key it is
written under, exactly as the file spells it (case kept, without the `~`
mark): ciphertext moved to another key does not decrypt, and enver exits with
code 4 and the hint `encrypted for a different key name`. Renaming a key in
`enver edit` seals the value again under the new name; renaming a profile
changes nothing, since the binding is the key name only. To move a value by
hand, decrypt it first and encrypt it again under the new name.

KDF parameters travel inside every value, so
passphrase recovery survives future parameter upgrades — after such an
upgrade, re-encrypt the whole file (recovery derives the key from the first
value; a file mixing parameter eras only partially decrypts). Values with
other `enc:` prefixes (older formats) are rejected with an error, in every
profile. `enver encrypt` refuses to write values under a key whose salt
differs from the encrypted values already present in the profiles it touches,
and `enver decrypt` pre-checks the key against them; both refuse and name the
same next step — pass the key the values were encrypted with (`--key` or
`ENVER_KEY`), because a new key (`enver keygen --force`) will not open them.
Targeting one profile is not blocked by stranded different-key values
in profiles you are not touching. Scoped encrypt beside stranded values is
allowed by design and leaves the file mixed-salt, which makes keygen refuse
until the stranded values are removed. New values join the KDF-parameter era
of same-salt values anywhere in the file, so a per-profile encrypt cannot
split the file into two eras under one passphrase.

### Values an earlier release encrypted

Releases before `enc:v4` wrote `enc:v3:…` values, bound to no key name. This
version does not read them, and no command rewrites them in place. `show`, `x`,
`export`, `dotenv`, `encrypt` and `decrypt` refuse a profile or file that holds
one:

```console
enver: unsupported encrypted value "enc:v3:"
  hint: this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one
```

A value in a still older format, such as `enc:v2:`, is refused the same way.
The step names no format, because it is the same for every one of them:

```console
enver: unsupported encrypted value "enc:v2:"
  hint: run enver decrypt with a release that reads that format, then enver encrypt with this build
```

So decrypt **before** upgrading, with the release you have now, and encrypt
again after:

```sh
enver decrypt   # with the old release: every config that holds encrypted values
enver encrypt   # with the new release: the same configs
```

Each command takes the config that holds the values: the global config, and
`--local` or `--file <path>` for the others. `enver decrypt` keeps the `~`
marks, so `enver encrypt` seals the same keys again, now bound to their names.
If you upgraded first, install the previous release again, decrypt, then
upgrade. `enver validate` reports each such value as an error, with the two
steps on the same line. When you still
know a secret, you can also type it again in `enver edit <profile>`. A remote
whose content still carries `enc:v3` values is refused at `enver remote add` until
its author does the same.

## Runtime resolution

At runtime `enver x <profile> -- <command>` **transparently decrypts** with no
prompt, so the day-to-day command is unchanged. The key is resolved in this
order: `--key <path>` flag, `ENVER_KEY` env var (base64, for CI — decryption
only, since it carries no salt), the system keychain, the default key file, then
an interactive passphrase prompt that derives and verifies the key and offers to
keep it. Where stdin is not a terminal the prompt is skipped and the command
fails loudly instead of hanging. A profile with no encrypted values runs without
any key.

**The exec path drops `ENVER_KEY` from the child environment** — the child gets
the decrypted values, not the key. When a set key was dropped, `enver x` prints
a one-line stderr note naming the opt-out. Nested enver invocations under the
child (a Makefile calling `enver` inside `enver x -- make`) opt back in with
`ENVER_FORWARD_KEY=1`: the resolved key — whatever source it came from (`--key`,
the env var, the keychain, or the key file) — is re-exported as the child's `ENVER_KEY`,
carrying no salt, so nested runs can decrypt but not encrypt. The flag rides
along with the child, so one opt-in covers the whole process tree. `$VAR`
interpolation never sees `ENVER_*` variables, forwarded or not: a profile
value like `"${ENVER_KEY}"` expands to an empty string, so no layer can copy
the key into another variable.

### The key in CI

A CI job gets the key as `ENVER_KEY`: the `key` field of
`~/.config/enver/key`, already in the base64 the variable takes. Read it once,
on a machine that holds the key file, and store the output as a secret:

```sh
jq -r .key ~/.config/enver/key
```

Then set it at the job level. The steps read the config with `--file` — for a
config repository, the sealed file `enver seal` wrote
([`remotes.md`](./remotes.md#a-self-contained-config-for-ci)):

```yaml
jobs:
  deploy:
    runs-on: ubuntu-latest
    env:
      ENVER_KEY: ${{ secrets.ENVER_KEY }}
    steps:
      - uses: actions/checkout@v4
      - run: enver x --file sealed.yaml team/prod -- ./deploy.sh
```

`ENVER_KEY` decrypts and never encrypts — it carries no salt — so `enver
encrypt` stays a local step: encrypt on a machine that holds the key file and
commit the result. `enver x` drops the key from the child and prints a
one-line note; `ENVER_FORWARD_KEY=1` opts nested enver calls back in. The key
file is still the right choice in one situation: nested enver calls under `x`
that must run with no variable set at all. Forwarding puts `ENVER_KEY` into
every process under the child; a key file at `~/.config/enver/key` is read
directly by the nested calls and keeps key material out of every environment.

GitHub masks only the secrets it holds. A value enver decrypted from the
config is not one of them, and it is set only in the child of `enver x`, so
the mask must be the first thing that command does, before anything prints
the value: `enver x --file sealed.yaml team/prod -- sh -c 'echo
"::add-mask::$ANTHROPIC_API_KEY"'`.

**Recovery on a new machine:** clone the encrypted config, then run
`enver x <profile> -- <command>` (or `enver encrypt` / `enver decrypt`) and
enter the passphrase when prompted — the key is derived from the salt embedded
in your values and verified against them. enver then asks
`Keep the key so you are not asked again? [Y/n]`: yes stores the key (in the
system keychain when it is available, else `~/.config/enver/key`) and prints
one line saying where, no keeps it for that run only. From then on `enver x`
runs without prompting. To move a key you already have instead, follow
[Transfer a key to another machine](#transfer-a-key-to-another-machine).

> Commit the encrypted config; never commit the key file. Encryption protects
> against accidental leaks (git, dotfiles, casual disk access), not against an
> attacker with read access to both the config and the key on the same machine.

## Threat model

- **Secrets at rest** — `enver encrypt` stores values as `enc:v4:` ciphertext
  (AES-256-GCM, argon2id with parameters embedded, bound to the key name). Values with other `enc:`
  prefixes (older formats) are rejected. The key lives in the system keychain
  when it is available, or at `~/.config/enver/key` (mode `0600`) — **never
  commit the key**.
- **Preview masking** — `enver show` and `enver diff` mask values marked
  with `~`, encrypted at rest, or containing credentials in a URL, in text
  and JSON. They also mask values that incorporate a marked or encrypted
  value through substitution, even across a chain of references. Only the
  selected result counts: testing a secret without inserting it does not
  by itself cause masking. For nonempty derived values the mask shows only
  the byte length, even when the destination key is explicitly marked. For
  secrets that aren't derived, the mask also shows the first four bytes
  when the value is at least 12 bytes long. `--no-mask` reveals the resolved
  values; `enver export` and `enver dotenv` are unmasked. Masking changes
  only the preview, not what is marked or encrypted on disk.
- **Scope** — encryption protects against accidental leaks (git, dotfiles,
  casual disk access), not against an attacker with read access to both the
  config and the key on the same machine. For stronger key storage, keep the
  key out of the repo and inject it via `ENVER_KEY` in CI.

To report a vulnerability, open a private security advisory on GitHub.
