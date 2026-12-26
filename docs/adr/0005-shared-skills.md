# 0005: Shared skills based on tstack

Status: Accepted (owner, 2026-12-23)

Changed in part by [ADR 0016](0016-use-every-plan-evenly.md): "small council" now uses `opus`,
`sol`, and `neon` (`sol@high` is not a premium route), and `sol-loop` allows a small fix on a
high-risk, critical, or security change to skip straight to the fresh full review.

## Context

The owner uses the skills from [tstack](https://github.com/t3dotgg/tstack). They were written
for another way of working: they merge and force-push by themselves, open PRs without a draft,
and choose models without looking at quota or at who wrote the change. That contradicts
`AGENTS.md` and `.agents/routing.md`.

Checked on 2026-12-23: tstack is MIT licensed, not archived, and last changed on 2026-12-14. It
has no releases, so commit `b4260d8` (2026-12-13) is the source. Only text was adapted. Its one
script, `pr-wait`, was left out because T3 Code already watches PRs.

## Decision

- The master copies are in `.agents/skills/`, which Codex and Antigravity read. Claude Code reads
  links in `.claude/skills/`.
- Skills follow `AGENTS.md` and name routes from `.agents/routing.md`. The council seats are
  listed only there.
- **Two councils.** `council` reviews and fixes a change with three premium makers.
  `council-opinion` asks one model of every maker once, and removes answers by evidence, not by
  model size or votes. [ADR 0007](0007-bigger-councils.md) changes the seats and the rounds.
- **The owner always merges.** "Full send" and "full stop" are one skill that ends with a PR that
  is ready. The owner may allow merging later.
- The skills keep their original names, and the owner removes the older personal copies.

## Other options

- **Use tstack unchanged:** no work, but its rules contradict ours.
- **New names with a prefix:** works next to the personal copies, but an agent may pick the wrong
  one. Changing later means renaming folders and links.
- **Only three seats in the opinion council:** uses less quota but gives fewer views. It is
  available as "small council".

## Consequences

- Improvements in tstack must be brought over by hand.
- Until the personal copies are removed, Claude Code may load them. `AGENTS.md` tells agents to
  follow the shared file instead, but nothing enforces that.
- An opinion council starts up to eight agents. Look at this again if it uses too much quota.
