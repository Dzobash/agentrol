# 0018: Who approves the review before going public, and how long a low reading counts

Status: Accepted by the owner on 2026-12-24

Changes the rule about old readings in [ADR 0011](0011-the-program-chooses-the-route.md).

Note (2026-12-29): Mistral co-authored later fixes on this branch, so for the fourth seat only xAI or
DeepSeek remain makers that wrote no part of the project.

Note (2026-12-29, owner decision): While Claude is unavailable due to quota limits, for this
pre-public review the owner accepts `APPROVE` from the two available core seats (Astra and Neon) plus
all four extra seats (DeepSeek, GLM, Mistral 5, and Grok — including two uninvolved makers, DeepSeek
and xAI/Grok), all in fresh sessions on the same final commit, in place of waiting for Claude Opus.

Note (2027-01-02): the repository is public, so the exception for that one review is over. The rule about
readings still applies.

## Context

**The review.** The whole project gets a full review before the repository becomes public. An approval normally has to
come from a maker that wrote no part of the change. Models from Anthropic, OpenAI, and Google all wrote parts of this
project, and these are the makers of the three core seats of a council. So no core seat is independent of the whole.

**The readings.** ADR 0011 says that readings over 60 minutes old cannot justify a same-maker review. The program is less
strict: it takes a plan as too low until its reset, however old that reading is.

## Decision

**The review.** For this one review the owner accepts `APPROVE` from all three core seats, each in a session without chat
history, plus one `APPROVE` from a maker that wrote no part of the project: xAI, Mistral, or DeepSeek. All of them are for
the same commit. Later changes follow the normal rule in [AGENTS.md Section 7](../../AGENTS.md#7-review).

**The readings.** The program is right, and the rule changes: only a reading that does not already show a low plan must
be at most 60 minutes old. Quota does not grow back before the reset, so an old low reading is still true. A low plan
also cannot be refreshed from here: the check refuses the refresh task on it, and it runs no live probes. Asking for fresh
data would block such reviews until the reset. If a reading has no reset time, it counts for the length of its window.

## Other options

- **Accept one approval from an independent maker only:** simpler, but the strongest models would not have to agree.
- **Wait for a premium model from a fourth maker:** none is in the routing tables, and nobody knows when one will be.
- **Ask for fresh data on low plans too:** a review could then wait up to a week, although the answer would be the same.

## Consequences

- The approval of the first public version is weaker than the normal rule asks for. The fourth `APPROVE`
  makes up for a part of that.
- If a provider gives quota back early, for example with a reset credit, the plan stays blocked until T3 Code or the
  tool's own logs show a newer reading.
