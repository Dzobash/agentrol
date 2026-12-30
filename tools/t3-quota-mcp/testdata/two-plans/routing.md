# The same tables with only Claude and Codex

Made as step 2 of "Use it" in the README says: only the tables and `routes.json` changed. The text below the tables still names routes that are gone.

| Route | `model` | Maker | `Co-Authored-By:` trailer |
|---|---|---|---|
| `opus` | `claude-opus-5-6` | Anthropic | `Claude Opus 5.6 <noreply@anthropic.com>` |
| `sonnet` | `claude-sonnet-5-6` | Anthropic | `Claude Sonnet 5.6 <noreply@anthropic.com>` |
| `haiku` | `claude-haiku-5-5` | Anthropic | `Claude Haiku 5.5 <noreply@anthropic.com>` |
| `astra` | `gpt-6.3-astra` | OpenAI | `GPT-6.3-Astra <noreply@openai.com>` |
| `sol` | `gpt-6.2-sol` | OpenAI | `GPT-6.2-Sol <noreply@openai.com>` |
| `terra` | `gpt-6.1-terra` | OpenAI | `GPT-6.1-Terra <noreply@openai.com>` |

| Plan | Quota target | Routes |
|---|---|---|
| Claude | `claude` | `opus`, `sonnet`, `haiku` |
| Codex | `codex` | `astra`, `sol`, `terra` |

| Kind | Task | Routes |
|---|---|---|
| `coordinator` | Coordinator (main thread) | `opus@medium`, `sol@high` |
| `lead` | Task lead for standard or high-risk work | `astra@medium` (provisional), `sonnet@high` |
| `hard-lead` | Task lead for critical or security work, or when a premium lead is needed | `opus@medium`, `astra@medium` |
| `build` | Builder: bounded code, small fixes, scripts, or tests | `haiku@high` |
| `explore` | Codebase exploration or focused investigation | — |
| `docs` | Technical writing, docs, README | `terra@medium`, `sonnet@medium` |
| `research` | Web or documentation research, long reports | `sonnet@medium`, `sol@high` |
| `news` | Current news or X/social information | `sol@high` with web search |
| `bulk` | Bulk extraction, classification, simple text edits | `haiku@medium` |
| `visual` | Screenshots, UI, diagrams, visual checks | `terra@high`, `opus@medium` |
| `browser` | Browser or computer use | `terra@high`, `opus@medium` |
| `translate` | Non-English text or translation | `sol@high`, `sonnet@medium` |
| `review` | Low-risk or normal main review | `sol@high`, `sonnet@high` |
| `hard-review` | High-risk, critical, or security main review | `astra@high`, `opus@high` |
| `second` | Second opinion | — |
| `security-search` | Security search: find holes or leaks, read-only | — |
| `security-verify` | Security check: try to disprove each finding, read-only | `sol@high`, `opus@high` |

### Choosing a plan

This explains what the tool does. **It first removes** every route in the row that:

1. is on a plan that the quota gate blocks, or whose data is missing or older than 60 minutes;
2. is on a plan that has no free slot, counting the caller (unless the caller is a waiting coordinator, a main thread started by the owner with no parent thread): one on `antigravity:claude-gpt`, three on `mistral-vibe` and `cursor`, and two on the other plans. With 40% or less of its 5-hour window left, a plan has at most one slot, including reviews. Plans without a known session percentage keep their usual limits;
3. for reviews: comes from a maker that wrote any part of the change, or for a security check: did the search; for high-risk, critical, or security reviews, also the maker in `lead=`;
4. may not see security holes, if `risk=security`, or is a low-risk trial route when `risk` is not `low`;
5. is an overflow route (`haiku`), unless nothing else in the row is left.

**Then it chooses** from what is left:

1. It takes the first of these groups that is not empty:
   1. plans with a `weekly_pace` of −15 or higher. The caller's own plan is in this group only if more than 50% of its 5-hour window is left, and its pace is above +20 or more than 5 points above the best other plan here;
   2. the caller's own plan, if its pace is −15 or higher;
   3. plans below −15.
2. Within that group only, each start on a plan after its current quota reading lowers its compared pace by 2 points, at most 6. It finds the highest compared pace in the group; every plan within 3 points of it is a candidate.
3. Among the candidates, it takes the plan with the fewest new threads in the last seven days. If still equal, the row's order decides.

`weekly_pace` is weekly % left minus % of the week left. Positive means quota would go unused, negative means it runs out early. A plan without a pace counts as 0. For Mistral, the owner enters the numbers by hand.

### Councils

| Kind | Council | Seats, one per maker |
|---|---|---|
| `council-core` | Review (`council`), core seats | `opus@high`, `astra@high` |
| `council-extra` | Review (`council`), extra seats | — |
| `opinion` | Opinion (`council-opinion`) | `opus@medium`, `sol@high` |

## Data

`m5-flash` and `m5-nano` also get no security hole that is not fixed yet.
