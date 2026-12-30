# 0022: Owner-configurable quota controls

Status: Accepted by the owner on 2026-12-30

## Context

The owner sometimes wants to use a plan's last few percent before reset or
reserve more for urgent work. A one-start preference only ranks eligible plans.
Changing compiled limits requires reinstalling the tool and restarting T3 Code.

## Decision

Keep the defaults of [ADR 0009](0009-quota-check-before-a-start.md) and
[ADR 0021](0021-low-session-one-slot-cap.md). New work needs more than 15%
of a session and 10% of a week. At 40% session remaining or less, allow one slot.
Only the owner can change these values through the [CLI](../../tools/t3-quota-mcp/README.md#owner-controls).
A global change clears plan values for that setting. Later plan values take
precedence. A reset removes the selected value. A cap cannot raise normal slots.

A weekly override lowers one plan's weekly floor to zero until the first known
weekly reset or explicit removal. Zero remaining, lockouts, the session floor
and slot limits still apply. Keep the 15-minute preference independent.
Extend [ADR 0012](0012-more-routes-security-jobs-and-a-mistral-pace.md) so valid
manual Mistral numbers gate dispatch and both hooks as well as route choice.

Use versioned, atomically replaced 0600 JSON in the user's configuration
directory. Serialize changes with flock and record requests in the routing log.
Read settings on each decision. A missing file selects defaults. Invalid or
unreadable settings block new starts. MCP callers can only tighten the gate.

## Consequences

The owner can see effective values, sources and expiry with `status`.
A daemon would require another service to maintain. Per-process overrides would
let hooks and long-running servers disagree. The file keeps them in sync.
The thread environment guard prevents accidental agent changes within T3 Code.
It cannot authenticate a person who shares the same operating system account.
