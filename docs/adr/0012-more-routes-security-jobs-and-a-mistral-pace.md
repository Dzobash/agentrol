# 0012: More routes, security jobs, and a pace for Mistral

Status: Accepted by the owner on 2026-12-24

Changes the data scope and the council seats of [ADR 0011](0011-the-program-chooses-the-route.md).
Changed in part by [ADR 0016](0016-use-every-plan-evenly.md): `security-verify` now uses `sol@high` and `opus@high`,
`opinion` uses `sol@high` instead of `astra@medium`, and `second` puts `m5-flash@max` first without `large4@high`.
Changed in part by [ADR 0017](0017-trials-waiting-coordinator-and-lead-maker-reviews.md): `m5-flash@max` joins `lead`
and `grok@medium` joins `build` as `risk=low` trials, and Grok has commit trailer `Grok 4.7 <noreply@x.ai>`.

## Context

The Public-only gate kept three routes out of private projects. No row covered the search for security holes. Mistral reports no quota, so its pace was always 0.

## Decision

**Routes.** Mistral 5 Flash, Mistral 5 Nano and Grok may work on private projects. The owner accepts that Mistral may
train on what the first two see, and has confirmed that Grok's account has Privacy Mode on and training off. Remove
the Public-only tag, its gate and `scope=`. Secrets and permanent personal or customer data still go to no cloud model.
Flash and Nano get no security hole that is not fixed yet, so the program leaves them out of every job with
`risk=security`. Flash replaces Large 4 in both councils and can give second opinions.

**Security jobs.** `security-search` uses DeepSeek and Grok, `security-verify` uses GPT Astra and Sol. The makers that
searched are excluded from the check, without a same-maker exception. A fix is a `hard-lead` job with `risk=security`.
The scores are from the [Cyber Index v1](https://artificialanalysis.ai/evaluations/artificial-analysis-cyber-index), read on
2026-12-24:

| | DeepSeek V4.1 Flash | Grok 4.7 | GPT-6.2 Astra | GPT-6.2 Sol | Opus 5.5 | Mistral 5 Flash |
|---|---|---|---|---|---|---|
| Finding and patching holes (CWE-Bench) | 69 | 68 | 66 | 62 | 58 | not recorded |
| Judging if a finding is real (Deepsec) | 25 | 27 | 56 | 52 | 27 | 45 |

Flash and Nano also search well, but may not see open holes. The good finders are poor judges, so the two jobs need different models. Astra 6.3, Opus 5.6 and Gemini Neon are not
listed. We assume that Astra 6.3 is at least as good as 6.2.

**Mistral.** The owner enters the used percent and the reset date by hand. Only the route choice uses them. An entry that
is missing, older than 7 days or past its reset date counts as pace 0 and never blocks.

## Other options

- Keep the gate for Flash and Nano only: every launch would still need the long check of what a route can reach.
- Read Mistral's page automatically: this needs a login, and breaks when the page changes.

## Consequences

- Worktrees share all Git branches. A Flash or Nano job could reach a branch with an unfixed hole, although nobody
  points it there. The rule covers what an agent hands them, not everything they could reach.
- Both `security-verify` routes are on Codex, so a check waits when Codex is low or full.
- Look at this again if Mistral or Grok changes its data terms, Privacy Mode is turned off, the index lists the newer
  models, or Mistral reports its quota.
