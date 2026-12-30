# 0016: Use every plan evenly

Status: Accepted by the owner on 2026-12-26

Decision 2 (`sol@high` as coordinator) and parts of decision 1 are replaced by
[ADR 0019](0019-remove-sol-coordinator-settled-guard-and-route-updates.md).

Changes parts of [ADR 0005](0005-shared-skills.md),
[ADR 0011](0011-the-program-chooses-the-route.md),
[ADR 0012](0012-more-routes-security-jobs-and-a-mistral-pace.md), and
[ADR 0013](0013-route-check-switched-on.md).

## Context

The OpenAI (Codex) plan drained much faster than the other subscriptions — at the previous rate a
week of quota would last only one or two days — while Mistral Vibe still had most of its monthly
quota unused a few days before reset and Grok got too little work. Because unused quota disappears
at each reset, a cheaper model matters only on a plan that runs short, while plans with spare quota
need more suitable work.

Our own logs and a three-round opinion council of seven models showed:

- High-risk reviews accounted for about a third of all starts and most of the premium work. Almost
  all recent OpenAI starts were Astra (high-risk reviews, council seats, and hard leads), with none
  on low- or normal-risk reviews.
- Almost all measured OpenAI input was old context reread at every step.
- For the same weighted tokens, Astra used the weekly limit about 1.4 times as fast as Sol, not
  four times as API prices suggest, while Sol needs more tokens per coding task. The basis is a
  small sample.
- In CursorBench 4.1 and Artificial Analysis Intelligence Index v5.1.1, `sol@max` uses roughly five
  times the tokens of `astra@medium` for nearly the same score and cost; in Artificial Analysis
  Coding Agent Index v2.1, `sol@max` scores lower than `astra@medium` while costing more and using
  more tokens, `opus@medium` nearly matches `opus@high`, and `m5-flash@max` matches `sol@high`
  (CursorBench has no Mistral rows).

## Decision

1. **Updated routes (`routes.json` and `.agents/routing.md`).**
   - Drop `sol@max` everywhere, including from `sol`'s allowed efforts and the premium list.
   - Use `sol@high` as the OpenAI route in `coordinator` and `opinion` (replacing `astra@medium`;
     `council-core` keeps `astra@high`, and "small council" switches to `opus`, `sol`, and `neon`),
     and keep it as the only OpenAI route in `review` (dropping `astra@medium` and `neon@medium`)
     and `security-verify` (dropping `astra@high`, adding `opus@high`).
   - Use `opus@medium`, `astra@medium`, and `neon@high` for `hard-lead`; keep `astra@high`,
     `neon@high`, and `opus@high` for `hard-review`.
   - Put `astra@medium` provisionally in `lead` (with `sonnet@high` and `helium@xhigh`).
   - Give Mistral Vibe (`m5-flash`, `deepseek`, `glm`) and Grok (`grok@medium`) more work in
     `build`, `explore`, `docs`, `research` (Mistral-plan routes for bounded topics), and `second`
     (`m5-flash@max` first, dropping `large4@high` from `build` and `second`).
2. **`sol@high` as coordinator.** `sol@high` is not a premium route and does not lead hard work or
   do high-risk reviews. When it coordinates, it may perform external actions (such as pushes and
   PRs), each only after the owner's explicit OK, like a premium coordinator.
3. **Tighter pace selection and wider spare-plan concurrency.**
   - Narrow `band` from 10 to 3 points so weekly pace decides sooner than seven-day thread counts.
   - Lower `ownLead` from 10 to 5 points (`ownPace`, `ownSession`, and `minPace` stay unchanged).
   - Raise slot limits for `mistral-vibe` and `cursor` from 2 to 3 for all jobs, removing the
     opinion-seat special case in `route.go`.
4. **Leaner review order (`AGENTS.md` Section 7, `.agents/routing.md` Section 5).**
   - The first full review lists every problem it finds without stopping at the first blocker.
   - The lead fixes all findings of a round in one commit.
   - For high-risk, critical, and security changes, a small fix may skip the intermediate fix review
     and go straight to the full review by a fresh session. That final full review of the exact SHA
     stays as strict as before.
5. **Default builders.** Task leads hand bounded parts that a test can check (such as tests,
   scripts, or small fixes) to a `build` job by default when that is less work than doing it
   themselves, then check and commit the result. That check is not the review, and the builder's
   maker counts as an author.
6. **Effort logging.** `routes.log` records the effort that an allowed start really used when the
   call names one, while still loading older log lines without an effort field.

## Other options

- **Keep `sol@max`:** uses about five times the tokens of `astra@medium` for similar cost and no
  meaningful score gain (and scores lower in Coding Agent Index v2.1), filling thread context
  faster.
- **Force one route per plan in the tool, or add an Astra-specific pace limit:** adds policy code
  and thresholds to tune when revising the rows and narrowing the pace band fixes the same issue
  with less complexity.
- **Allow `m5-flash` for main reviews:** lacks evidence that it catches as many real defects as
  `sol@high`; switching later is easy if trials show it does.
- **Dynamic slot limits that follow quota:** extra code and thresholds compared with raising the
  fixed slot limit on the two plans that consistently have spare quota.
- **Refuse jobs from long threads, or add Google's Orchestrator models:** rejected by the owner.

## Consequences

- **Provisional:** `astra@medium` in `lead` is provisional until our own logs compare about four
  real leads each on `astra@medium` and `sol@high` (weekly limit used per accepted task). After
  that comparison, decide `lead` and recheck `review` and `opinion`.
- Recheck the updated numbers (`band`, `ownLead`, three slots on Mistral and Grok) and how fast
  `helium@xhigh` uses the Gemini plan after two weeks.
- Adding `opus@high` to `security-verify` avoids blocking whenever Codex is low or full and adds a
  second maker, at the trade-off of weaker benchmark evidence (ADR 0012 recorded Opus 5.5 below the
  GPT models on judging findings, and Opus 5.6 is not yet listed in Cyber Index v1).
- Shifting easy jobs onto Mistral Vibe and Grok and steering work away from OpenAI with the
  tighter pace band increases lead and review load on Claude and Gemini, and requires reinstalling
  `t3-quota-mcp` and restarting T3 Code so the embedded policy and log format take effect.
