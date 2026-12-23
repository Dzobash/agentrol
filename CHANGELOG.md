# Changelog

This file follows [Keep a Changelog](https://keepachangelog.com/). There is no release yet.

## Unreleased

### Added

- Shared agent rules (`AGENTS.md`) and model routing (`.agents/routing.md`), based on
  the rules of the sister projects: coordinator and task leads, even use of all plans,
  a reserve of 15% (5 hours) and 10% (week), and reviews that match the risk.
- A guide for the owner with example prompts (`HOW-TO.md`).
- Ten shared skills in `.agents/skills/`, adapted from tstack: a review council and a
  new opinion council of all makers, and "full send" up to a PR that is ready for
  the owner to merge ([ADR 0005](docs/adr/0005-shared-skills.md)).
- Eighteen more skills: `grill-me`, `prototype`, `wizard`, `how`, `wait-what`, and `retro`, and
  guides for hard bugs, accessibility, homelabs, Podman, Kubernetes, OpenTofu, Ansible, Bash,
  GitHub Actions, backups, incidents, and writing rules for agents. The coordinator may suggest a fitting command in one line
  ([ADR 0006](docs/adr/0006-more-skills-and-guides.md)).
- A table in `.agents/routing.md` that tells the coordinator which guides to give to the builder
  and the reviewer of a task.
- `council` uses models from every available maker, with a score from each and up to five rounds.
  `council-opinion` can discuss hard questions in up to five rounds
  ([ADR 0007](docs/adr/0007-bigger-councils.md)).
- The README explains the skills and thanks the people they were adapted from.
- The quota tool `t3-quota-mcp`, with weekly pace, Muse usage, and limits that are
  remembered when a source stops answering.
- Logo, colours, and brand guide.
- `make check`, and Git hooks that look for private data in every commit and push.
- The private-data check also refuses USB device ids, and port examples that look like one, because
  the checks of the sister projects do.
- A list of [known gaps](docs/known-gaps.md).
- An investigation of a [Kimi subscription](docs/investigations/kimi-subscription.md), with the
  conclusion not to add one now.
