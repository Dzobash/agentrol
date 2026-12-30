# Fixed tables for the tests

The tests use this file and `routes.json` next to it, never the real ones. So changing models or plans breaks no test.

| Route | `model` | Maker | `Co-Authored-By:` trailer |
|---|---|---|---|
| `opus` | `claude-opus-5-6` | Anthropic | `Claude Opus 5.6 <noreply@anthropic.com>` |
| `sonnet` | `claude-sonnet-5-6` | Anthropic | `Claude Sonnet 5.6 <noreply@anthropic.com>` |
| `haiku` | `claude-haiku-5-5` | Anthropic | `Claude Haiku 5.5 <noreply@anthropic.com>` |
| `astra` | `gpt-6.3-astra` | OpenAI | `GPT-6.3-Astra <noreply@openai.com>` |
| `sol` | `gpt-6.2-sol` | OpenAI | `GPT-6.2-Sol <noreply@openai.com>` |
| `terra` | `gpt-6.1-terra` | OpenAI | `GPT-6.1-Terra <noreply@openai.com>` |
| `neon` | `gemini-4-neon` | Google | `Gemini 4 Neon <noreply@google.com>` |
| `helium` | `gemini-helium` | Google | `Gemini Helium <noreply@google.com>` |
| `hosted-opus` | `claude-opus-5-5` | Anthropic | `Claude Opus 5.5 <noreply@anthropic.com>` |
| `large4` | `mistral-large-4-0` | Mistral | `Mistral Large 4 <noreply@mistral.ai>` |
| `glm` | `zai-glm-5-3` | Z.ai | `GLM-5.3 <noreply@z.ai>` |
| `glm-flash` | `zai-glm-5-3-flash` | Z.ai | `GLM-5.3-Flash <noreply@z.ai>` |
| `deepseek` | `deepseek-v4-1-flash-1017` | DeepSeek | `DeepSeek V4.1 Flash <noreply@deepseek.com>` |
| `m5-flash` | `mistral-5-0-flash` | Mistral | `Mistral 5 Flash <noreply@mistral.ai>` |
| `m5-nano` | `mistral-5-0-nano` | Mistral | `Mistral 5 Nano <noreply@mistral.ai>` |
| `grok` (trial) | `grok-4.7` | xAI | `Grok 4.7 <noreply@x.ai>` |

| Plan | Quota target | Routes |
|---|---|---|
| Claude | `claude` | `opus`, `sonnet`, `haiku` |
| Codex | `codex` | `astra`, `sol`, `terra` |
| Antigravity, Gemini pool | `antigravity:gemini` | `neon`, `helium` |
| Antigravity, Claude and GPT pool | `antigravity:claude-gpt` | `hosted-opus` |
| Mistral Vibe | `mistral-vibe` | `large4`, `glm`, `glm-flash`, `deepseek`, `m5-flash`, `m5-nano` |
| Grok | `cursor` | `grok` |

| Kind | Task | Routes |
|---|---|---|
| `coordinator` | Coordinator (main thread) | `opus@medium`, `neon@medium` |
| `lead` | Task lead for standard or high-risk work | `astra@medium` (provisional), `sol@high` (provisional), `sonnet@high`, `helium@xhigh`, `m5-flash@max` (low-risk trial) |
| `hard-lead` | Task lead for critical or security work, or when a premium lead is needed | `opus@medium`, `astra@medium`, `neon@high` |
| `build` | Builder: bounded code, small fixes, scripts, or tests | `m5-flash@max`, `glm@high`, `deepseek@high`, `grok@medium` (low-risk trial), `helium@medium`, `haiku@high` |
| `explore` | Codebase exploration or focused investigation | `m5-flash@high`, `deepseek@high`, `grok@medium`, `helium@medium` |
| `docs` | Technical writing, docs, README | `m5-flash@high`, `large4@medium`, `terra@medium`, `sonnet@medium` |
| `research` | Web or documentation research, long reports | `m5-flash@high` (bounded topics), `helium@xhigh`, `deepseek@high` (bounded topics), `grok@medium`, `sonnet@medium`, `sol@high` |
| `news` | Current news or X/social information | `grok@medium`, `sol@high` with web search |
| `bulk` | Bulk extraction, classification, simple text edits | `m5-nano@low`, `glm-flash@low`, `haiku@medium` |
| `visual` | Screenshots, UI, diagrams, visual checks | `terra@high`, `opus@low`, `glm-flash@high` for documents and charts |
| `browser` | Browser or computer use | `terra@high`, `opus@low` |
| `translate` | Non-English text or translation | `large4@high`, `sol@high`, `sonnet@medium` |
| `review` | Low-risk or normal main review | `sol@high`, `helium@xhigh`, `sonnet@high` |
| `hard-review` | High-risk, critical, or security main review | `astra@high`, `neon@high`, `opus@high` |
| `second` | Second opinion | `m5-flash@max`, `glm@high`, `deepseek@high`, `grok@medium` |
| `security-search` | Security search: find holes or leaks, read-only | `deepseek@high`, `grok@medium` |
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
| `council-core` | Review (`council`), core seats | `opus@high`, `astra@high`, `neon@high` |
| `council-extra` | Review (`council`), extra seats | `m5-flash@high`, `glm@high`, `deepseek@high`, `grok@medium` |
| `opinion` | Opinion (`council-opinion`) | `opus@low`, `sol@high`, `neon@medium`, `m5-flash@high`, `glm@high`, `deepseek@high`, `grok@medium` |

## Data

`m5-flash` and `m5-nano` also get no security hole that is not fixed yet.
