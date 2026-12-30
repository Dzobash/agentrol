# Known gaps

On 2026-12-24 the owner accepted all four missed cases, three false alarms, five quota
tool limitations and the need to run `make setup` in each clone
([ADR 0014](adr/0014-public-ci.md)). These limitations still apply.

Since then, [ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md)
(settled-thread guard), [ADR 0020](adr/0020-tighter-high-risk-definition.md) (tighter
high-risk rules), [ADR 0021](adr/0021-low-session-one-slot-cap.md) (40% 5-hour one-slot
cap), and [ADR 0022](adr/0022-owner-configurable-quota-controls.md) (owner-configurable
quota controls) have been accepted and implemented. They are features, not gaps.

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

Added on 2026-12-26, also a false alarm: the check and the hooks refuse the user name of the
computer wherever it stands as a word, also in the author and committer lines of a commit. Names of
3 characters or fewer and common default system account names (such as `ubuntu`, `admin`, `debian`)
are already excluded, while other names longer than 3 characters (such as `matt` or `claude`) still
trigger it. A contributor with such a user name cannot pass `make check` or push with the hooks on.
CI runs under another name.

The hooks work only after `make setup` in each clone. A push then also needs the pinned
Betterleaks ([CONTRIBUTING.md](../CONTRIBUTING.md)). The limits of that scan and of the personal
patterns are in [ADR 0015](adr/0015-local-leak-scan.md#consequences).

## Quota tool (`tools/t3-quota-mcp`)

- Two readings with the same time inside one Codex file: the last line wins.
- A window whose reset has passed counts as 100% remaining (never blocks), but can still appear in `stale_data`.
- One T3 Code thread without readable data keeps a known lockout until its planned end,
  even if the lockout was lifted earlier.
- Names of limits from other tools are shown as they are.
- On Windows, replacing an older backup of a broken cache file may fail. Only Linux is tested.
- When `t3-quota-mcp` is missing, too old, or fails, the fallback in `.agents/hooks/quota-start.sh`
  refuses only the start types it recognises by name.
