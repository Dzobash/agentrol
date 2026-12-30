# 0021: One slot when a 5-hour session runs low

Status: Accepted by the owner on 2026-12-30

## Context

[ADR 0016](0016-use-every-plan-evenly.md) kept slot limits fixed. Two large jobs
starting just above the quota gate can drain the same 5-hour window before either
finishes. Reviews draw from that window too.

## Decision

Revise ADR 0016 with one threshold. When a plan has 40% or less of its 5-hour
window left, allow at most one occupied slot on it, including reviews. Keep the
usual limit above 40% or without a session reading. The waiting coordinator
still takes no slot on its own plan ([ADR 0017](0017-trials-waiting-coordinator-and-lead-maker-reviews.md)).
The 15% session and 10% weekly gates still block new work.

Weekly pace continues to rank plans. A separate wait rule across plans would
require tracking leads across subscriptions and deciding when to allow exceptions.
The single threshold addresses simultaneous drains on the same window directly.

## Consequences

Running work continues. A lead occupying the only slot needs another plan for a
builder or reviewer. If none qualifies, wait for a slot or fresh quota data.
Refusals explain the cap and show the session reset when known. Some quota may
go unused near reset. There is no last-minute exception.
