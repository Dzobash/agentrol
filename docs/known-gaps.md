# Known gaps

Rare problems that the reviews found and that are not fixed yet. **This list must be empty,
or the owner must accept each remaining line, before the repository becomes public.** A new
full review is due then, too: the last one covered `c9f7e52`. The owner decided on 2026-12-22
to upload the fixes made after it to a private repository without another full review.

## Private-data check (`tools/check.py`)

Not found:

- an address with a port up to 255 attached by a dot, unless ` > ` or ` < ` stands next to it
- an address written like a version, with a `v` directly before it
- IPv6 addresses with only two groups outside the assigned prefixes
- home folders in unusual upper or lower case, such as `/HOME/`

False alarms:

- a version with four numbers attached directly to a word, as some Java versions are written
- a version with five numbers whose last number is larger than 255
- PNG files with a colour profile or other extra data (refused on purpose)

The hooks work only after `make setup` in each clone.

## Quota tool (`tools/t3-quota-mcp`)

- Two readings with the same time inside one Codex file: the last line wins.
- A window whose reset has passed counts as full, but can still appear in `stale_data`.
- One T3 Code thread without readable data keeps a known lockout until its planned end,
  even if the lockout was lifted earlier.
- Names of limits from other tools are shown as they are.
- On Windows, replacing an older backup of a broken cache file may fail. Only Linux is tested.

## Shared agent rules (`.agents/routing.md`)

The review of `142ed7f` rated these as unlikely and harmless:

- Early start of a new coordinator: "all directly launched children" can mean those listed in
  the handoff file or all in the project. If a wrong file lists only children of another
  thread that the owner started in the same project, the check does not notice it.
- The same rule does not name the `createdBy` field, which shows who started a thread, and says
  "does not open" where it also means "does not wait for".
- The Grok rule does not say that an agent must ask the owner whether Privacy Mode is on.
