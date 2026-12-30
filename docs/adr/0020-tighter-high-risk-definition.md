# 0020: Tighter high-risk definition, safe-part handover, and open routing choices

Status: Proposed (tightened `high` risk definition and safe-part handover implemented per Issue #30; three architectural choices below await the owner's decision)

Would change parts of [ADR 0016](0016-use-every-plan-evenly.md) if the open choices below are accepted.

## Context

In real use after [ADR 0016](0016-use-every-plan-evenly.md), coordinators still routed too much ordinary work to premium models (`opus`, `astra`, `neon`). One coordinator escalated whole tasks to `high` risk whenever it was unsure, and treated follow-up work as high risk even when the quota tool offered a standard model.

Five causes stood out (Issue #30):

1. **"High" was too broad.** `AGENTS.md` Section 7 listed "architecture, concurrency, lifecycle, permissions, or agent rules" with no examples, so ordinary app work touching UI lifecycle or settings looked high risk.
2. **Doubt pushed risk upward.** "Apply the highest level that fits" gave no default when unsure between `normal` and `high`, and no cost signal for over-escalating.
3. **One risky part escalated the whole task.** Nothing told coordinators to split mixed tasks or told `hard-lead` jobs to hand safe parts (tests, docs, bounded edits) to `build` or `docs` jobs with their own true risk.
4. **One risk label controlled both lead and review.** Every `risk=high` lead maps to `hard-lead` in `tools/t3-quota-mcp/route.go`, even when a standard lead paired with a premium independent review might be enough.
5. **Sol cannot lead, and small high-risk fixes need a fresh full review.** [ADR 0016](0016-use-every-plan-evenly.md) made `astra@medium` provisional in `lead` until real leads on `astra@medium` and `sol@high` are compared, but `sol@high` is not in `lead` in `routes.json`, so the start check refuses it. Separately, every follow-up fix commit on a `risk=high` change currently requires a fresh full premium review to get `APPROVE`.

## Decision

### Implemented now (decided scope of Issue #30)

1. **Tighter `high` risk definition (`AGENTS.md` Section 7).**
   - Changes to agent rules (`AGENTS.md`, `.agents/`) are always at least `high` risk, matching `tools/t3-quota-mcp/route_review.go` and `.agents/skills/writing-for-agents/SKILL.md`. Other jobs are `high` risk only when a mistake could do serious damage that is hard to notice or hard to undo (for example, a session-freezing deadlock, unintended extra access, or hard-to-reverse architecture).
   - Working near sensitive code is not enough: wrong icons, broken buttons, lock-screen text, or ordinary bugs caught by tests are `normal`. Quick test: if "when this goes wrong, we notice and fix it", use `normal`.
   - **Rule for doubt:** within one job, apply the highest level that clearly fits; when unsure between `normal` and `high`, use `normal` unless you can name the concrete damage. `critical` (permanent data loss or changed security controls such as lock-screen auth, access enforcement, the privacy hook, or container isolation) and `security` (`risk=security`, finding/checking/fixing a security hole) keep their strict rules.
   - **Plan justification (`AGENTS.md` Section 4, `.agents/routing.md` Section 4):** plans name the concrete damage for every job at `high` risk or above so the owner can object before launch.
2. **Split mixed tasks and hand over safe parts (`AGENTS.md` Section 7, `.agents/routing.md` Section 4).**
   - Never escalate a whole task because one small part is risky. Split off the risky part into a small `hard-lead` job and keep safe parts in normal jobs.
   - Inside a `hard-lead` task, the premium lead handles the risky part and hands bounded safe parts (testable code, tests, scripts, or small fixes to `build`; bounded docs to `docs`) with each part's own true risk (`low` or `normal`), so non-premium plans (such as Mistral Vibe or Grok) handle safe work. The lead edits nothing while a `build` or `docs` child runs in its worktree, verifies the result (tests for `build`; `make check` and reading the diff for `docs`), commits it with the child's trailer, counts the child's maker as an author, keeps at least one independent maker free for the required review, and keeps the higher risk for the whole-branch review. Unfixed security holes stay `risk=security` under `.agents/routing.md` Section 6 (never handed to `build` at a lower risk or sent to `m5-flash` / `m5-nano`).

### Open architectural choices (Proposed — awaiting owner decision)

No code or routing-table files (`tools/t3-quota-mcp/routes.json`, `route.go`, `route_review.go`) are changed for these three choices until the owner decides.

#### Choice 1: May a normal lead build a high-risk change if a premium model reviews it?

In plain language: when a task is genuinely `high` risk (for example, changing a session-locking handshake between two processes), must a premium model (`opus`, `astra`, `neon`) build it, or may a standard lead (`sonnet@high`, `helium@xhigh`, etc.) build it as long as a premium model from another maker does the `hard-review`?

- **Option 1A (Recommended):** Allow a standard `lead` to build `risk=high` changes while keeping `hard-review` mandatory; keep `hard-lead` mandatory for `critical` and `security` (and let the coordinator explicitly request `JOB: hard-lead` when the design itself needs a premium builder).
  - *Cost:* More implementation mistakes may reach the first review round, adding a fix cycle on some tasks. Requires a small change in `tools/t3-quota-mcp/route.go` (only `critical` and `security` auto-promote `lead` to `hard-lead`), test updates, reinstalling `t3-quota-mcp` and restarting T3 Code, and updates to `.agents/routing.md` Sections 2–4 and `AGENTS.md` Section 7.
  - *Exit cost:* Low — revert the condition in `route.go`, tests, and doc lines, then reinstall `t3-quota-mcp` and restart T3 Code.
- **Option 1B:** Keep `hard-lead` mandatory for all `risk=high`, `critical`, and `security` changes (status quo).
  - *Cost:* Continues spending premium quota on building `high`-risk changes even after the tighter definition and safe-part handover shrink how often `high` triggers.
  - *Exit cost:* Low — can switch to Option 1A later after measuring how much the tighter definition alone saves.
- **Option 1C:** Add separate `lead_risk=` and `review_risk=` fields to the `JOB` line.
  - *Cost:* Extra syntax and cognitive overhead in every brief, `route.go` parser, and `AGENTS.md` (tight against the 24,000-byte limit).
  - *Exit cost:* Medium — requires migrating briefs, docs, and parser checks.

#### Choice 2: Should `sol@high` join `lead` (for comparison with `astra@medium`)?

In plain language: [ADR 0016](0016-use-every-plan-evenly.md) made `astra@medium` provisional in `lead` until our own logs compare about four real leads each on `astra@medium` and `sol@high`, but the start check refuses `sol@high` for `lead` because it is not listed in the `lead` row of `routes.json`.

- **Option 2A (Recommended):** Add `sol@high` provisionally to `lead` for the ADR 0016 comparison (~4 real leads each on `astra@medium` and `sol@high`), then keep only the stronger/more efficient OpenAI route (or neither if Codex quota is better reserved for reviews).
  - *Cost:* Some standard Codex leads may need more tokens or review rounds if Sol leads worse than Astra; requires updating `routes.json`, `.agents/routing.md` Section 3, and `tools/t3-quota-mcp/route_policy_test.go`, plus reinstalling `t3-quota-mcp` and restarting T3 Code.
  - *Exit cost:* Low — update `routes.json`, `.agents/routing.md` Section 3, and `tools/t3-quota-mcp/route_policy_test.go`, then reinstall `t3-quota-mcp` and restart T3 Code.
- **Option 2B:** Add `sol@high` to `lead` permanently (alongside or replacing `astra@medium`).
  - *Cost:* Commits to Sol as a standard lead before real-use data compares weekly quota burn and review rounds against `astra@medium`; requires the same `routes.json`, doc, test, reinstall, and restart steps as Option 2A.
  - *Exit cost:* Low — same `routes.json`, doc, test, reinstall, and restart steps.
- **Option 2C:** Keep `sol@high` out of `lead` and drop the ADR 0016 comparison (either keeping `astra@medium` in `lead` or removing OpenAI from `lead` altogether).
  - *Cost:* Either keeps spending Astra quota on normal leads or removes Codex from standard task-lead work (removing `astra@medium` also requires the `routes.json`, doc, test, reinstall, and restart steps).
  - *Exit cost:* Low — add or restore the route in `routes.json`, `.agents/routing.md`, and `route_policy_test.go`, then reinstall `t3-quota-mcp` and restart T3 Code.

#### Choice 3: May a fix review approve a small fix on a high-risk change instead of a fresh full review?

In plain language: suppose round 1 of a full premium review on a `risk=high` PR finds one missing error check, and the lead fixes those 5 lines in commit B. Today `AGENTS.md` Section 7 requires a second full premium review of the entire diff by a fresh session on commit B before `APPROVE`.

- **Option 3A (Recommended):** For `risk=high` only, let the same premium reviewer (`FOLLOW-UP:`) give `APPROVE` in a fix review when the fix is small (within the reviewed design, touching only named findings, in an unbroken chain from a full review). Keep the fresh full review mandatory for `critical` and `security` changes, and for larger or design-changing `high`-risk fixes.
  - *Cost:* A subtle defect outside the fixed lines that the first reviewer missed will not get a second pair of eyes from a fresh session.
  - *Exit cost:* Very low — doc-only change in `AGENTS.md` Section 7 and `.agents/routing.md` Section 5 (no Go code changes).
- **Option 3B:** Keep the fresh full review mandatory for every fix commit on `risk=high`, `critical`, and `security` changes (status quo).
  - *Cost:* Spends an extra full premium review whenever a `high`-risk PR needs even a small follow-up fix.
  - *Exit cost:* Very low — doc-only change later.

## Other options

For the already-implemented definition change:

- **Keep the broad category list ("architecture, concurrency, lifecycle, permissions, or agent rules") and rely only on ad-hoc chat reminders:** does not scale across new threads and sister projects, and keeps pushing uncertain coordinators to `high`.
- **Try to classify risk solely in `tools/t3-quota-mcp/route_review.go` by file path:** path matching catches sensitive config/rule files at review time, but cannot tell whether an app code change touches lock-screen text (`normal`) or a deadlock-prone lock (`high`), and does not run before a lead starts.
- **Drop the `high` tier altogether (only `low`, `normal`, `critical`, `security`):** removes the middle tier needed for hard-to-undo concurrency, permission, and agent-rule changes that do not require a second opinion.

## Consequences

- **Immediate:** Coordinators have a concrete test for `normal` vs. `high`, must name the concrete damage in plans for `high`+, and can keep safe parts of mixed or `high`-risk tasks on non-premium routes (`build`, `docs`). `AGENTS.md` stays comfortably under the 24,000-byte limit. No `t3-quota-mcp` reinstall is needed yet.
- **Pending owner decision:** Choices 1, 2, and 3 remain `Proposed`. Once the owner decides, update this ADR's status to `Accepted` with the chosen options and implement any resulting changes in `tools/t3-quota-mcp/routes.json`, `route.go`, `AGENTS.md`, and `.agents/routing.md` in a follow-up PR.
- **Recheck:** After two weeks of use, inspect `routes.log` to see whether `hard-lead` and `hard-review` share dropped as expected, and separately review PR findings and issue history to check whether any missed defects came from classifying borderline tasks as `normal`.
