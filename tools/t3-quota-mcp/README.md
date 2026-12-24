# t3-quota-mcp

On-demand quota & usage inspector for the agent harnesses used by T3 Code
(Claude, Codex, Antigravity, Grok, OpenCode, Mistral Vibe, Cursor, Muse).
The [routing rules](../../.agents/routing.md) use it to decide where a new task may start.

It runs **only on demand**: there is no daemon, no cron job and no polling loop. It has three modes:

| Mode | What it does |
|---|---|
| CLI | Prints a JSON snapshot (or a routing recommendation) and exits |
| MCP (`--mcp`) | JSON-RPC 2.0 MCP server over stdio, with tools `get_provider_quotas`, `recommend_available_providers`, `check_dispatch_eligibility` and `choose_route` |
| Start check (`--start-check`) | Runs before an agent's tool call and refuses a start on a subscription that is too low ([details](#start-check---start-check)) |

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

## Option A: run it as a script (no build step)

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

## Option B: compile a binary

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

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `--provider X` | `all` | `all`, `antigravity`, `claude`, `codex`, `grok`, `mistral-vibe`, `opencode`, `cursor`, `muse` |
| `--recommend` | off | Output a ranked routing recommendation instead of full snapshots |
| `--min-remaining N` | `15` | Threshold, in remaining %, for `--recommend` |
| `--dispatch` | off | Output the dispatch gate: which providers may start a NEW task (see below) |
| `--session-min N` | `15` | `--dispatch`: new tasks need more than N % left in the 5-hour session window |
| `--weekly-min N` | `10` | `--dispatch`: new tasks need more than N % left in the weekly window |
| `--detail` | off | `--dispatch`: include per-target windows |
| `--no-live-probe` | off | Strictly offline (CLI and `--mcp`): never runs `agy`/`codex`/`muse`, even if a request asks for it |
| `--start-check TOOL` | off | Run as a hook before a tool call of `claude`, `codex`, `antigravity`, `vibe`, `cursor`, `grok` or `muse` (see below) |
| `--route` | off | Add [job routing](#opt-in-routing) to `--start-check TOOL` |
| `--compact` | off | Single-line JSON |
| `--mcp` | off | Run the MCP stdio server |
| `--version` | – | Print the version |

Both `-flag` and `--flag` work.

## Dispatch gate (`check_dispatch_eligibility` / `--dispatch`)

Answers one question for an orchestrating agent: **may this provider start a NEW task right now?**
It never says anything about running tasks. A task started above the threshold is always allowed to finish.

| Rule | Behaviour |
|---|---|
| 5-hour session window (`window_duration_mins` 300) | new task only if **more than 15%** is left |
| Weekly window (`window_duration_mins` 10080) | new task only if **more than 10%** is left |
| Both windows | both must pass; a provider without a session window (Grok, Cursor) is checked on weekly only |
| Window missing | counts as full (the pool hasn't been used since its reset) |
| Window reset time already passed | counts as full (the window has started over) |
| Antigravity | gated per pool: `antigravity:gemini` and `antigravity:claude-gpt` |
| No quota data at all (Mistral Vibe, OpenCode) | listed under `can_start_unknown_quota` (Antigravity: once per pool). Only Mistral Vibe may start like this. The others first need the tiny refresh task of the start check |
| T3 Code usage-limit lockout | whole provider blocked until the lockout ends |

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
old is refused. The thread's subscription comes from `statev2.sqlite`. It always exits 0 with an
answer, because some agent tools let the call through when a hook fails. Refusals and used
exceptions go to `starts.log` next to the quota cache, without task texts. `refreshes.json` there makes
sure that a target gets only one refresh task in 10 minutes. See
[ADR 0009](../../docs/adr/0009-quota-check-before-a-start.md) and the [setup](../../.agents/hooks/README.md).

### Opt-in routing

Route enforcement requires Unix file locking. The shared script does not use
this mode yet. Without `--route` the existing
quota check still applies. [Proposed ADR 0011](../../docs/adr/0011-the-program-chooses-the-route.md)
explains the choices and limits.

1. Preview with `choose_route`. Pass the caller's exact quota target and the
   first line of the task. This reads local data and books nothing.

   ```json
   {"caller":"codex","job":"JOB: review; risk=normal; authors=OpenAI"}
   ```

2. Put that JOB line first in the actual brief. It is metadata for the check.
   The child follows the brief below it. Use a returned `providerInstanceId`,
   `model` and `options` with the given option name and effort, for example
   `"options":{"effort":"high"}`. For `modelSelection` use `instanceId`.
   The hook checks again. A refusal names the current choice if one is free.

```text
JOB: <kind>; risk=<low|normal|high|critical|security>
JOB: lead; risk=normal
JOB: review; risk=high; authors=Anthropic,Google; base=abcdef1; head=abcdef2
JOB: opinion; risk=low; seat=glm
```

Kinds in [table order](../../.agents/routing.md#3-routing-table) are `coordinator`,
`lead`, `hard-lead`, `build`, `explore`, `docs`, `research`, `news`, `bulk`,
`visual`, `browser`, `translate`, `review`, `hard-review` and `second`.
Council kinds are `council-core`, `council-extra` and `opinion`. Add `seat=<route>`
for one seat at a time. Reviews, including second opinions and both review
council rows, need `authors=` with every maker from the catalog. Supply both
commit IDs when available in the working directory. The check adds makers and
raises risk from Git when it can. An unknown range leaves the declarations in force.

Omit scope for ordinary work. Add `; scope=public` only after verifying all
reachable material, or `; scope=approved:<route>` for the specific owner-approved
route and scope. The [data gate](../../.agents/routing.md#6-hard-rules) still applies.

Use `FOLLOW-UP: <existing task>` for a continuation or report to an idle thread.
Send `STOP` alone to stop. Use an explicit T3 target for helpers too. Native
starts and calls without a verifiable job and target are refused. Route checks
read local sources again without vendor probes and give up after eight seconds.
Claude needs a new T3 usage reading. Opening Usage → Limits and checking the
age again still needs a live test.

#### Owner diagnostics

- `t3-quota-mcp starts` prints seven-day counts and the last 20 decisions.
- `t3-quota-mcp doctor` compares this executable with its on-disk and installed
  copies. Compare with `route_health` in an MCP tool result to check the running
  server. Align different builds and restart T3 Code. A missed-hook warning
  counts agent-created threads without matching route checks, including projects
  still using the old hook. It does not identify a particular agent tool.
- **Owner only. Agents must never run `t3-quota-mcp override PLAN`.**
  This grants one otherwise eligible start on that quota target for 15 minutes.
  A shell cannot distinguish an agent from the owner. The grant and use appear
  in `routes.log` next to the quota cache. This log keeps decisions and
  fingerprints without task text, titles or paths. It is not automatically trimmed.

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

## Registering as an MCP server

Point your MCP client at the binary, or at the script launcher:

```json
{
  "mcpServers": {
    "t3-agent-quotas": {
      "command": "/absolute/path/to/t3_quota_mcp/bin/t3-quota-mcp",
      "args": ["--mcp"]
    }
  }
}
```

Use the **compiled binary** for MCP. If you point the client at the launcher, the first slow `go run`
compile can exceed the client's startup timeout.

The server accepts both newline-delimited JSON and `Content-Length` framing, and replies in
the framing each request used.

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
4. **Live CLI probes**, only when no windows are known or any kept window is more than 15 minutes stale: `agy usage --json`,
   `codex app-server` (`account/rateLimits/read`) and `muse usage`. There is a 5-second timeout, at least 5 minutes between probes, and a
   15-minute backoff after an error.

The results are cached for 60s (except for the dispatch gate over MCP and the start check, which always read again) in `$XDG_CACHE_HOME/t3-quota-mcp/snapshots_v1.json`, protected by `flock`
(written via temp file and rename; if writing fails, a warning goes to stderr and the in-memory result is still returned).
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

Environment overrides: `T3_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME`, `OPENCODE_DATA`, `VIBE_HOME`.

## Development

```bash
make test      # go test (includes an end-to-end MCP subprocess test)
make vet       # go vet + gofmt check
make all       # vet + test + build
```

| File | Contents |
|---|---|
| `main.go` | CLI flags and entry point |
| `collect.go` | Snapshot assembly, cache, status, recommendation |
| `dispatch.go` | Dispatch gate (`check_dispatch_eligibility`) |
| `startcheck.go` | Start check for the agent tools (`--start-check`) |
| `sources_t3.go` | T3 caches and `statev2.sqlite`, read-only SQLite helper |
| `sources_harness.go` | Codex, Claude, OpenCode and Vibe local logs |
| `probes.go` | `agy` / `codex` one-shot probes |
| `mcp.go` | MCP stdio transport and tool handlers |
| `model.go`, `util.go` | Types, JSON and timestamp helpers |
| `lock_unix.go`, `lock_other.go` | `flock` and the non-Unix fallback |
