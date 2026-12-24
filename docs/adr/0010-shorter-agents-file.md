# 0010: A shorter AGENTS.md, with details in files opened when needed

Status: Accepted (owner, 2026-12-24)

The owner approved the plan in issue 14. The size limits below were found while it was carried out.

## Context

Every agent gets the whole `AGENTS.md` before it reads its task, also when it needs only a small
part. It had 33,466 bytes, about 8,400 tokens. Two agent tools do not even read all of it, and they
do not warn:

- **Codex** reads the first 32,768 bytes
  ([documentation](https://learn.chatgpt.com/docs/agent-configuration/agents-md)). The last 700 bytes
  were missing in its prompt, including the off-limits folder and the rule that this repository
  stays private.
- **Gemini in Antigravity** cuts each rules file after 24,000 bytes
  ([documentation](https://antigravity.google/docs/rules)). A Gemini agent saw nothing after the
  middle of Section 7: no review format, no publishing rules, and no Section 9.

## Decision

- **`AGENTS.md` keeps what every agent needs:** privacy, everything that needs the owner's OK,
  planning, and reviews.
- **Steps that only some agents need are in files next to it.** A table at the top of `AGENTS.md`
  says when to open them. The files are as binding as `AGENTS.md`.
  - `.agents/routing.md`: also the details of delegation and briefs
  - `.agents/publishing.md`: push, PR, CI, ready, clean-up, and handoffs
  - `.agents/dependencies.md`: the check of libraries and tools, and forge security
- **Section numbers stay,** because skills and `routing.md` refer to them.
- **`make check` refuses an `AGENTS.md` above 24,000 bytes,** the smaller of the two limits.
  `make copy` tells the owner when a project goes over it with its own Section 9, but still copies.

## Other options

- **Only shorten the text:** every rule stays in view, but that alone hardly gets below 24,000 bytes.
- **One file per role:** loads the least, but the same rules would stand in several files and could
  contradict each other. Going back would mean merging them by hand.
- **Raise the limit in Codex:** a setting on every computer, and the documentation of Antigravity names no such
  setting.

## Consequences

- An agent can miss a rule if it does not open the file. The same questions are therefore put to a
  Gemini and a GLM agent before and after the change. A rule that is then missed goes back into
  `AGENTS.md`.
- Each project adds its own Section 9, which counts towards the same limit.
- A new rule in `AGENTS.md` may need an old one to become shorter or move.
- A project whose checks refuse unknown files under `.agents/` must allow the two new ones first.
  `make copy-try` shows this before anything is written.
