# t3-quota-mcp

> **TL;DR:** This small program shows how much of your AI subscriptions is left, where that is known,
> and helps agents decide where to start new work. It runs only when called, and reads usage data that
> T3 Code and your AI tools already keep on your computer. If that is old, it asks some of those tools
> for fresh numbers.

It covers the AI coding tools ("harnesses") that T3 Code can use
(Claude, Codex, Antigravity, Grok, OpenCode, Mistral Vibe, Cursor, Muse).
The [routing rules](../../.agents/routing.md) use it to decide where a new task may start.

It runs **only on demand**: there is no daemon, no cron job and no polling loop. It has three modes:

| Mode | What it does |
|---|---|
| CLI | Prints a JSON snapshot (or a routing recommendation) and exits |
| MCP (`--mcp`) | For agents. MCP is the usual way to give agents extra tools. JSON-RPC 2.0 server over stdio, with tools `get_provider_quotas`, `recommend_available_providers`, `check_dispatch_eligibility` and `choose_route` |
| Start check (`--start-check`) | Runs before an agent's tool call and refuses a start on a subscription that is too low ([details](#start-check---start-check)). With `--route` it also [chooses the route](#job-routing) |

---

## Requirements

| Need | Version | Why |
|---|---|---|
| Linux or macOS | any recent | `flock` file locking. Windows builds and runs too, but only locks within one process |
| Go toolchain | **≥ 1.26** | Needed only to run from source or to compile. A compiled binary needs nothing |
| Internet (one time) | – | `go` downloads the dependencies into the module cache on the first build |
| `agy` / `codex` / `muse` CLIs | optional | Used for the live quota probes. Without them the tool falls back to local data |

There is **no CGO, no C compiler and no system SQLite**. The only third-party dependency is
[`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite), a pure-Go SQLite. That's
what makes static binaries and cross-compiling a one-liner.

To install Go, follow the [official instructions](https://go.dev/doc/install).

---

## Quick start

**Option A: run it as a script (no build step)**

```bash
./t3-quota-mcp.sh                         # all providers, pretty JSON
./t3-quota-mcp.sh --provider claude
./t3-quota-mcp.sh --recommend --min-remaining 20
./t3-quota-mcp.sh --no-live-probe --compact
./t3-quota-mcp.sh --mcp                   # MCP stdio server

# or plain Go, from this directory:
go run . --recommend
make run ARGS="--provider codex"
```

The launcher uses `bin/t3-quota-mcp` if it exists and is newer than the sources. Otherwise it
runs `go run`. **The first `go run` takes about 30–60s** while the SQLite driver compiles into Go's build
cache. After that, each start takes about 0.3s.

**Option B: compile a binary**

```bash
make build                 # → ./bin/t3-quota-mcp (static, about 7 MB, stripped)
./bin/t3-quota-mcp --help

make install               # → $(go env GOPATH)/bin/t3-quota-mcp
make release               # → ./dist/ for linux/darwin (amd64, arm64) and windows/amd64

# without make:
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/t3-quota-mcp .
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -o t3-quota-mcp-mac .
```

The binary is self-contained, so you can copy it to any machine with the same OS and architecture.

---

## Owner controls

Only the owner may change these settings. Run changes yourself in a terminal.
The tool refuses changes when `T3CODE_THREAD_ID` is nonempty and logs requests in `routes.log`
next to the quota cache. The MCP server can only tighten these controls, never loosen them.

| Command | Effect |
|---|---|
| `t3-quota-mcp status` | One human-readable overview per plan: 5h and weekly remaining % and resets, weekly pace, effective floors and cap with sources, override expiry, running slots and settings path. `Unknown` means missing and `N/A` means unsupported |
| `t3-quota-mcp override weekly <plan>` | Lifts the weekly floor for `<plan>` until its next known weekly reset (for Mistral Vibe, the reset date entered with `t3-quota-mcp mistral`), so its remaining weekly percent can be spent. Never lifts 0% weekly, an active usage-limit lockout, or the 5-hour session floor. `t3-quota-mcp override weekly <plan> clear` removes it immediately |
| `t3-quota-mcp floor <global or plan> <5h or weekly> <pct>` | Sets that soft-stop floor to `<pct>` percent, in [0, 100). `reset` instead of `<pct>` restores inheritance. Setting `global` clears the matching per-plan values |
| `t3-quota-mcp cap <global or plan> <5h%> <max>` | Low-session slot cap: with `<5h>%` or less of the 5-hour window left, at most `<max>` agents run on that plan at once. Use `off` or `reset` in place of both numbers to disable the cap or restore inheritance. The threshold must be above 0 and at most 100. The positive slot count cannot raise the normal limit. Plans without a 5-hour window (such as Cursor and Mistral Vibe) have no cap. Setting `global` clears the matching per-plan values |
| `t3-quota-mcp mistral <used percent> <reset date YYYY-MM-DD>` | Enter the used percent and reset date that Mistral Vibe does not report. `t3-quota-mcp mistral` shows the entry and its age; `t3-quota-mcp mistral clear` removes it |

`t3-quota-mcp override <plan>` is separate: it prefers one otherwise eligible start
on that plan for 15 minutes.

```bash
t3-quota-mcp status
t3-quota-mcp override weekly codex          # spend the rest of codex's week before its reset
t3-quota-mcp override weekly codex clear
t3-quota-mcp floor global weekly 5          # weekly floor 5% for every plan
t3-quota-mcp floor claude 5h 20             # 5-hour floor 20% for Claude only
t3-quota-mcp floor claude 5h reset
t3-quota-mcp cap global 40 1                # the default: at 40% or less, one agent per plan
t3-quota-mcp cap codex 30 2
t3-quota-mcp cap global off
t3-quota-mcp mistral 45 2027-01-15          # 45% used, resets on 2027-01-15 (YYYY-MM-DD, today through 31 days ahead)
```

A plan inherits the global value, then the built-in default. A global reset clears the matching
plan values too. Granting a weekly override requires a fresh reading and a future reset.
If several weekly windows apply, the first reset ends the override.

Floors, caps and weekly overrides live in one versioned JSON file at
`$XDG_CONFIG_HOME/t3-quota-mcp/settings.json` (fallback `~/.config/t3-quota-mcp/settings.json`),
written atomically with mode 0600 and read fresh on every call, so a change applies without
restarting T3 Code. A malformed file **blocks new starts** until it is fixed.
`t3-quota-mcp doctor` prints the settings file's hash next to the build fingerprints.

## Registering as an MCP server

Run `make install` and point your MCP client at the installed binary:

```json
{
  "mcpServers": {
    "t3-agent-quotas": {
      "command": "/home/you/go/bin/t3-quota-mcp",
      "args": ["--mcp"]
    }
  }
}
```

`make install` puts it into `$(go env GOPATH)/bin`, normally `~/go/bin`. The [quota check](../../.agents/hooks/README.md)
looks for `~/go/bin/t3-quota-mcp` first, and then for `t3-quota-mcp` on your `PATH`. Use the same file for both, so that they
always have the same version and the same routes. Do not register the script launcher: its first slow `go run` compile can
exceed the client's startup timeout.

The server accepts both newline-delimited JSON and `Content-Length` framing, and replies in
the framing each request used.

---

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `--provider X` | `all` | `all`, `antigravity`, `claude`, `codex`, `grok`, `mistral-vibe`, `opencode`, `cursor`, `muse` |
| `--recommend` | off | Output a ranked routing recommendation instead of full snapshots |
| `--min-remaining N` | `15` | Threshold, in remaining %, for `--recommend` |
| `--dispatch` | off | Output the dispatch gate: which providers may start a NEW task (see below) |
| `--session-min N` | Owner floor | Can only raise the 5-hour floor for `--dispatch` |
| `--weekly-min N` | Owner floor | Can only raise the weekly floor for `--dispatch` |
| `--detail` | off | `--dispatch`: include per-target windows |
| `--no-live-probe` | off | Strictly offline (CLI and `--mcp`): never runs `agy`/`codex`/`muse`, even if a request asks for it |
| `--start-check TOOL` | off | Run as a hook before a tool call of `claude`, `codex`, `antigravity`, `vibe`, `cursor`, `grok` or `muse` (see below) |
| `--route` | off | Add [job routing](#job-routing) to `--start-check TOOL` |
| `--compact` | off | Single-line JSON |
| `--mcp` | off | Run the MCP stdio server |
| `--version` | – | Print the version |

Both `-flag` and `--flag` work. The defaults shown are the built-in ones; the owner can change the
floors and the low-session cap with `floor` and `cap` ([Owner controls](#owner-controls)).

## Dispatch gate (`check_dispatch_eligibility` / `--dispatch`)

Answers one question for an orchestrating agent: **may this provider start a NEW task right now?**
It never says anything about running tasks. A task started above the threshold is always allowed to finish.

| Rule | Behaviour |
|---|---|
| 5-hour session window (`window_duration_mins` 300) | new task only if **more than the 5-hour floor** is left (built-in default 15%) |
| Weekly window (`window_duration_mins` 10080) | new task only if **more than the weekly floor** is left (built-in default 10%; an active `override weekly` allows any positive weekly balance for that plan) |
| Both windows | both must pass; a provider without a session window (Grok, Cursor) is checked on weekly only |
| One window missing, the other known | the missing one counts as 100% remaining (nothing used since its reset), so it never blocks |
| Window reset time already passed | counts as 100% remaining (the window has started over), so it never blocks |
| Antigravity | gated per pool: `antigravity:gemini` and `antigravity:claude-gpt` |
| No quota data at all (Mistral Vibe, OpenCode) | listed under `can_start_unknown_quota` (Antigravity: per pool, also when only the other pool has data). Only Mistral Vibe may start like this. For Claude open Usage → Limits. For other stale plans see the refresh rule below |
| T3 Code usage-limit lockout | whole provider blocked until the lockout ends |

The floors are the built-in defaults; the owner can change them per plan or globally with `floor`
([Owner controls](#owner-controls)). Plans without a 5-hour window (such as Cursor and Mistral
Vibe) have no 5h floor and no slot cap; their weekly floor still applies.

The numbers are trusted as shown, without a margin for old data. `stale_data` lists providers with at least one
kept window more than 15 minutes old (or without a known reading time).

Compact output (the MCP tool returns it on a single line):

```json
{"generated_at":"...","thresholds":{"session_min_remaining_percent":15.0,"weekly_min_remaining_percent":10.0},
 "can_start":["codex","grok","cursor","antigravity:claude-gpt","claude"],
 "can_start_unknown_quota":["mistral-vibe","opencode"],
 "weekly_pace":[{"target":"claude","pace":38.0},{"target":"codex","pace":19.9}],
 "blocked":[{"target":"antigravity:gemini","reason":"weekly 8% <= 10% (Weekly)","eligible_again_at":"2026-12-20T21:07:34Z"}],
 "stale_data":["grok"]}
```

`can_start` is sorted best headroom first. `eligible_again_at` is the latest reset among the blocking
windows and any T3 Code lockout, or `null` if one of them has no known end. `detail: true` (CLI `--detail`) adds
per-target windows, the age of the oldest one (`data_age_seconds`), and the rule text.

The MCP server also sends these rules as `instructions` in its `initialize` reply, so clients that
support it show them to every agent that has the tools.

### Start check (`--start-check`)

The agent tools run this before a tool call. It reads the call as JSON from stdin, and answers in the format of
that agent tool. It reads every source again and never uses the cached result. A call that would start work on a target that is blocked, unknown, or whose data is missing or more than 60 minutes
old is refused. A reading that shows a low plan counts until the reset, also when it is older
([ADR 0018](../../docs/adr/0018-review-before-going-public.md)). The thread's subscription comes from `statev2.sqlite`. When `T3CODE_THREAD_ID` is set, both `--start-check` and `--start-check --route` also check that thread's settlement state and refuse new starts if it is already settled or if its state cannot be verified ([ADR 0019](../../docs/adr/0019-remove-sol-coordinator-settled-guard-and-route-updates.md)); `STOP`, `FOLLOW-UP:`, and (in route mode) explicit `mode: "steer"` to a running target remain allowed, and the agent should ask the owner to unsettle the thread or start a new one. It always exits 0 with an
answer, because some agent tools let the call through when a hook fails. Refusals and used
exceptions go to `starts.log` next to the quota cache, without task texts. `refreshes.json` there makes
sure that a target gets only one refresh task in 10 minutes. See
[ADR 0009](../../docs/adr/0009-quota-check-before-a-start.md) and the [setup](../../.agents/hooks/README.md).

### Job routing

`--start-check TOOL --route` also chooses plan and model, on Unix
([ADR 0011](../../docs/adr/0011-the-program-chooses-the-route.md)). The [shared hook](../../.agents/hooks/README.md) uses it since
[ADR 0013](../../docs/adr/0013-route-check-switched-on.md). It has an eight-second deadline. If two hook entries send the same tool call
of the same conversation, both with their IDs, within 30 seconds, the second gets the first answer again, and nothing is booked twice (except that a cached approval is still rechecked against the caller's current settlement state).

Preview with `choose_route` using `{"caller":"codex","job":"JOB: review; risk=normal; authors=OpenAI"}`.
Put the same JOB line first in the task. Use a returned `providerInstanceId` (`instanceId` in `modelSelection`),
`model` and `options` with the given key and effort. The preview books nothing, uses stated authors, and does not
know the calling thread (so it counts the caller's own slot on the safe side; a waiting coordinator may have one more
slot on its own plan at the actual start check). The hook checks again, including available commits in the current
repository and the calling thread (`T3CODE_THREAD_ID`).

With 40% or less of its 5-hour window left, a plan allows one agent at a time, including reviews
(built-in default; the owner can change the threshold and the maximum with `cap`, see
[Owner controls](#owner-controls)). A waiting coordinator still takes no slot on its own plan.
Running jobs continue. The quota gate (15% session, 10% weekly by default), weekly pace and plans
without a known session percentage are unchanged. A refusal explains the limit and gives the
session reset time when known.

```text
JOB: <kind>; risk=<low|normal|high|critical|security>
JOB: lead; risk=normal
JOB: review; risk=high; authors=Anthropic,Google; lead=Anthropic; base=abcdef1; head=abcdef2
JOB: opinion; risk=low; seat=glm
```

See [kinds and seats](routes.json). `review` at `high`, `critical`, or `security` risk uses `hard-review`; `lead` uses `hard-lead` for `critical` or `security` risk and stays on `lead` for `high` risk (request `JOB: hard-lead` explicitly when a premium lead is needed; [ADR 0020](../../docs/adr/0020-tighter-high-risk-definition.md)). A kind without a route in your setup is refused with that reason. Councils need a seat. Reviews need `authors`, or `authors=none` if only a person
wrote the change, and accept optional `lead=<maker>` ([ADR 0017](../../docs/adr/0017-trials-waiting-coordinator-and-lead-maker-reviews.md)):
for low or normal risk, the lead's maker (when not in `authors`) is offered only in a new thread when every other maker's
plan is too low or below −15 pace (never when merely full); for high, critical, or security risk, neither the lead's maker
nor the same-maker exception is offered. `lowRiskOnly` routes (`m5-flash@max` in `lead`, `grok@medium` in `build`) are
offered only for `risk=low`. Each start on a plan after its current quota reading lowers its compared pace by 2 points
(at most 6) for within-group ranking only, skipping Mistral's hand-entered numbers and unknown reading times.
`security-verify` needs `authors` too: there they are the makers that did the search. The answer for both
security jobs names the guide `.agents/skills/security-check/SKILL.md`. A project without that file can still start them.
Use `FOLLOW-UP: <task>` for continuation on an idle thread with previous work on the same plan.
Send `STOP` alone. Use explicit T3 targets for helpers, except Claude's `web-fetch`. Ask the owner about schedules.

With missing or old readings use another fresh plan. For Claude open Usage → Limits in T3 and check again.
Otherwise send one new agent on the plan's smallest listed model exactly
`QUOTA-REFRESH: Reply with OK only. Do nothing else.` at most once in ten minutes, then recheck.

- `t3-quota-mcp starts` prints seven-day counts and up to 20 recent decisions.
- `t3-quota-mcp doctor` reports skipped log entries, skipped run rows and build fingerprints. Compare with `route_health` from
  `choose_route`, align different builds and restart T3 Code.
- **Owner only. Agents must never run `t3-quota-mcp override PLAN`.** One otherwise eligible start for 15 minutes.
  A shell cannot distinguish an agent from the owner. Grants and uses appear in `routes.log` next to the cache.
  The log keeps fingerprints, decisions, and the model and effort used when a start names one, without task text, titles or paths ([ADR 0016](../../docs/adr/0016-use-every-plan-evenly.md)). It is not automatically trimmed.

### Mistral numbers

Mistral Vibe reports no quota. The owner reads two numbers on Mistral's page and enters them now and then
(see [Owner controls](#owner-controls) for the `mistral` command). They stay on this computer, in `mistral.json`
next to the quota cache. Dispatch and both start checks use them
([ADR 0022](../../docs/adr/0022-owner-configurable-quota-controls.md)). The pace is % left minus % of the month
left, counted as 30 days up to the end of the reset date. At or below the weekly floor the plan counts as low. An entry that is
missing, older than 7 days or past its reset date changes nothing: pace 0, with usage-limit lockouts still enforced. `choose_route` then says so
if the job could use Mistral.

### Weekly pace

`weekly_pace` lists the targets that can start, best first. The number is **weekly % left minus % of
the week left**:

| Pace | Meaning | Example |
|---|---|---|
| `+38` | quota will go unused: prefer this plan | 62% left, 24% of the week left |
| `0` | on track to run out exactly at the reset | 50% left, 50% of the week left |
| `-20` | will run out before the reset: spare this plan | 30% left, 50% of the week left |

Pace is advice and never blocks a target. Targets without a known weekly reset have no entry.

Try it: `./t3-quota-mcp.sh --dispatch` or `./t3-quota-mcp.sh --dispatch --detail --provider antigravity`.

---

## Where data comes from

1. **T3 Code caches**, `~/.t3/caches/*.json`. Only `usageLimits` and `installed`/`enabled` are
   decoded. The `auth` block is never materialized, and `acp-auth-*.json` files are never opened.
   If several cache files belong to the same provider, their windows are merged by window and time
   while the newest file decides `unavailable` and reset credits.
2. **T3 Code state DB**, `~/.t3/userdata/statev2.sqlite`. Opened read-only. Gives 5-hour turn token
   usage and active `usage_limit` lockouts.
3. **Harness logs**: Codex `~/.codex/sessions/**/rollout-*.jsonl` (also rate limits, tracked per window across files by searching backwards with a time limit), Claude
   `~/.claude/projects/*/*.jsonl` (deduplicated by message id), OpenCode `opencode.db`
   (`session_v2`, read-only), and Mistral Vibe `~/.vibe/logs/**/meta.json`.
   In the Codex logs the tool always takes `primary` as the 5-hour limit and `secondary` as the weekly one. It does not read
   the length (`window_minutes`) there: a limit whose length changes would count twice, and the old reading would block starts.
4. **Live CLI probes**, only when no windows are known or any kept window is more than 15 minutes stale: `agy usage --json`,
   `codex app-server` (`account/rateLimits/read`) and `muse usage`. There is a 5-second timeout, at least 5 minutes between probes, and a
   15-minute backoff after an error.

The results are cached for 60s (except for the dispatch gate over MCP and the start check, which always read again) in `$XDG_CACHE_HOME/t3-quota-mcp/snapshots_v1.json`, protected by `flock`
(written via temp file and rename; if writing fails, a warning goes to stderr and the in-memory result is still returned).
A route check saves only the windows and lockouts that it saw there. It counts no tokens, so it leaves those and the fetch time alone.
If another program holds the cache, the check goes on after 0.2 seconds with what is stored there, and tries for another half second to
save at the end. If the cache is still locked then, this reading is not saved, and only a later check that still finds the source can save it.
An unreadable existing cache returns an error without overwriting it; a corrupt cache is moved aside to
`snapshots_v1.json.corrupt` (replacing any older backup) and returns an error once so the next call starts fresh.
Snapshots written by an older cache format are refreshed first (dropping old notes while keeping known limits and lockouts).
Each limit comes from the newest reading that has it; on equal timestamps, the lower remaining %,
then later reset time (known beats unknown), then id/label order wins (across Codex logs, T3 caches,
earlier readings, and live probes). Independent windows of the same kind (such as Cursor's
`Overall` and `Cursor Models`) stay separate by id, while matching single-limit ids across sources
(`5h`/`five_hour`/`primary`/`session` and `weekly`/`seven_day`/`secondary`, or pool ids like `3p-5h`/`claude-gpt-5h`)
replace each other. A known limit
stays in use when its source stops answering, until newer data arrives or the window starts over (windows without a
reset time or duration expire after 5 hours for session windows, otherwise one week). A reading replaced by a newer
one never comes back even after the newer reading resets or ages out. A known
lockout stays in force until its end, or until T3 Code's database is read completely (no thread scan, NULL, JSON,
trailing-data, or lockout-time errors) and no longer lists it.
Error, probe, and unavailable-reason messages returned to MCP/CLI callers use fixed path-free text;
raw diagnostics go to stderr only.

Environment overrides: `T3_HOME`, `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME`, `OPENCODE_DATA`, `VIBE_HOME`.

## Development

```bash
make test      # go test (includes an end-to-end MCP subprocess test)
make vet       # go vet + gofmt check
make all       # vet + test + build
```

| File | Contents |
|---|---|
| `main.go` | CLI flags and entry point |
| `settings.go`, `status.go` | Owner settings, weekly overrides and status table |
| `settings_test.go` | Synthetic CLI, MCP and hook tests for owner controls |
| `collect.go` | Snapshot assembly, cache, status, recommendation |
| `dispatch.go` | Dispatch gate (`check_dispatch_eligibility`) |
| `startcheck.go` | Start check for the agent tools (`--start-check`) |
| `routes.json`, `route.go` | Policy, JOB parser and chooser |
| `mistral.go` | The numbers the owner enters for Mistral |
| `route_history.go`, `route_hook.go` | Counts, bookings and enforcement |
| `route_review.go`, `route_status.go` | Git evidence, diagnostics and preview |
| `route_test.go`, `route_policy_test.go` | Synthetic start and policy tests |
| `testdata/` | The fixed policy that all tests use instead of `routes.json`, and one with only two plans |
| `sources_t3.go` | T3 caches and `statev2.sqlite`, read-only SQLite helper |
| `sources_harness.go` | Codex, Claude, OpenCode and Vibe local logs |
| `probes.go` | `agy` / `codex` / `muse` one-shot probes |
| `mcp.go` | MCP stdio transport and tool handlers |
| `model.go`, `util.go` | Types, JSON and timestamp helpers |
| `lock_unix.go`, `lock_other.go` | `flock` and the non-Unix fallback |
