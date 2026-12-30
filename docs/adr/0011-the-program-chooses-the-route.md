# 0011: The program chooses the route

Status: Accepted

Changed in part by [ADR 0013](0013-route-check-switched-on.md): the shared hook now uses the route check, the caller's
own plan can also win by a lead of more than 10 points, and nobody reserves plans any more.
Changed in part by [ADR 0016](0016-use-every-plan-evenly.md): Mistral Vibe and Grok take three slots for all jobs
(removing the opinion-seat special case), the pace band is 3 points, and `routes.log` also records the effort used.
Changed in part by [ADR 0017](0017-trials-waiting-coordinator-and-lead-maker-reviews.md): a waiting coordinator takes no
slot on its own plan, starts since the current quota reading adjust within-group ranking, `lead=<maker>` governs
lead-maker reviews, and high-risk, critical, and security reviews wait instead of using the same-maker exception.

Changed in part by [ADR 0018](0018-review-before-going-public.md): a reading that shows a low plan counts until the
reset, also when it is over 60 minutes old.

## Context

Coordinators picked their own subscription, fixed a reviewer too early, or assigned long jobs to a small pool.
An old reading blocked a finished report. The shared hook still follows [ADR 0009](0009-quota-check-before-a-start.md).

## Decision

The owner asked for an enforceable choice. The owner confirmed the following details on 2026-12-24.

- Compare [one embedded policy](../../tools/t3-quota-mcp/routes.json) with the [shared rules](../../.agents/routing.md).
  Limit `antigravity:claude-gpt` to one running job because the pool is small. Omit `hosted-opus@high` for leads.
  Keep its low and normal risk council substitution.
- Preview a [JOB](../../tools/t3-quota-mcp/README.md#job-routing) using declared makers. Choose again at each start.
  The hook adds known makers from commit trailers and raises risk for sensitive paths when both commits exist.
  High, critical and security risks select the harder lead and main review rows. Send such builds to a hard lead.
- Main reviews and second opinions wait for a slot if an independent maker qualifies but is full.
  Missing readings, readings over 60 minutes old and a busy cache cannot justify a same-maker review.
  Refresh the independent plans or retry. For Claude, ask the owner to open Usage → Limits in T3 Code.
  If maker, data scope or confirmed low quota exclude all independent routes, rank the authors' makers as usual.
  This same-maker exception requires a new thread with no history. Explain it in the review and the PR.
  A council seat from an author's maker can advise but cannot approve.
- Count each thread once per plan, including owner threads, if its first run there began within seven days.
  This matches a quota week and survives coordinator changes. It includes other projects and gives repeat rounds no extra weight.
  A running thread and its queue share one slot per plan. Release it at completion, terminal status, a later
  completed run in that thread, or after 24 hours to bound abandoned records. Cancelling, interrupting
  or superseding a queued run leaves the earlier run in place.
  Count at least one caller. An unknown Antigravity caller pool makes both pools own plans.
- Book each batch member under a Unix lock. A refusal cancels the batch. Until T3 shows the next thread on the plan
  or the next run of a known thread, hold the slot for up to three minutes. Store a digest for known threads.
  A start without a run stops counting after three minutes.
  Allow an `opinion` job to take a third slot on Mistral Vibe regardless of what occupies the first two.
  T3 runs alone cannot identify earlier seats reliably. Other jobs keep the two-slot limit.
- Allow reports to active threads. Idle continuations need `FOLLOW-UP:` and previous work on the same plan.
  A `FOLLOW-UP` does not book a slot. A prefix cannot prove intent. Require a JOB for new work and refuse
  in-place changes of plan, model or effort. Keep the low-quota rule and unconditional plain STOP.
- Allow Claude's `web-fetch` page reader under the quota gate. Refuse other native starts because their effective targets cannot be verified.
  Treat native messages as ordinary messages, assuming no sleeping native worker. A worker created elsewhere could still wake.
- An owner grant replaces the previous grant and changes only the preference for one eligible start within 15 minutes.
  Agents must never grant it. Anyone with the same shell access could do so. The log shows grants and uses, without proving identity.

## Other options

Counting assignments per coordinator loses state on restart. Matching approvals to runs by time produced double counts and false alarms.
Exact launch IDs would improve attribution but need T3 support. The history reader could adopt them without changing the JOB line.

## Consequences

- A concurrent unrelated first run can release a booking early. Drop the missed-hook alarm until reliable launch IDs exist.
  Skip damaged log entries and runs with invalid times, broken JSON or missing thread IDs. This can undercount jobs. A timeout refuses without an unlocked write.
- Claude logs supply token counts only. A tiny task cannot force T3 to update quota. Keep direct requests disabled.
  Test Usage → Limits, thread model options, run status, and each hook with owner approval before enabling routing here.
- Compare executable fingerprints with `doctor` and `choose_route`. Align mismatched builds and restart T3 Code.
