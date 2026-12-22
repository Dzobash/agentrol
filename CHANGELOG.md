# Changelog

This file follows [Keep a Changelog](https://keepachangelog.com/). There is no release yet.

## Unreleased

### Added

- Shared agent rules (`AGENTS.md`) and model routing (`.agents/routing.md`), based on
  the rules of the sister projects: coordinator and task leads, even use of all plans,
  a reserve of 15% (5 hours) and 10% (week), and reviews that match the risk.
- A guide for the owner with example prompts (`HOW-TO.md`).
- The quota tool `t3-quota-mcp`, with weekly pace, Muse usage, and limits that are
  remembered when a source stops answering.
- Logo, colours, and brand guide.
- `make check`, and Git hooks that look for private data in every commit and push.
- A list of [known gaps](docs/known-gaps.md).
