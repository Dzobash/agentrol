# 0017: Waiting coordinator slot, start penalty, low-risk trials, and lead-maker reviews

Status: Accepted by the owner on 2026-12-26

Changes parts of [ADR 0011](0011-the-program-chooses-the-route.md) and
[ADR 0012](0012-more-routes-security-jobs-and-a-mistral-pace.md).

## Context

After [ADR 0016](0016-use-every-plan-evenly.md) narrowed the pace band and widened spare-plan
rows, four bottlenecks remained:

1. A waiting coordinator held one of the two slots on its own plan, leaving room for only one
   child on that plan even while the coordinator only planned and waited.
2. When several jobs started on the same plan before its quota reading updated, the unchanged pace
   kept routing more work to that plan.
3. Mistral Vibe and Grok still had spare quota while only Claude, OpenAI, and Gemini could lead or
   do bounded builds with Grok.
4. When a task lead delegated all code writing to a builder on another plan, its own maker wrote
   no code, yet could not review low- or normal-risk changes even when every other maker was low
   or falling behind pace. Meanwhile, the old same-maker fallback still allowed an author's maker
   to review high-risk, critical, or security changes when other makers were low.

## Decision

1. **Waiting coordinator takes no slot.** In `loadActivity` (`route_history.go`), if the calling
   thread (`T3CODE_THREAD_ID`) is clearly marked in T3's thread payload as owner-started
   (`createdBy: "user"`) with no parent thread (`lineage.parentThreadId` absent or null), its own
   thread does not take a slot on its plan. Leads, other children, and any missing or unclear mark
   still count as one slot. `choose_route` does not know the calling thread, so it keeps counting
   the caller's slot on the safe side and notes when the preview can differ. Rule: a coordinator
   that builds something itself starts nothing else on its own plan meanwhile. The quota gate and
   coordinator stop do not change.
2. **Starts since the last quota reading.** For ranking within a group only, each start on a plan
   after the time of its current quota reading lowers its compared pace by `startPenalty` (2)
   points, at most `maxStartPenalty` (6), both stored in `routes.json`. It never moves a plan
   across `minPace` into another group, never blocks a plan, and never changes the displayed real
   pace. Plans with hand-entered numbers (Mistral) and plans with an unknown reading time are
   skipped.
3. **Low-risk trials enforced by the tool (`lowRiskOnly` in `routes.json`).**
   - `m5-flash@max` joins `lead` last, for `risk=low` only (trial: up to 8 tasks, at most 3 files
     and 150 changed lines each).
   - `grok@medium` joins `build` after `deepseek@high`, for `risk=low` only (trial: up to 8 parts,
     at most 2 files and 100 changed lines each), with trailer `Grok 4.7 <noreply@x.ai>` recognised
     as `xAI` by commit-trailer evidence.
   - Neither handles agent rules, CI, dependencies, or security; main reviews stay with the review
     rows. Each trial stops at the third failure (takeover by another model, more than two review
     rounds, a false claim about tests, or a crossed boundary), and each task report marks it as a
     trial task with its result.
4. **Reviews by the lead's own maker (`lead=<maker>`) and stricter high-risk independence.**
   - Review JOB lines gain an optional `lead=<maker>` field (required by the rules here whenever a
     change had a task lead; omitted briefs keep PR 1 behaviour for other projects).
   - For `risk=low` or `normal` when the lead's maker is not in `authors`, other makers come
     first; the lead's maker is offered only in a new thread without history when every independent
     plan of another maker in the row is too low (quota gate) or below `minPace` (−15). A plan that
     is only full (or has stale/missing data) does not unlock it: the review waits.
   - For `risk=high`, `critical`, or `security` (and `hard-review`), neither the lead's maker nor
     the same-maker author exception is ever offered: the review waits.
   - In a council, every core seat still reviews, so the tool also seats the lead's maker. The
     [`council` skill](../../.agents/skills/council/SKILL.md) does not count that seat's approval as
     the independent one at these risk levels.

## Other options

- **Give the coordinator's plan a fixed third slot:** simpler, but allows three active workers on
  a premium plan even when a lead (not a coordinator) calls, draining that plan faster.
- **Let the recent-start penalty move plans across `minPace` or block starts:** risks pushing a
  healthy plan into group 3 or stalling starts on stale readings when a soft within-group nudge is
  enough to spread bursts.
- **Allow `m5-flash@max` leads or `grok@medium` builds at `risk=normal`, or allow `m5-flash` main
  reviews:** insufficient evidence that defect catch rates and autonomy match the premium models;
  switching later is easy once the bounded trials complete.
- **Keep the same-maker exception for high-risk, critical, and security reviews, or let the lead's
  maker take over when another maker is only full:** weakens review independence on changes where
  a missed flaw in the plan or code costs more than waiting for a slot.

## Consequences

- Coordinators can run two children concurrently on their own plan without raising the slot limit
  for leads; `choose_route` previews stay conservative and can differ when the coordinator's own
  plan looks full.
- High-risk, critical, and security reviews can now wait when no independent maker has quota,
  instead of falling back to the author's or lead's maker.
- Reinstall `t3-quota-mcp` and restart T3 Code to activate the new policy fields, `lead=` parsing,
  and coordinator slot detection. Revisit the trial limits once each trial finishes 8 runs or hits
  3 failures.
