# Changelog

This file follows [Keep a Changelog](https://keepachangelog.com/). There is no release yet.

## Unreleased

### Added

- Pre-public human-facing documentation refresh: `README.md` and `tools/t3-quota-mcp/README.md`
  restructured into a human-friendly upper part and a technical lower part, a new
  [benchmark reference](docs/benchmarks.md) and [routing guide](docs/routing-guide.md),
  a "Why this project exists" origin story,
  and `SECURITY.md` polished for public release. `HOW-TO.md` and `docs/known-gaps.md`
  updated to match.

- The quota tool now shows each plan's limits and usage with `status`. Owners can set
  session and weekly floors, change the low-session cap and lift a weekly floor until
  reset. Valid manual Mistral readings also count in dispatch and both start checks
  ([ADR 0022](docs/adr/0022-owner-configurable-quota-controls.md)). Reinstall and restart once for the new tool.
  Further settings changes apply on the next call.

- GitHub Actions runs `make check` and scans files and Git history with Betterleaks.
  Dependabot groups monthly updates for actions and Go dependencies
  ([ADR 0014](docs/adr/0014-public-ci.md)).

- The `pre-push` hook scans outgoing commits with the same Betterleaks release as CI, and blocks
  the push if that release is missing. `make install-betterleaks` installs it after checking
  its checksum ([ADR 0015](docs/adr/0015-local-leak-scan.md)).
- An optional list of personal patterns outside the repository, as rules of Betterleaks or as plain
  lines. Other projects can share the file. The Git hooks and `make check` refuse a match
  without showing it.

- Job routing in `t3-quota-mcp` with a read-only preview, locked start
  bookings, seven-day thread counts, stale-data recovery and local diagnostics
  ([ADR 0011](docs/adr/0011-the-program-chooses-the-route.md)).

- Two security jobs, `security-search` and `security-verify`, with a guide, `security-check`. The program names
  the guide in its answer ([ADR 0012](docs/adr/0012-more-routes-security-jobs-and-a-mistral-pace.md)).
- `t3-quota-mcp mistral` stores the used percent and reset date that the owner reads on Mistral's page. The route
  choice makes a pace from them. Since [ADR 0022](docs/adr/0022-owner-configurable-quota-controls.md), `--start-check`
  without `--route` also uses them.
- `authors=none` in a JOB line, for a change that only a person wrote.

- Shared agent rules (`AGENTS.md`) and model routing (`.agents/routing.md`), based on
  the rules of the sister projects: coordinator and task leads, even use of all plans,
  a reserve of 15% (5 hours) and 10% (week), and reviews that match the risk.
- A guide for the owner with example prompts (`HOW-TO.md`).
- Ten shared skills in `.agents/skills/`, adapted from tstack: a review council and a
  new opinion council of all makers, and "full send" up to a PR that is ready for
  the owner to merge ([ADR 0005](docs/adr/0005-shared-skills.md)).
- Eighteen more skills: `grill-me`, `prototype`, `wizard`, `how`, `wait-what`, and `retro`, and
  guides for hard bugs, accessibility, homelabs, Podman, Kubernetes, OpenTofu, Ansible, Bash,
  GitHub Actions, backups, incidents, and writing rules for agents. The coordinator may suggest a fitting command in one line
  ([ADR 0006](docs/adr/0006-more-skills-and-guides.md)).
- A table in `.agents/routing.md` that tells the coordinator which guides to give to the builder
  and the reviewer of a task.
- `council` uses models from every available maker, with a score from each and up to five rounds.
  `council-opinion` can discuss hard questions in up to five rounds
  ([ADR 0007](docs/adr/0007-bigger-councils.md)).
- The README explains the skills and thanks the people they were adapted from.
- The quota tool `t3-quota-mcp`, with weekly pace, Muse usage, and limits that are
  remembered when a source stops answering.
- Logo, colours, and brand guide.
- `make check`, and Git hooks that look for private data in every commit and push.
- `make check` also refuses a shared file with a device id, or a port example that looks like one,
  because the hooks of the sister projects would block the copy.
- The shared skills also work as copies in `.claude/skills/`, for projects whose checks refuse links.
- `make copy` copies the shared files into another project and keeps the project's own rules and
  skills. `make copy-try` first runs that project's checks in a temporary copy
  ([ADR 0008](docs/adr/0008-copy-command.md)).
- A check that refuses new work on a subscription with too little quota left, before the agent's tool
  call runs. It also covers new tasks for existing threads. `make copy` brings it to other projects
  ([ADR 0009](docs/adr/0009-quota-check-before-a-start.md)).
- The quota check has its own entry for Grok. In live tests the check refused a built-in sub-agent
  of Grok in the terminal, with made-up quota data, and messages to a made-up thread from Codex and
  Mistral Vibe.
- A list of [known gaps](docs/known-gaps.md).
- An investigation of a [Kimi subscription](docs/investigations/kimi-subscription.md), with the
  conclusion not to add one now.

### Changed

- GitHub also checks the shell scripts with ShellCheck, runs the quota tool's tests on macOS, and builds
  and starts the tool on Windows ([ADR 0025](docs/adr/0025-more-checks-on-github.md)).

- A push no longer runs the test suites on your computer. GitHub runs them on every pull request and
  refuses a merge without them. The scans for private data and keys still run before every push
  ([ADR 0024](docs/adr/0024-test-suites-run-on-github.md)).

- The repository is public, so the rule to keep it private is gone from `AGENTS.md`.
  [ADR 0023](docs/adr/0023-github-settings-after-going-public.md) records the GitHub settings.

- The documents that people open start with a short, plain TL;DR. `README.md` shows the setup steps
  earlier, explains the agent rules in plain words, and warns that the quota check also runs in a
  fresh copy. `HOW-TO.md` starts with the one-time setup. `CONTRIBUTING.md` no longer asks for the whole
  rulebook before a small fix, and says what to do when the checks block your user name. `SECURITY.md`
  names only GitHub's private report, and the documents list no longer shows the Kimi investigation.

- Pre-public agent-facing documentation refresh and `AGENTS.md` startup trim (#14):
  - Documented the settled-thread guard, fail-closed `T3CODE_THREAD_ID` rule, and missing/failing-tool
    fallback gap in `.agents/hooks/README.md`
    ([ADR 0019](docs/adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md)).
  - Replaced `.agents/routing.md` Section 7 with a reference to [docs/benchmarks.md](docs/benchmarks.md)
    (avoiding a broken relative link in sister-project copies) and trimmed duplicated task-handover
    and review prose without altering tables or policy phrases.
  - Trimmed `AGENTS.md` from 23,858 to 22,702 bytes via pointer deduplication in the header and
    Sections 2, 3, 5, 6, 8, and 9 (Authority and Sections 1, 4, and 7 untouched, with zero rule loss)
    and clarified that `docs/requirements.md` and `.agents/skills/wrap-up/SKILL.md` are optional
    per-project files.

- Tightened `high` risk definition, safe-part handover, and routing refinements ([ADR 0020](docs/adr/0020-tighter-high-risk-definition.md)). Reinstall the quota tool and restart T3 Code to use it:
  - Tightened `high` risk in `AGENTS.md` Section 7 (agent rules stay at least `high`; otherwise serious damage that is hard to notice or hard to undo, concrete high vs. normal examples, quick test, doubt defaults to `normal`, no whole-task escalation, and plans name the concrete damage for `high` or above), and clarified handing safe parts of `high`-risk and `hard-lead` tasks to `build` or `docs` jobs in `.agents/routing.md` Section 4.
  - `JOB: lead; risk=high` now uses the standard `lead` row while `JOB: review; risk=high` still promotes to `hard-review` (only `critical` and `security` auto-promote `lead` to `hard-lead`; coordinators may still request `JOB: hard-lead` explicitly, and `build` remains refused for `high` or above). Aligned `lead` and `hard-lead` row titles in `routes.json` and `.agents/routing.md`.
  - Added `sol@high` provisionally to `lead` alongside `astra@medium` for the ADR 0016 comparison (~4 real leads each).
  - For `risk=high` only, the same premium reviewer may give `APPROVE` in a fix review for a small fix (within the reviewed design, touching only named findings, in an unbroken chain from a full review); larger `high`-risk fixes and all `critical` and `security` changes still require a fresh-session full review (`AGENTS.md`, `.agents/routing.md`, `HOW-TO.md`, `sol-loop`, `council`).

- Coordinator routing, settled-thread guard, Opus `low` effort, and Mistral 5 research priority ([ADR 0019](docs/adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md)). Reinstall the quota tool and restart T3 Code to use it:
  - Removed `sol@high` from `coordinator` (only `opus@medium` and `neon@medium` coordinate; no OpenAI model coordinates), and removed the Section 6 external-action exception for Sol.
  - Both `--start-check --route` and `--start-check` now refuse starting new sub-agents (including `JOB:` sends and refreshes) from an already-settled thread for every model, while still allowing `STOP` and `FOLLOW-UP:`.
  - Switched `opus@medium` to `opus@low` in `visual`, `browser`, and `opinion` (`coordinator` keeps `opus@medium`).
  - Placed `m5-flash@high` ahead of `helium@xhigh` in `research`.

- The `council` skill now follows the rule for the lead's maker too: it passes `lead=<maker>`, and for high-risk,
  critical, and security changes the approval of that maker does not count as the independent one
  ([ADR 0017](docs/adr/0017-trials-waiting-coordinator-and-lead-maker-reviews.md)).
- Waiting coordinator slots, starts-since-reading ranking penalty, low-risk trials, and lead-maker review rules ([ADR 0017](docs/adr/0017-trials-waiting-coordinator-and-lead-maker-reviews.md)). Reinstall the quota tool and restart T3 Code to use it:
  - A waiting coordinator (an owner-started main thread with no parent thread) no longer takes a slot on its own plan, while leads, other children, and unclear marks still count; `choose_route` previews stay conservative and note when they can differ.
  - Each start on a plan after its current quota reading lowers its compared pace by 2 points (at most 6) for within-group ranking only, without changing groups, blocking a plan, changing the displayed pace, or penalizing Mistral's hand-entered readings.
  - `m5-flash@max` joins `lead` last and `grok@medium` joins `build` after `deepseek@high`, enforced as `risk=low` trials (`lowRiskOnly` in `routes.json`), with trial limits in `.agents/routing.md` Section 6 and Grok commit trailer `Grok 4.7 <noreply@x.ai>`.
  - Review JOB lines accept `lead=<maker>`: for low or normal risk, the lead's maker (when not in `authors`) is offered only in a new thread when every independent maker is low or below −15 pace (not merely full); high-risk, critical, and security reviews never use the lead's maker or the same-maker exception and wait instead.
  - `HOW-TO.md` documents optional personal auto-compaction settings at 200,000 tokens for Claude and Codex without refusing jobs on long threads.

- Routing, plan selection, and review order updated to use every subscription more evenly ([ADR 0016](docs/adr/0016-use-every-plan-evenly.md)). Reinstall the quota tool and restart T3 Code to use it:
  - `sol@max` is removed everywhere; `sol@high` replaces `astra@medium` in `coordinator` and `opinion` (and may perform owner-approved external actions when coordinating, without becoming a premium route — coordinator and external-action parts superseded by ADR 0019), and stays as the only OpenAI route in `review` and `security-verify` (where `opus@high` joins it).
  - `astra@medium` is provisional in `lead` and joins `opus@medium` and `neon@high` in `hard-lead`; Mistral Vibe and Grok get wider rows and three concurrent slots (removing the opinion-seat special case on Mistral Vibe).
  - The pace band narrows from 10 to 3 points, and the caller's own plan now wins when it is more than 5 points above the best other plan (instead of 10).
  - Task leads hand bounded testable parts to `build` jobs by default when less work than building directly.
  - First full reviews list every finding without stopping at the first blocker, fixes of a round go in one commit, and a small fix on a high-risk, critical, or security change may skip straight to the fresh full review.
  - `routes.log` also records the effort used when a start names one, while still loading older lines without it.

- Mistral 5 Flash is the first Mistral Vibe route for builder jobs, now with `max` effort, because a Vibe update raised
  its coding score. Install the quota tool again and restart T3 Code to use it.

- The owner accepted all [known gaps](docs/known-gaps.md) on 2026-12-24.
- The tests use their own fixed routes, so `make check` also passes for somebody who lists other plans.
  The README says how to do that, and what is missing with only two plans.
- A job kind without any route in your setup is refused with that reason.
- An old reading that shows a low plan counts until the reset, as the quota tool already did
  ([ADR 0018](docs/adr/0018-review-before-going-public.md)).
- Changes to `tools/copy_shared.py`, the Betterleaks installer, or its pinned version count as critical in a review.
- Copies of the shared files now carry agentrol's own MIT notice.
- A template for pull requests.

- By default, with 40% or less of its 5-hour window left, a plan allows one agent at a time, including reviews.
  Running jobs continue. Refusals explain the limit and show the session reset when known
  ([ADR 0021](docs/adr/0021-low-session-one-slot-cap.md)).
- The route check is switched on: every start needs a JOB line, and the quota tool chooses plan and model. Leads start
  their own reviewers, and nobody reserves plans or writes a `Start:` line. Install the quota tool again before you use
  this version ([ADR 0013](docs/adr/0013-route-check-switched-on.md)).
- Cursor runs two hook entries for one start. They now get one decision and one booking.
- `.agents/routing.md` is shorter, and `sol-loop` lets the quota tool pick the reviewer.
- `choose_route` mentions missing Mistral numbers only for a job that could use Mistral, a refused security check no
  longer mentions a council seat, and the Mistral numbers are written in one step.

- Mistral 5 Flash, Mistral 5 Nano, and Grok may work on private projects. The Public-only tag, its gate, and the
  `scope=` field are gone. Mistral 5 Flash replaces Large 4 in both councils and can give second opinions. It and
  Nano get no security hole that is not fixed yet.
- Job routing: a plan that is low and full now shows its reset time, an unused overflow plan is no longer named as
  skipped, a refresh text with a line break at its end counts, and the page reader says when quota is too low.
- Muse is no longer used, and agents do not start it any more. The quota tool can still read its data.
- `AGENTS.md` is about 30% shorter, and a table at its top says which file to open when. The steps for
  publishing, clean-up, and handoffs are in `.agents/publishing.md`, the dependency check is in
  `.agents/dependencies.md`, and the details of delegation are in `.agents/routing.md`. `make copy`
  brings all of them to other projects
  ([ADR 0010](docs/adr/0010-shorter-agents-file.md)).
- `make check` refuses an `AGENTS.md` that is longer than Gemini reads (24,000 bytes), and `make copy`
  says when another project goes over that. Before this, Gemini missed Sections 8 and 9 of our rules,
  and Codex the last lines.
- A new coordinator that starts early asks the owner to confirm which thread is the old one. Grok needs the owner's word that Privacy Mode is on.
- The quota gate says what counts as a start. Reviewers may start read-only helpers.

### Fixed

- The private-data check no longer gets extremely slow on some long image names. It still accepts and
  refuses the same names.

- Plain Markdown and text documentation in the quota tool and the READMEs in
  `.githooks/` and `.github/` no longer raise review risk on their own.
  The shared `.agents/hooks/README.md` requires high risk like other agent rules.
  Hook scripts, quota tool code and test fixtures still require critical review (#43).

- The wizard template writes saved values to a temporary file first, so an interruption or a full disk
  no longer destroys them. It refuses a file that Git could commit, also behind a link, and always makes
  the file private.
- `make copy` stops if Git ignores a new shared file in the project. Before this, the commit could miss the script of the
  quota check. It also replaces each file in one step, and stops if Git was told to hide changes to a
  shared file.
- A limit that only a route check saw stays in use when its source disappears. The one exception is
  a check during which another program holds the cache the whole time.
- `t3-quota-mcp override <plan>` also works when that plan has only an overflow route for the job.
- A job accepts authors from makers that your setup has no model of, and old data of a plan that you
  removed no longer refuses a follow-up.
- An Antigravity pool without data is listed under unknown quota, as the start check already treats it.
- The quota tool ignores a percentage that is a boolean, NaN, or infinite, refuses a review whose `base` and `head` are the same
  commit, says when the last refresh task ran, and answers an unknown MCP version with its latest one.
- `make check` no longer takes default account names, such as `ubuntu`, for a user name, and finds home folders
  whose name begins with a letter outside ASCII.
