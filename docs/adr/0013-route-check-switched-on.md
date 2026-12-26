# 0013: The route check is switched on, without reservations

Status: Accepted by the owner on 2026-12-24

Changes the default, the own-plan rule, and the reservations of [ADR 0011](0011-the-program-chooses-the-route.md).
Changed in part by [ADR 0016](0016-use-every-plan-evenly.md): the caller's own plan now joins the first group when its
pace is more than 5 points above the best other plan (instead of 10).

## Context

A live test on 2026-12-24 with Claude, Codex, Gemini, Mistral Vibe, and Grok inside Cursor refused wrong starts and let
right ones through. It also showed that Cursor runs its own hook and Claude's for the same call. One start was then
decided and booked twice, and the second check could refuse what the first had allowed.

## Decision

- **On.** The shared hook runs with `--route`. A quota tool that does not know this option counts as missing, so every
  start is refused.
- **One decision for each call.** The tool stores a digest of the call's ID, conversation, tool, and arguments with its answer. A
  second hook entry with the same digest gets that answer again for 30 seconds, without a booking. Both entries do the
  full check, and neither counts on the other. Without both IDs each decides alone. Claude's entry is
  recognised as run by Cursor from the field `cursor_version` at the top of the input, which arguments cannot reach.
  Its answer keeps Claude's format, which both tools read.
- **Own plan.** The caller's plan also joins the first group if its pace is more than 10 points above the best other plan
  at -15 or higher. More than 50% of its 5-hour window must be left, as before. Example: own plan -1 and best other plan
  -14.9 gives the own plan. Own plan -8 and the other -14 gives the other one.
- **No reservations.** Whoever starts a job gets its route at that moment, also a lead for its reviewer. The owner
  approves jobs, not fixed plans. The hand-written `Start:` line is gone, because the tool keeps a log.
- **Shorter rules.** `routing.md` says how to ask and what to do after a refusal. Provider names, options, and
  allowed efforts are only in `routes.json`.

## Other options

- **Let Claude's entry step aside in Cursor:** smaller, but a start would be unchecked if Cursor's own entry is missing
  or does not match the tool.
- **Treat the same text within a few seconds as one start:** works without an ID, but two real starts with the same
  text would count as one.
- **Keep reservations:** they were often out of date when the reviewer started.

## Consequences

- Every computer needs a quota tool with `--route` before the new hook arrives there. A version from before this
  decision works, but books twice in Cursor.
- The tool cannot see that a provider is down and may keep choosing it. The owner can then prefer another plan for one
  start with `t3-quota-mcp override`.
- Not tested: the route check in Grok's own program, Claude models through Google, and the fix for the double check in
  Cursor itself.
- Look at this again if Cursor stops sending an ID, or if T3 Code gives starts an ID of their own.
