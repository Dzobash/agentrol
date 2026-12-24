# Known gaps

On 2026-12-24 the owner accepted all four missed cases, three false alarms, five quota
tool limitations and the need to run `make setup` in each clone
([ADR 0014](adr/0014-public-ci.md)). These limitations still apply.

**The repository stays private until a new full review after the CI change merges
says `APPROVE`.** The last full review covered `c9f7e52`. On 2026-12-22 the owner
allowed the later fixes to go to a private repository without another full review.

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
