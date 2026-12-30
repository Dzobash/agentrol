# 0020: Tighter high-risk definition, safe-part handover, and routing refinements

Status: Accepted by the owner on 2026-12-30

Changes parts of [ADR 0016](0016-use-every-plan-evenly.md) (standard lead for high-risk work, provisional `sol@high` in `lead`, and small-fix approval on high-risk changes).

## Context

In real use after [ADR 0016](0016-use-every-plan-evenly.md), coordinators still routed too much ordinary work to premium models (`opus`, `astra`, `neon`). One coordinator escalated whole tasks to `high` risk whenever it was unsure, and treated follow-up work as high risk even when the quota tool offered a standard model.

Five causes stood out (Issue #30):

1. **"High" was too broad.** `AGENTS.md` Section 7 listed "architecture, concurrency, lifecycle, permissions, or agent rules" with no examples, so ordinary app work touching UI lifecycle or settings looked high risk.
2. **Doubt pushed risk upward.** "Apply the highest level that fits" gave no default when unsure between `normal` and `high`, and no cost signal for over-escalating.
3. **One risky part escalated the whole task.** Nothing told coordinators to split mixed tasks or told leads on risky work to hand safe parts (tests, docs, bounded edits) to `build` or `docs` jobs with their own true risk.
4. **One risk label controlled both lead and review.** Every `risk=high` lead mapped to `hard-lead` in `tools/t3-quota-mcp/route.go`, even when a standard lead paired with a premium independent review is enough.
5. **Sol could not lead, and small high-risk fixes needed a fresh full review.** [ADR 0016](0016-use-every-plan-evenly.md) made `astra@medium` provisional in `lead` until real leads on `astra@medium` and `sol@high` are compared, but `sol@high` was not in `lead` in `routes.json`, so the start check refused it. Separately, every follow-up fix commit on a `risk=high` change required a fresh full premium review to get `APPROVE`.

## Decision

All five parts of Issue #30 are accepted and implemented:

1. **Tighter `high` risk definition (`AGENTS.md` Section 7).**
   - Changes to agent rules (`AGENTS.md`, `.agents/`) are always at least `high` risk, matching `tools/t3-quota-mcp/route_review.go` and `.agents/skills/writing-for-agents/SKILL.md`. Other jobs are `high` risk only when a mistake could do serious damage that is hard to notice or hard to undo (for example, a session-freezing deadlock, unintended extra access, or hard-to-reverse architecture).
   - Working near sensitive code is not enough: wrong icons, broken buttons, lock-screen text, or ordinary bugs caught by tests are `normal`. Quick test: if "when this goes wrong, we notice and fix it", use `normal`.
   - **Rule for doubt:** within one job, apply the highest level that clearly fits; when unsure between `normal` and `high`, use `normal` unless you can name the concrete damage. `critical` (permanent data loss or changed security controls such as lock-screen auth, access enforcement, the privacy hook, or container isolation) and `security` (`risk=security`, finding/checking/fixing a security hole) keep their strict rules.
   - **Plan justification (`AGENTS.md` Section 4, `.agents/routing.md` Section 4):** plans name the concrete damage for every job at `high` risk or above so the owner can object before launch.
2. **Split mixed tasks and hand over safe parts (`AGENTS.md` Section 7, `.agents/routing.md` Section 4).**
   - Never escalate a whole task because one small part is risky. Split off the risky part into its own small `lead` or `hard-lead` job and keep independent safe work in normal jobs.
   - Inside a `high`-risk or `hard-lead` task, the lead handles the risky part and hands bounded safe parts (testable code, tests, scripts, or small fixes to `build`; bounded docs to `docs`) with each part's own true risk (`low` or `normal`), so non-premium plans (such as Mistral Vibe or Grok) handle safe work. The lead edits nothing while a `build` or `docs` child runs in its worktree, verifies the result (tests for `build`; `make check` and reading the diff for `docs`), commits it with the child's trailer, counts the child's maker as an author, keeps at least one independent maker free for the required review, and keeps the higher risk for the whole-branch review. Unfixed security holes stay `risk=security` under `.agents/routing.md` Section 6 (never handed to `build` at a lower risk or sent to `m5-flash` / `m5-nano`).
3. **Standard `lead` for `risk=high` + mandatory `hard-review` (Choice 1: Option 1A accepted).**
   - `JOB: lead; risk=high` uses the `lead` row (`tools/t3-quota-mcp/route.go`), while `JOB: review; risk=high` still promotes to `hard-review` and keeps strict independence (`strictReview()`).
   - Only `risk=critical` and `risk=security` auto-promote `lead` to `hard-lead`; coordinators may still explicitly request `JOB: hard-lead; risk=high` when the design itself needs a premium lead.
   - `JOB: build` remains refused for `high`, `critical`, and `security` risk (directing `high` to `lead` or `hard-lead`, and `critical`/`security` to `hard-lead`).
   - Row titles for `lead` and `hard-lead` are aligned in `tools/t3-quota-mcp/routes.json`, `.agents/routing.md`, and `tools/t3-quota-mcp/testdata/`.
4. **Add `sol@high` provisionally to `lead` (Choice 2: Option 2A accepted).**
   - `sol@high` joins `astra@medium` provisionally in the `lead` row (`routes.json`, `.agents/routing.md`, `testdata/`, and `route_policy_test.go`) for the [ADR 0016](0016-use-every-plan-evenly.md) comparison (~4 real leads each on `astra@medium` and `sol@high`), then keep only the stronger/more efficient OpenAI route (or neither if Codex quota is better reserved for reviews).
5. **Fix review may approve a small fix on `risk=high` (Choice 3: Option 3A accepted).**
   - For `risk=high` only — and only after confirming the effective whole-change risk from the original base is still `high` (not raised to `critical` or `security` by changed files, since `FOLLOW-UP:` bypasses Git evidence inspection) — the same premium reviewer (`FOLLOW-UP:`) may give `APPROVE` in a fix review when the fix is small (within the reviewed design, touching only named findings, in an unbroken chain from a full review).
   - If `FOLLOW-UP:` is refused, a replacement reviewer runs a full review from the original base. Larger or design-changing `high`-risk fixes, and all `critical` and `security` changes, still require a fresh-session full review before `APPROVE` (`FIX VERIFIED` if a fix review runs first; a small `critical` or `security` fix may skip straight to that fresh full review).
   - Updated in `AGENTS.md` Section 7, `.agents/routing.md` Section 5, `HOW-TO.md`, and the `sol-loop` and `council` skills.

## Other options

- **Definition and classification:**
  - *Keep the broad category list and rely on ad-hoc chat reminders:* does not scale across new threads and sister projects, and keeps pushing uncertain coordinators to `high`.
  - *Classify risk solely by file path in `tools/t3-quota-mcp/route_review.go`:* catches sensitive config/rule files at review time, but cannot tell lock-screen text (`normal`) from a deadlock-prone lock (`high`), and does not run before a lead starts.
  - *Drop the `high` tier altogether:* removes the middle tier needed for hard-to-undo concurrency, permission, and agent-rule changes that do not require a second opinion.
- **Choice 1 (high-risk lead routing):**
  - *Option 1B (keep `hard-lead` mandatory for all `risk=high`):* keeps spending premium quota on building `high`-risk work even with a mandatory premium independent review.
  - *Option 1C (separate `lead_risk=` and `review_risk=` fields):* adds syntax and cognitive overhead in every brief, parser, and `AGENTS.md` (tight against the 24,000-byte cap).
- **Choice 2 (`sol@high` in `lead`):**
  - *Option 2B (add `sol@high` permanently now):* commits before real-use data compares weekly quota burn and review rounds against `astra@medium`.
  - *Option 2C (keep `sol@high` out of `lead` and drop the comparison):* either keeps spending Astra quota on standard leads or removes Codex from standard task-lead work without data.
- **Choice 3 (high-risk small fix reviews):**
  - *Option 3B (keep fresh full review mandatory for every `risk=high` fix commit):* spends an extra full premium review whenever a `high`-risk PR needs even a small follow-up fix.

## Consequences

- **Reinstall required:** Reinstall `t3-quota-mcp` (`make -C tools/t3-quota-mcp install`) and restart T3 Code to activate `lead; risk=high` -> `lead` and provisional `sol@high` in `lead`.
- **Quota and risk trade-offs:** Coordinators have a concrete `normal` vs. `high` test, standard leads handle `high`-risk implementation while premium models still enforce `hard-review`, `sol@high` can be compared directly against `astra@medium` on standard leads, and small `high`-risk review fixes avoid a redundant fresh full review. More implementation mistakes may reach round 1 on `high`-risk tasks, and a defect outside fixed lines on a small `high`-risk fix will not get a second fresh-session pair of eyes; `critical` and `security` keep their full strictness.
- **Exit costs:** Low across all three routing changes — revert the condition in `route.go`, routes in `routes.json`/`routing.md`/`route_policy_test.go`, and doc lines, then reinstall `t3-quota-mcp` and restart T3 Code.
- **Recheck:** After two weeks of use, inspect `routes.log` to check whether `hard-lead` and `hard-review` share dropped and compare ~4 real leads each on `astra@medium` vs. `sol@high`; separately review PR findings and issue history to check whether any missed defects came from borderline `normal` classifications or standard `high`-risk leads.
