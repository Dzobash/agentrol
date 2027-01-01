# Routing guide

> **TL;DR:** Which AI model gets which job, and why. You only need this if you want to change it.

How each route is used, why each model and effort was chosen, and how to design your own
routing rules. The authoritative sources are [`tools/t3-quota-mcp/routes.json`](../tools/t3-quota-mcp/routes.json)
and [`.agents/routing.md`](../.agents/routing.md); this guide explains the reasoning behind them.

**Reading the names:** `opus@medium` means the model with the short name `opus`, set to `medium`
effort. More effort means more thinking and more quota. The
[model catalog](../.agents/routing.md#1-model-catalog) lists every short name.

---

## Part 1 — For humans: Why each route exists & how to design your own

### Coordination & Leads

**`coordinator`** — `opus@medium`, `neon@medium`
The main thread that plans, delegates, and reports to you. Only two routes coordinate:
Claude Opus and Gemini Neon. `sol@high` was removed as a coordinator ([ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md))
after it made poor coordination decisions, including starting sub-agents inside already-settled
threads. No OpenAI model coordinates at all — the decision was deliberate: OpenAI models do
leads, reviews, and research, but not the top-level planning role. `opus@medium` (not `opus@low`)
stays for the coordinator because planning quality matters most here; the effort reduction to
`opus@low` was applied only to lighter rows (`visual`, `browser`, `opinion`) where the savings
are safe ([ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md)).

**`lead`** — `astra@medium` (provisional), `sol@high` (provisional), `sonnet@high`, `helium@xhigh`, `m5-flash@max` (low-risk trial)
The standard task lead for `risk=low`, `risk=normal`, and `risk=high` work. Since [ADR 0020](adr/0020-tighter-high-risk-definition.md),
`lead; risk=high` uses this standard row — not `hard-lead` — because a standard lead paired with
a premium independent review (`hard-review`) is enough for high-risk changes. Only `critical` and
`security` auto-promote to `hard-lead`. `astra@medium` was added provisionally to `lead`
([ADR 0016](adr/0016-use-every-plan-evenly.md)); `sol@high` joined `lead` provisionally later
([ADR 0020](adr/0020-tighter-high-risk-definition.md)). Both are compared in real-use logs
(~4 leads each) before deciding. `m5-flash@max`
is a `lowRiskOnly` trial: at most 8 tasks, each at most 3 files and 150 changed lines ([ADR 0017](adr/0017-trials-waiting-coordinator-and-lead-maker-reviews.md)).

**`hard-lead`** — `opus@medium`, `astra@medium`, `neon@high`
Reserved for `critical` and `security` work, or when the design itself needs a premium lead
(request `JOB: hard-lead` explicitly). These are the strongest models because a mistake here
could cause permanent data loss or break a security control ([ADR 0020](adr/0020-tighter-high-risk-definition.md)).

### Everyday Workhorses

These rows handle the bulk of daily work. The guiding principle from [ADR 0016](adr/0016-use-every-plan-evenly.md)
is to shift easy jobs onto plans with spare quota (Mistral Vibe, Grok) and reserve premium plans
for work that truly needs them. Within each row, the order of routes is only the final tie-breaker:
the tool first filters by quota gate, slots, maker independence, and policy flags, then ranks by
pace group, start penalty, and 7-day thread counts before falling back to row order.

**`build`** — `m5-flash@max`, `glm@high`, `deepseek@high`, `grok@medium` (low-risk trial), `helium@medium`, `haiku@high`
Bounded code, small fixes, scripts, or tests. Mistral 5 Flash leads because it is the best
budget workhorse: for the lowest price it delivers far more everyday coding mileage than any
other plan. `grok@medium` is a `lowRiskOnly` trial (at most 8 parts, each at most 2 files and
100 lines, [ADR 0017](adr/0017-trials-waiting-coordinator-and-lead-maker-reviews.md)). `haiku@high`
is `overflow`-only — used only when nothing else in the row is left.

**`explore`** — `m5-flash@high`, `deepseek@high`, `grok@medium`, `helium@medium`
Codebase exploration and focused investigation. Read-only work that benefits from cheap,
fast models. Mistral 5 Flash leads for the same budget reasons as `build`.

**`docs`** — `m5-flash@high`, `large4@medium`, `terra@medium`, `sonnet@medium`
Technical writing, docs, README. These routes write documentation; main reviewers always come
from `review`, `hard-review`, or council core seats. The other makers in this row let a different
maker review the docs work.

**`research`** — `m5-flash@high` (bounded topics), `helium@xhigh`, `deepseek@high` (bounded topics), `grok@medium`, `sonnet@medium`, `sol@high`
Web or documentation research. `m5-flash@high` was moved ahead of `helium@xhigh` ([ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md))
because Mistral Vibe had spare capacity and Flash was already strong in other rows. Bounded
topics go to the cheaper routes; open-ended research can use the stronger ones.

**`news`** — `grok@medium`, `sol@high`
Current news or X/social information. Grok has native X access; Sol provides an OpenAI alternative.

**`bulk`** — `m5-nano@low`, `glm-flash@low`, `haiku@medium`
Bulk extraction, classification, simple text edits. The cheapest, fastest models — these tasks
do not need reasoning effort.

**`visual`** — `terra@high`, `opus@low`, `glm-flash@high`
Screenshots, UI, diagrams, visual checks. `opus@low` replaced `opus@medium` here ([ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md))
because visual tasks do not need medium effort — low is sufficient and saves Claude quota.

**`browser`** — `terra@high`, `opus@low`
Browser or computer use. Same reasoning as `visual`: `opus@low` is enough.

**`translate`** — `large4@high`, `sol@high`, `sonnet@medium`
Non-English text or translation. Large 4 leads for Mistral-plan coverage; Sol and Sonnet
provide cross-maker options.

### Reviews & Security

**`review`** — `sol@high`, `helium@xhigh`, `sonnet@high`
Low-risk or normal main review. `sol@max` was dropped everywhere ([ADR 0016](adr/0016-use-every-plan-evenly.md))
because it used roughly 5x the tokens of `astra@medium` for nearly the same score. `sol@high`
is the OpenAI route here; `astra@medium` was dropped from `review` to reserve Astra for
high-risk work.

**`hard-review`** — `astra@high`, `neon@high`, `opus@high`
High-risk, critical, or security main review. These are premium routes only. Since [ADR 0020](adr/0020-tighter-high-risk-definition.md),
`review; risk=high` promotes to this row while `lead; risk=high` stays on the standard `lead`
row — the premium cost is spent on the independent review, not on doubling the lead.

**`second`** — `m5-flash@max`, `glm@high`, `deepseek@high`, `grok@medium`
Second opinion for critical and security changes. Mistral 5 Flash leads ([ADR 0016](adr/0016-use-every-plan-evenly.md))
because second opinions are advisory and do not need premium models. `large4@high` was dropped
to make room.

**`security-search`** — `deepseek@high`, `grok@medium`
Finding holes or leaks, read-only. DeepSeek and Grok lead in finding holes according to the
Cyber Index v1 ([ADR 0012](adr/0012-more-routes-security-jobs-and-a-mistral-pace.md)).

**`security-verify`** — `sol@high`, `opus@high`
Trying to disprove each finding, read-only. The good finders are poor judges, so this row uses
different models than `security-search`. The makers that searched are excluded from verifying
([ADR 0012](adr/0012-more-routes-security-jobs-and-a-mistral-pace.md)). `opus@high` was added
([ADR 0016](adr/0016-use-every-plan-evenly.md)) to avoid blocking when Codex is low or full.

**Why `m5-flash` and `m5-nano` never see unfixed security holes:** Mistral may train on what
its models see. Flash and Nano are listed in `noSecurity` in `routes.json`, so the tool leaves
them out of every job with `risk=security` ([ADR 0012](adr/0012-more-routes-security-jobs-and-a-mistral-pace.md)).
This covers what an agent hands them, not every branch they could reach through shared worktrees.

### Councils

**`council-core`** — `opus@high`, `astra@high`, `neon@high`
Core seats for the `council` review skill — one per major maker (Anthropic, OpenAI, Google).
`hosted-opus@high` may stand in for `opus@high` on low and normal risk only, when the Claude
plan is blocked ([ADR 0011](adr/0011-the-program-chooses-the-route.md)).

**`council-extra`** — `m5-flash@high`, `glm@high`, `deepseek@high`, `grok@medium`
Extra seats for broader perspective. They never give the main review, whatever their verdict.
`m5-flash` is excluded when the subject is a security hole (`noSecurity`).

**`opinion`** — `opus@low`, `sol@high`, `neon@medium`, `m5-flash@high`, `glm@high`, `deepseek@high`, `grok@medium`
Seats for `council-opinion`. `opus@low` replaced `opus@medium` here ([ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md))
because opinion seats do not need medium effort. `sol@high` replaced `astra@medium` ([ADR 0016](adr/0016-use-every-plan-evenly.md)).
When the owner asks for `"high"`, `opus@high` and `neon@high` are also accepted ([ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md)).

### Quota guardrails that shape routing

**40% 5-hour 1-slot cap ([ADR 0021](adr/0021-low-session-one-slot-cap.md)):** When a plan has
40% or less of its 5-hour window left, at most one agent runs on it at a time, including reviews.
This prevents two large jobs from draining the same window simultaneously. Running work continues;
the cap only affects new starts.

**Owner controls ([ADR 0022](adr/0022-owner-configurable-quota-controls.md)):** You can see
effective limits with `t3-quota-mcp status`, change floors with `floor`, change the slot cap
with `cap`, and lift a weekly floor until reset with `override weekly`. These exist because
the owner sometimes wants to spend a plan's last few percent before reset or reserve more for
urgent work, without reinstalling the tool.

**Waiting coordinator takes no slot ([ADR 0017](adr/0017-trials-waiting-coordinator-and-lead-maker-reviews.md)):**
A coordinator that is only planning and waiting does not consume a slot on its own plan, so it
can run two children concurrently on that plan — provided those slots are available (other
running jobs still count).

**Start penalty ([ADR 0017](adr/0017-trials-waiting-coordinator-and-lead-maker-reviews.md)):**
Each start on a plan after its current quota reading lowers its compared pace by 2 points (at
most 6) for within-group ranking only. This spreads bursts of work across plans when several
jobs start before the quota reading updates.

### How to build your own routing table

Adapting agentrol to your own subscriptions means editing two files that must stay in sync:
`.agents/routing.md` (human-readable tables) and `tools/t3-quota-mcp/routes.json` (the policy
the tool enforces). `make check` compares them and names any mismatch.

**Step 1: List your plans.** In `routes.json`, edit `models` (remove models you cannot use),
`limits` and `refresh` (remove plans you do not have). In `.agents/routing.md`, edit Section 1
(model catalog) and Section 2 (plans).

**Step 2: Assign routes to rows.** In `routes.json`, edit `rows`. In `.agents/routing.md`, edit
Section 3 (routing table) and the Councils table. Every route in a row must be a model your
plans actually provide.

**Step 3: Set policy flags.** Each flag in `routes.json` must match the corresponding section
in `.agents/routing.md`:
- `overflow`: routes used only when nothing else is left (we use `haiku`). Must match the
  overflow-route sentences in `.agents/routing.md` Section 4 (Choosing a plan).
- `noSecurity`: routes that must never see unfixed security holes (we use `m5-flash`, `m5-nano`
  because Mistral may train on inputs). Must match `.agents/routing.md` Section 6 (Hard Rules).
- `lowRiskOnly`: routes restricted to `risk=low` trials (we use `m5-flash@max` in `lead` and
  `grok@medium` in `build`). Must match the `(low-risk trial)` tags in `.agents/routing.md`
  Section 3 (Routing Table).
- `limits` and `lowSession`: slot limits and the low-session cap. Must match the slot-limit
  descriptions in `.agents/routing.md` Section 4 (Choosing a plan).

**Step 4: Run `make check`.** It validates the configured catalog and parity between the two
files (not upstream provider availability). Fix any mismatch it names, then commit. After
committing, the owner must reinstall `t3-quota-mcp` (`make -C tools/t3-quota-mcp build install`)
and restart T3 Code for the embedded `routes.json` changes to take effect.

**Common mistakes to avoid:**
- **Do not put a model in a row its plan cannot serve.** The tool refuses the start.
- **Do not put the same maker as both author and reviewer.** Maker independence is enforced.
- **Do not give `m5-flash` or `m5-nano` any security work** if Mistral may train on inputs.
- **Do not delete a row when no routes remain.** Keep the row with `—` in the table and `[]` in
  `routes.json`; the tool then refuses that job with a clear reason.
- **Do not edit only one of the two files.** `make check` will catch the mismatch, but it is
  easier to edit both together.

**With only 2 plans:** Some things will be missing. You may have no second-opinion routes, no
security-search routes, smaller councils, and some rows with no route left. See the
"Two plans work, but some things are missing" section in [README.md](../README.md#customizing-plans--routes)
for details.

---

## Part 2 — For AI models: Structured routing logic & invariants

This part is a reference for an AI agent helping a user customize or reason about routing.

### Risk-to-row mapping

| Risk | `lead` row | `build` row | `review` row | Council |
|---|---|---|---|---|
| `low` | `lead` | `build` | `review` | `council-core` + `council-extra` |
| `normal` | `lead` | `build` | `review` | `council-core` + `council-extra` |
| `high` | `lead` (standard) | refused | `hard-review` | `council-core` + `council-extra` |
| `critical` | `hard-lead` | refused | `hard-review` | `council-core` + `council-extra` |
| `security` | `hard-lead` | refused | `hard-review` | `council-core` + `council-extra` |

All risk levels seat every available core and extra seat unless the owner says "only the big three".
All available seats participate in round 1; later rounds normally bring back only core seats and
extra seats checking their own confirmed findings ([ADR 0007](adr/0007-bigger-councils.md)).
Only independent core seats approve; extra seats advise but never give the main review.
`hosted-opus@high` stands in for `opus@high` on `low`/`normal` risk only. `m5-flash` is excluded
from `council-extra` when the subject is an unfixed security hole (`noSecurity`).

- `JOB: hard-lead` can be requested explicitly at any risk when the design needs a premium lead.
- `build` is refused for `high`, `critical`, and `security` — direct those to `lead` or `hard-lead`.
- `lowRiskOnly` routes (`m5-flash@max` in `lead`, `grok@medium` in `build`) are offered only for `risk=low`.

### Hard invariants enforced by `t3-quota-mcp` and `tools/check.py`

**Maker independence:** The reviewer's maker must differ from the maker of every model that wrote
part of the change. For `security-verify`, the makers that searched are excluded, and `security-verify`
never gets a same-maker exception at any risk level ([ADR 0012](adr/0012-more-routes-security-jobs-and-a-mistral-pace.md)).
For `high`, `critical`, and `security` reviews, the `lead=` maker is also excluded. The same-maker
exception (low/normal risk only, fresh session, all other makers confirmed low) never applies at
`high` or above.

**Council seats are exempt from maker filtering:** All makers participate in a council regardless
of who authored the change. The `council` skill then withholds independent approval from
non-independent makers (including the `lead=` maker at `high`/`critical`/`security`), so a council
seat from an author's maker can advise but cannot approve.

**`lead=` rules (outside councils):** Review JOB lines must include `lead=<maker>` whenever a change
had a task lead, and `base=<sha>; head=<sha>` for commit reviews. For `low` or `normal` risk (when
the lead's maker is not in `authors`), the lead's maker is offered in a new thread **only when every
independent maker's plan is confirmed too low or below −15 pace**. A plan that is only full **or has
stale or missing data** does **not** unlock the lead's maker — the review waits instead.
For `high`/`critical`/`security`, the lead's maker is never offered.

**`strictReview()`:** Applies to `high`, `critical`, and `security` reviews **and** to any explicit
`JOB: hard-review` at any risk level. It enforces strict independence — no same-maker fallback,
no lead-maker exception.

**`lowRiskOnly`:** Routes listed here are offered only for `risk=low`. Current entries:
`m5-flash@max` in `lead`, `grok@medium` in `build`.

**`noSecurity`:** Routes listed here are excluded from every job with `risk=security`. Current
entries: `m5-flash`, `m5-nano`.

**`overflow`:** Routes listed here are skipped unless no non-overflow route in the row is eligible.
Current entry: `haiku`. With an active owner `t3-quota-mcp override <plan>`, overflow filtering is
bypassed for that plan, so an `overflow` route on that plan can be selected even when non-overflow
routes on other plans are available.

**Slot limits:** Each plan has a fixed concurrent-slot limit (`limits` in `routes.json`): 2 for
`claude`, `codex`, `antigravity:gemini`; 1 for `antigravity:claude-gpt`; 3 for `mistral-vibe`,
`cursor`. A waiting coordinator (owner-started main thread with no parent) takes no slot on its
own plan. The owner can run `t3-quota-mcp override <plan>` to prefer one start on a plan for
15 minutes; this also bypasses overflow filtering for that plan (see `overflow` above).

**`lowSession` cap:** With `lowSession`% (default 40) or less of the 5-hour window left, a plan
allows at most one agent at a time, including reviews. The owner can change or disable this with
`t3-quota-mcp cap`.

**Pace groups and start penalty:** Plans are grouped by `weekly_pace` relative to `minPace` (−15).
Within a group, each start after the current quota reading lowers compared pace by `startPenalty`
(2), at most `maxStartPenalty` (6) — skipped for Mistral's hand-entered numbers and unknown reading
times. The caller's own plan gets special treatment via `ownPace` (20), `ownLead` (5), and
`ownSession` (50). The band for candidate selection is `band` (3 points). Among candidates, the
plan with the fewest new threads in the last 7 days wins; if still tied, row order is the final
tie-breaker.

**`routes.json` ↔ `.agents/routing.md` parity:** `make check` (via `tools/check.py`) verifies
exact parity between the two files — the model catalog, plan list, routing table rows, and
council seats must match. It does not verify upstream model IDs against providers; that is
the owner's responsibility when T3 Code's provider list changes. A parity mismatch is a check failure.

**Settled-thread guard ([ADR 0019](adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md)):**
When `T3CODE_THREAD_ID` is set, both `--start-check` and `--start-check --route` refuse new starts
if the calling thread is settled or its state cannot be verified. `STOP`, `FOLLOW-UP:`, and (in
route mode) explicit `mode: "steer"` to a running target remain allowed.

### Safe customization checklist for an agent editing `routes.json` and `.agents/routing.md`

`routes.json` is embedded into the `t3-quota-mcp` binary at compile time, so previewing with
`choose_route` tests the **installed** policy, not your edited files. Agents must never run
`make install` (writes outside the repo) or restart T3 Code — those steps are owner-only.

**Agent steps:**
1. **Read both files first.** Understand the current model catalog, plan list, rows, and policy flags.
2. **Edit both files together.** Every change in `routes.json` has a matching change in `.agents/routing.md`.
   Preserve maker diversity (at least two makers per row where possible), respect `noSecurity`,
   `lowRiskOnly`, and `overflow`, and never change risk definitions or review independence rules
   without a new ADR.
3. **Verify upstream model IDs** against your providers' current offerings (T3 Code's provider list).
4. **Run `make check`.** It catches unknown route names or efforts, parity mismatches between
   `routes.json` and `.agents/routing.md`, and policy-flag mismatches. It does not verify upstream
   model IDs against providers.
5. **Commit both files in one commit** so the parity check passes on every commit in history, and
   get review as usual.

**Owner-only steps (hand back to the owner):**
6. **Rebuild and reinstall** `t3-quota-mcp` (`make -C tools/t3-quota-mcp build install`) and restart
   T3 Code, so the embedded policy matches the edited `routes.json`.
7. **Preview with MCP `choose_route`**: ask any thread to call `choose_route` with your `caller`
   quota target and a sample `JOB:` line (for example
   `{"caller":"codex","job":"JOB: review; risk=normal; authors=OpenAI"}`).
