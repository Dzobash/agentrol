# 0011: The program chooses the route

Status: Proposed

## Context

Coordinators repeatedly picked their own subscription, fixed a reviewer too early, or
assigned long work to a small pool. A quota check alone let those starts through.
An old reading also blocked a finished report. The owner asked for one program that
can explain and enforce a choice. The shared hook still uses [ADR 0009](0009-quota-check-before-a-start.md).

## Decision

Proposed for confirmation before enabling the check in this project:

- Embed [one policy](../../tools/t3-quota-mcp/routes.json) in the program.
  Compare its models, jobs and council seats with the [shared tables](../../.agents/routing.md)
  in `make check`. The one deliberate difference removes `hosted-opus@high` from
  standard leads. The pool is too small for long jobs. Its one slot remains available
  as a low or normal risk substitute for a missing Opus core seat.
- A [JOB line](../../tools/t3-quota-mcp/README.md#opt-in-routing) describes the work.
  Use the same function for a preview and a fresh decision at launch. Any listed
  model and effort on the winning plan can run. Choose anew for each review.
  Require a different maker, even for retries. Promote risky leads and main reviews
  to the hard rows. Refuse other high-risk work outside the review and lead rows.
  A council asks for each named seat separately. Its seat determines the route.
- Use seven rolling days of agent starts across this computer. The week matches
  a quota window, survives a coordinator restart and counts competing projects.
  This differs from counting tasks assigned by one coordinator. Count approved
  starts, plus first runs of agent-created threads without a matching approval.
  Owner threads contribute to running load only. Count at least one running caller.
  A plan gets two slots, the small Claude and GPT pool gets one. A third Vibe
  opinion seat requires two identifiable opinion seats and no other work there.
- Under a Unix file lock, check and book each member of a batch in order.
  Refuse route enforcement on systems with only an in-process lock. A refusal
  cancels the batch. Keep each booking for three minutes or until a corresponding
  run appears. T3 assigns IDs later. Pair by plan, model, new or existing thread
  and time in order, once per approval. A launch that fails after approval still
  counts in rotation. A clock more than a minute ahead makes readings suspect.
- A plain `STOP` goes through. A running thread can receive a report. An idle
  thread, a queued turn or a restart needs a checked JOB or a logged
  `FOLLOW-UP: <existing task>`. A new context needs a JOB. Old or missing quota
  alone never blocks a message. The low-quota exception in ADR 0009 still requires
  a follow-up and no free takeover plan. Someone can disguise work as steering
  or a follow-up. The prefix records a claim and grants no model switch.
- Give native helpers no exception. The hook cannot reliably verify their
  inherited model, effort, number or read-only scope. Even small helpers must
  use an explicit T3 target. Opaque workflows and scheduled starts without a
  checkable job and target wait for a supported path.
- Let the owner choose one otherwise eligible plan for 15 minutes. A new grant
  replaces the previous one. Only an approved start consumes it. Keep the limits,
  capacity, maker, scope, model and risk checks. Agents must never grant it.
  A shell running as the same user can do so. The grant and use are logged,
  and that log cannot establish who typed the command.

## Other options

- Keep rotation in each coordinator. This costs no storage but loses the count
  on restart and cannot serialize competing starts. Removing the optional flag
  restores the present behaviour.
- Require an exact launch ID from T3 before booking. This would improve matching
  but needs a change across tools. The history reader can use such IDs later
  without changing the JOB line.
- Allow a native helper by its description. This costs less for small questions
  but also lets a full review use the caller's plan. Revisit when a tool supplies
  verifiable restrictions.

## Consequences

- No changes to hook entries or project settings in this step. Replay mistakes
  with synthetic data, then test each tool with owner approval before switching
  on routing here. Confirm the live model options, caller pool, run completion
  and creator fields. A schema check alone cannot verify the values in JSON.
- Treat unmatched first runs as a warning. A missing hook, a legacy project,
  late launches, model changes and simultaneous identical jobs can all affect
  matching. Work done inside a thread, native launches outside the hook and
  new tasks hidden in messages cannot reliably be detected. Logging is local,
  append-only by convention, and fails closed on a broken log. A hung or
  unwritable log can also prevent recording a refusal.
- For reviews, combine declared makers with known trailer addresses in the
  commit range. Check changed names including both sides of renames. Raise
  risk for rules, permissions and CI, and to critical for hooks, quota and
  scanner paths. Paths are a conservative hint. Missing commits or unrecognised
  trailers leave only the stated makers. Never log text, paths or commit IDs.
  Public access and owner approval remain declarations the agent must verify.
- Claude logs supply token counts. Only T3's usage-limit cache supplies Claude
  quota windows. A tiny task does not request that cache update. Keep direct
  requests disabled. Test opening Usage → Limits in T3 and checking the reading
  age again. Until a fresh reading appears, use another eligible plan. The
  optional mode has no free-standing refresh task exception.
- Compare executable fingerprints at each MCP tool answer. A mismatch warrants
  checking both copies and restarting T3 Code, even if file dates were preserved.
  A server predating this feature cannot report its own replacement.
