# 0019: Remove Sol as coordinator, guard settled threads, and adjust Opus and Mistral 5 routes

Status: Accepted by the owner on 2026-12-30

Replaces decision 2 of [ADR 0016](0016-use-every-plan-evenly.md) and updates its routing rows.

## Context

In real use after [ADR 0016](0016-use-every-plan-evenly.md), three routing and lifecycle issues appeared:

1. **Sol as coordinator (#34):** `sol@high` made poor coordinator decisions, including starting a
   new sub-agent inside a thread that was already settled. Removing `sol@high` from `coordinator`
   alone would not stop another coordinator model from making the same mistake.
2. **Opus effort on lighter jobs:** `visual`, `browser`, and `opinion` do not need `opus@medium`
   when `opus@low` is enough and saves Claude quota. `coordinator` stays on `opus@medium` until
   `opus@low` is tested on a real coordinator thread.
3. **Mistral 5 priority:** Mistral Vibe still has spare capacity, and `m5-flash` was already
   first in `build` and `second` (`m5-flash@max`) as well as `explore`, `docs`, and
   `council-extra` (`m5-flash@high`), but `m5-flash@high` still sat behind `helium@xhigh` in
   `research`.

## Decision

1. **Remove `sol@high` from `coordinator` (#34).**
   - `coordinator` keeps only `opus@medium` and `neon@medium` in `tools/t3-quota-mcp/routes.json`,
     `.agents/routing.md`, and `HOW-TO.md`.
   - Do **not** bring back `astra@medium` as a coordinator: no OpenAI model coordinates.
   - Remove the Section 6 exception in `.agents/routing.md` that allowed `sol@high` to perform
     owner-approved external actions when coordinating. Only a premium route from Section 2
     coordinates and performs owner-approved external actions.
   - Sol keeps its other jobs (`review`, `security-verify`, `opinion`, `research`, `news`,
     `translate`), and the `sol-loop` skill does not change.
2. **Block new sub-agents inside already-settled threads (#34).**
   - In `tools/t3-quota-mcp`, both `--start-check --route` and `--start-check` inspect the calling
     thread (`T3CODE_THREAD_ID`) in T3 Code's SQLite state (`orchestration_v2_projection_threads`).
   - If the calling thread is settled (`settledAt` / `settled_at`, `settled: true`, or
     `settledOverride: "settled"`, unless `settledOverride: "active"`), or if `T3CODE_THREAD_ID`
     is supplied and its row or payload cannot be read (fail-closed), starting new work (including
     `delegate_task`, native sub-agent tools, `create_threads`, `t3_thread_launch`,
     `QUOTA-REFRESH`, `JOB:` sends, and non-follow-up sends to idle threads) is refused for every
     model. `STOP` and `FOLLOW-UP:` (or messaging an active running turn in route mode) remain
     allowed so running work can still be stopped or finished.
3. **Switch Opus to `low` in lighter rows.**
   - Add `"low"` to `opus` efforts in `routes.json`, and switch `opus@medium` to `opus@low` in
     `visual`, `browser`, and `opinion` (`council-opinion` with `"high"` still accepts `opus@high`).
   - Keep `coordinator` on `opus@medium` for now.
4. **Put `m5-flash@high` ahead of `helium@xhigh` in `research`.**
   - `research` row order becomes `m5-flash@high` (bounded topics), `helium@xhigh`,
     `deepseek@high` (bounded topics), `grok@medium`, `sonnet@medium`, `sol@high`.

## Other options

- **Bring back `astra@medium` as the OpenAI coordinator:** would keep a third coordinator plan when
  both Claude and Gemini are blocked, but conflicts with keeping Astra off routine work (#26) and
  drains Codex faster. Switching back later is a one-line `routes.json` change.
- **Add only a prose rule against starting sub-agents in settled threads:** easy to ignore under
  long context; enforcing it in the start check blocks every model consistently.
- **Switch `coordinator` to `opus@low` right away:** saves more Claude quota, but risks weaker
  planning and delegation before a real coordinator test confirms it.

## Consequences

- When both `claude` and `antigravity:gemini` are blocked, `choose_route` returns no coordinator
  route and a coordinator stop waits for the first of those two plans to reset.
- Any agent inside a settled thread must ask the owner to unsettle the thread or start a new one
  before starting new sub-agents.
- Reinstall `t3-quota-mcp` (`make -C tools/t3-quota-mcp install`) and restart T3 Code so the
  updated embedded policy and settled-thread guard take effect.
