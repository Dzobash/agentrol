# 0015: Find leaked keys and personal data before a push

Status: Accepted by the owner on 2026-12-25

## Context

A key that reaches GitHub counts as leaked, because deleting the commit does not
reliably remove it. [ADR 0014](0014-public-ci.md) runs Betterleaks only on GitHub, so it
finds a key after the push. The local check knows only a few kinds of keys. It also
cannot know personal details such as a real name, a private domain, or a device name.

## Decision

**Betterleaks runs before every push.** The `pre-push` hook scans the outgoing commits of
each branch and tag, with the rules and flags of CI. For a new branch or tag this is its
whole history. A finding or an error of the scanner blocks the push.

- `tools/betterleaks.json` holds the version and the checksum. `make check` fails if
  [CI](../../.github/workflows/ci.yml) uses other values.
- If Betterleaks is missing or has another version, the push is blocked. The message names
  the expected version, what was found, and `make install-betterleaks`. This also holds
  for a push that only deletes a branch.
- `make install-betterleaks` downloads the official archive over HTTPS, compares the
  checksum before it opens the archive, takes out only the program, and puts it in
  `~/.local/bin` in one step. Only the owner of the computer runs it.
- The hook never shows the output of the scanner. It prints a command that shows the place
  without the value. Keys are never tested against a provider: in version 2, `-v` means
  "validate", so the hook never uses it. Settings from the environment are removed.

**An optional list of personal patterns** stays on the owner's computer, outside the
repository, in `~/.config/repository-privacy/personal-patterns.txt`. `tools/check.py` uses it
in all three hooks and in `make check`.

- The owner's other projects already use this file, so there is only one list to keep up to
  date. `PROJECT_PRIVACY_FILE`, the variable of those projects, names another file. If it is not
  set, `AGENTROL_PERSONAL_PATTERNS` does so for this project.
- The file is a Betterleaks configuration with `[[rules]]`, as in the other projects. Only the
  `regex` of each rule is used, so a rule with other limits, such as a path, finds more here.
- Plain lines also work: normal text, or a regular expression after `re:`. Both ignore upper
  and lower case. A file with any TOML line is never read as plain lines.
- A match prints only the place and "personal pattern found", never the text, the pattern,
  or its line in the list.
- A missing list gives a warning, because contributors and CI have none.
  `AGENTROL_REQUIRE_PERSONAL_PATTERNS=1` turns the warning into an error. A list that
  cannot be read, is broken TOML, or has an unusable regular expression always blocks.
- Agents never open, read, or recreate the list. The tests use made-up patterns.

The scan on GitHub stays. It covers pull requests from people without our hooks.

### Dependency check on 2026-12-25

[Betterleaks](https://github.com/betterleaks/betterleaks)
[v2.0.3](https://github.com/betterleaks/betterleaks/releases/tag/v2.0.3) of 2026-12-16 is
still the latest release. The release is immutable, and the page shows no notice of
deprecation, archival, or a successor.

- The [published digest](https://github.com/betterleaks/betterleaks/releases/expanded_assets/v2.0.3)
  of the Linux x64 archive is unchanged:
  `08300905d9c526a19712779ba05084a734ed9fdcc633da72a8ec4a708a6ba2ac`.
- The only [advisory of the project](https://github.com/betterleaks/betterleaks/security/advisories),
  [GHSA-93cv-92xc-php5](https://github.com/betterleaks/betterleaks/security/advisories/GHSA-93cv-92xc-php5),
  affects versions before 1.10.0. A web search found no other open report for version 2.
  This does not cover its bundled dependencies.
- According to its [scan guide](https://github.com/betterleaks/betterleaks/blob/v2.0.3/docs/scanning.md)
  and source, version 2 reads Git objects itself and never starts Git, hooks, or
  filters. It loads no settings from the scanned folder, and it accepts linked worktrees.
- Maintainers, security contact, and release signing are described in
  [ADR 0014](0014-public-ci.md#dependency-check-on-2026-12-24).

## Other options

- **Keep the scan only on GitHub.** No setup, but every finding is already a leak that
  needs a new key. Going back means removing the scan from `tools/check.py`.
- **Warn when Betterleaks is missing.** Easier for contributors, but the check could be off
  for months without anyone noticing.
- **Run Betterleaks in a container.** Better isolated, but every push would need a container
  engine and an image that we maintain. The pinned file could move there later.
- **Add more key formats to `tools/check.py`.** No new program, but we would have to maintain
  hundreds of rules ourselves.
- **Keep the personal patterns in the repository, encrypted or as hashes.** Contributors would
  have them too, but short names can be guessed from a hash, and a mistake publishes the list.

- **Give the shared file to Betterleaks as its configuration.** No reader of our own, but
  everyone would need it for every commit too, and file, branch, and author names would still
  need a check of our own.
- **A list only for this project.** Simpler, but the owner would keep the same words twice.

## Consequences

- Everyone who pushes needs Betterleaks, and the installer supports only Linux on x64.
- Update the version and checksum in `tools/betterleaks.json` and `ci.yml` together, after
  the [dependency check](../../.agents/dependencies.md). Then every computer needs the
  installer again.
- Betterleaks always reads the messages of **all** local tags. A key in an old local tag blocks
  every push until that tag is gone. A pushed tag without a local name is refused, because its
  message would not be read. A tag inside a named tag is read
  ([source](https://github.com/betterleaks/betterleaks/blob/v2.0.3/sources/gogit/metadata.go)).
- Betterleaks ends with the same code for a finding and for an unfinished scan, so the message
  names both.
- Its [built-in rules](https://github.com/betterleaks/betterleaks/blob/v2.0.3/config/betterleaks.toml)
  skip content above a size limit and some files, such as images, SVG, `go.mod`, and `go.sum`,
  here as in CI. `tools/check.py` still reads the text files among them.
- Betterleaks reads a regular expression with the rules of Go, and `tools/check.py` with those of
  Python. An expression that Python cannot read, or a letter group such as `[[:alpha:]]` that it
  would misread, blocks with a message. Small differences remain: in Python, `\b` and `\w` also
  know letters with an accent.
- Personal patterns are not searched in the picture data of a PNG, only in its name.
- The hook checks the version that the program reports, not its checksum. The installer
  checks the checksum.
- A pattern that already appears in the published history blocks every new branch, because its
  whole history is checked. Put only words in the list that are not public here yet.
- Git itself prints branch names and file names. The hook cannot hide those lines.
- The hooks can still be skipped on purpose with Git's own options. GitHub's scan is the
  second line, but it does not know the personal patterns.
- Look at this again when Betterleaks changes its exit codes or a sister project wants the
  same check. `make copy` does not share the hooks.
