# `.env` import and export

`enver dotenv` writes a profile as a standard `.env` file — values decrypted
and unmasked, per-key comments preserved — and `enver import` reads one back
into a profile. They round-trip: hand a profile to any tool that expects
`.env`, then bring the result back.

Keys the chain deliberately excludes render as commented-out assignments,
interleaved in the same sort as the live keys, each naming the profile that
unset it:

```dotenv
API_URL=https://api.example.com
# DEBUG=  # unset by "prod"
PORT=8080
```

Consumers ignore the comments; curators see the variable is absent on
purpose. `enver import` recognizes these rows and drops them: the
[fence](./glossary.md#fence-unset) is renderer metadata, re-derived from the
target profile's own chain at the next export, so export → import round-trips
without growing the file or planting tombstones on profiles that never unset
anything. The same tombstones appear in `show` (`# DEBUG — unset by "prod"`,
and an `unsets` map in `--format json`).

```sh
enver dotenv prod -o prod.env          # export profile prod to prod.env
enver import prod.env staging          # import into a new profile (merged)
enver import prod.env prod --replace   # reset prod to exactly prod.env (confirms)
```

The exported file is data. Values carrying `$` are double-quoted with
`$VAR`/`${VAR}` references left raw, so a consumer that expands them — or a
shell loading the file with `set -a; . prod.env` — resolves them at load time.
Only the reference forms enver itself expands stay raw (`$VAR`, `${VAR}`,
`${VAR:-default}` and the other `-`, `:+`, `+` operators); every other `$`,
and every backtick, is escaped, so sourcing the file never runs a command.

Imported values are stored **raw** — `$VAR` references stay as templates, not
expanded — so layered profiles survive the round-trip. `import` **merges** by
default (imported keys override existing same-named keys); `--replace` wipes
the profile's own env and `unset` list first, confirming before it removes
keys or clears unset entries (decline to abort; `--force` skips the prompt;
non-interactive pipes without `--force` error out).
`--extends <profile>` sets or overrides `extends` (otherwise it is preserved,
including across `--replace`); an empty import without `--extends` is refused.
An import that would add a key the profile does not hold is refused while
the profile's `extends` chain cannot be walked — a dangling `extends` or a
cycle: nothing can then say whether the key comes from a parent, where it may
be stored encrypted.
The summary prints a diff of what changed: `+` added, `~` overridden,
`-` removed (values shown in full — the data came from your own .env file).
When merging, `import` removes and reports any matching `unset` in the target
profile copy, including `~A` when importing `A`. A `!` marks a key that was
written but is still hidden by an `unset` in a higher layer.
If removing an `unset` would affect a YAML anchor used by an alias, `import`
refuses the merge without writing. Separate the aliases first, then retry.
Lines the parser cannot read — an invalid key name or a line without `=` —
are skipped and listed in the summary, so a half-landed import is never silent.

`--force` scopes differently per command: `enver dotenv --force` overwrites
the `-o` output file without prompting, while `enver import --force` only
skips the `--replace` removal confirm.

> `dotenv -o` and `import` move decrypted secrets through a plaintext `.env`
> file. Mind where it lands. An import stores every value as plaintext: mark
> the keys to protect with `~` (`enver edit <name>`, Secrets menu, or `~KEY`
> in the config file), or seal the whole profile with
> `enver encrypt <name> --all`.
