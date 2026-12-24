# 0011: The program chooses the route

Status: Proposed

## Context

Coordinators picked their own subscription, fixed a reviewer too early, or assigned long jobs to a small pool.
An old reading blocked a finished report. The shared hook still follows [ADR 0009](0009-quota-check-before-a-start.md).

## Decision

The owner asked for an enforceable choice. The following details are proposed for confirmation.

- Compare [one embedded policy](../../tools/t3-quota-mcp/routes.json) with the [shared rules](../../.agents/routing.md).
  Omit `hosted-opus@high` for leads because its single slot is too small for long jobs. Keep its low and normal risk council substitution.
- Preview a [JOB](../../tools/t3-quota-mcp/README.md#opt-in-routing) using declared makers. Choose again at each start.
  The hook adds known makers from commit trailers and raises risk for sensitive paths when both commits exist.
  Main reviews and second opinions exclude authors' makers. A council seat from an author's maker can advise but cannot approve.
- Count each thread once per plan, including owner threads, if its first run there began within seven days.
  This matches a quota week and survives coordinator changes. It includes other projects and gives repeat rounds no extra weight.
  Count open runs until completion, terminal status, a later finished run in that thread, or 24 hours to bound abandoned records.
  Count at least one caller. An unknown Antigravity caller pool makes both pools own plans.
- Book each batch member under a Unix lock. A refusal cancels the batch. Until T3 shows the next thread on the plan
  or the next run of a known thread, hold the slot for up to three minutes. Store a digest for known threads.
  Only identifiable Vibe opinion bookings qualify for a third slot.
- Allow reports to active threads. Idle continuations need `FOLLOW-UP:` and previous work on the same plan.
  Require a JOB for new work. Keep the low-quota rule and unconditional plain STOP. A prefix cannot prove intent.
- Allow Claude's `web-fetch` page reader under the quota gate. Refuse other native starts because their effective targets cannot be verified.
  Treat native messages as ordinary messages, assuming no sleeping native worker. A worker created elsewhere could still wake.
- An owner grant replaces the previous grant and changes only the preference for one eligible start within 15 minutes.
  Agents must never grant it. Anyone with the same shell access could do so. The log shows grants and uses, without proving identity.

## Other options

Counting assignments per coordinator loses state on restart. Matching approvals to runs by time produced double counts and false alarms.
Exact launch IDs would improve attribution but need T3 support. The history reader could adopt them without changing the JOB line.

## Consequences

- A concurrent unrelated first run can release a booking early. Drop the missed-hook alarm until reliable launch IDs exist.
  The log skips damaged entries, which can lose bookings. A timeout refuses without an unlocked write.
- Claude logs supply token counts only. A tiny task cannot force T3 to update quota. Keep direct requests disabled.
  Test Usage → Limits, thread model options, run status, and each hook with owner approval before enabling routing here.
- Compare executable fingerprints with `doctor` and `choose_route`. Align mismatched builds and restart T3 Code.
