# Benchmark reference

> **TL;DR:** Test scores that helped choose the models. They're a snapshot and get outdated quickly.

For changing the routing tables, not for daily routing. Checked 2026-12-22, or as noted.
API prices only hint at how fast a subscription drains. See
[`.agents/routing.md`](../.agents/routing.md) for the routing tables themselves.

A name such as `neon@high` is a model's short name and its effort. The
[model catalog](../.agents/routing.md#1-model-catalog) lists every short name.

**[CursorBench 4.1](https://cursor.com/cursorbench)** (score, cost per task):

| Route | Score | Cost | Route | Score | Cost |
|---|---|---|---|---|---|
| `neon@high` | 63.7% | $6.54 | `sonnet@high` | 53.7% | $1.57 |
| `astra@high` | 62.1% | $4.27 | `sol@high` | 53.0% | $1.06 |
| `opus@high` | 61.0% | $3.25 | `sonnet@medium` | 51.1% | $0.92 |
| `opus@medium` | 58.6% | $2.56 | `terra@high` | 46.7% | $0.55 |
| `neon@medium` | 57.7% | $3.07 | `helium@medium` | 45.3% | $0.78 |
| `helium@xhigh` | 57.4% | $2.01 | `grok@medium` | 42.5% | $5.52 |
| `astra@medium` | 56.5% | $1.86 | `haiku@high` / `haiku@medium` | 37.5% / 34.2% | $0.31 / $0.17 |
| `hosted-opus@high` | 54.5% | $3.87 | | | |

The benchmark has no Mistral, GLM, or DeepSeek rows. Small differences may be noise.

**Artificial Analysis Intelligence Index:**

- **v5.1:** Opus 5.6 medium 59 / high 61, Sonnet 5.6 medium 49 / high 54 ([source](https://artificialanalysis.ai/providers/anthropic)). Helium 55 at `xhigh` ([source](https://antigravity.google/blog/gemini-helium-in-google-antigravity/)).
- **v5.1.1** on 2026-12-24 (corrected 2026-12-26):
  - DeepSeek 1017 (our version): 31 at max (40 belongs to version 1214)
  - `m5-flash`: 37 at max
  - `m5-nano`: 34 at max
  - Haiku: 34 at max (we use `high` 26 and `medium` 22)
  - Grok: 34 at `xhigh`
  - Large 4: 24

**Artificial Analysis Coding Agent Index v2.1** on 2026-12-25. Each score includes the agent tool it ran in, so compare them with care:

| Model | Score | Ran in |
|---|---|---|
| Helium `xhigh` | 50 | Antigravity |
| DeepSeek V4.1 Flash 1214 `max`, newer than our 1017 | 49 | DeepSeek's own tool |
| `m5-flash@max` | 47, was 43 | Vibe ([source](https://artificialanalysis.ai/agents/coding-agents/mistral-vibe)) |
| `m5-nano`, effort unknown | 42, was 31 | Vibe, as Mistral reports it |
| Large 4 `high` | 41 | Vibe, probably before its update |
| GLM-5.3 `max` | 40 | OpenCode ([source](https://artificialanalysis.ai/agents/coding-agents/comparisons)) |

Both Mistral 5 scores rose with a Vibe update on 2026-12-24, not with new models ([report](https://i10x.ai/news/mistral-vibe-harness-update-boosts-mistral-5-nano-11-points), also for the rows without a source). No score was found for `m5-flash@high`.

**[Cyber Index v1](https://artificialanalysis.ai/evaluations/artificial-analysis-cyber-index)** on 2026-12-24: DeepSeek and Grok lead in finding holes, the GPT models in judging a finding.

**Recheck** when T3 lists a new model, and at least monthly.
