# 0004: Quota tool SQLite dependency

Status: Proposed

## Context

`tools/t3-quota-mcp` reads T3 Code's local `statev2.sqlite` database read-only (in `sources_t3.go`) through Go's `database/sql` interface. It needs a SQLite driver without adding external build or runtime requirements.

`tools/t3-quota-mcp/go.mod` currently lists one direct dependency:

- **Module:** `modernc.org/sqlite`
- **Pinned version:** `v1.64.0` (embedding SQLite `3.54.1`)
- **Licence:** BSD-3-Clause for `modernc.org/sqlite`; embedded SQLite is Public Domain; `sqlite-vec` is MIT; transitive components (such as `modernc.org/libc` / `musl`) are listed in the project's `LICENSE-3RD-PARTY.md`.
- **Checked on:** 2026-12-22

Upstream check (from official pages and databases, never model memory):

1. **Deprecation, EOL, or archive notices:** None. Active development and CI live on the canonical GitLab repository (`gitlab.com/cznic/sqlite`), mirrored read-write on GitHub (`github.com/modernc-org/sqlite`). The older `github.com/cznic/sqlite` import path was retired in favour of `modernc.org/sqlite`.
2. **Latest version, date, and release verification:** `v1.64.0` was released on **2026-12-01** and is the latest stable tag as of 2026-12-22 (later `v1.64.1-0.2026...` pseudo-versions exist, with no `v1.64.1` or `v1.65.x` tag). Releases are verified via `tools/t3-quota-mcp/go.sum`, checked by the Go toolchain against `sum.golang.org`:
   - `modernc.org/sqlite v1.64.0`: `h1:xCoLcRc2g33gLkmaRrcsJLitr4TRMQGGb3H4HYs3mbM=`
   - `modernc.org/sqlite v1.64.0/go.mod`: `h1:Jzjh1mt4s0HuQ0KvtB1LIuHiGRmU2D5pgj8dUhW7/SE=`
3. **Open vulnerabilities, security contact, and maintainers:**
   - **OSV / Go vulnerability database:** No direct vulnerability entry exists against the `modernc.org/sqlite` Go module on `osv.dev` or `vuln.go.dev` as of 2026-12-22. (`GO-2026-7006` / `CVE-2026-130008` affects `github.com/StacklokLabs/sqlite-mcp`, not `modernc.org/sqlite`.)
   - **Embedded SQLite `3.54.1`:** **CVE-2026-119586** affects the SQLite **CLI shell `.recover` command** (command injection via attacker-controlled `sqlite_schema.sql`, fixed in SQLite `3.55.0`). The quota tool opens `statev2.sqlite` read-only through `database/sql` and never invokes the SQLite CLI `.recover` command.
   - **Security contact:** Published in `SECURITY.md` (GitHub Private Vulnerability Reporting, GitLab confidential issues, and the GitLab Service Desk address listed there; email omitted here to satisfy the repository privacy check). Target acknowledgment time is 7 days.
   - **Maintainers:** Primarily Jan Mercl (`0xjnml`) under `cznic` / `modernc-org`.

Sources checked on 2026-12-22:

- Canonical repository: <https://gitlab.com/cznic/sqlite>
- Tags: <https://gitlab.com/cznic/sqlite/-/tags>
- Changelog: <https://gitlab.com/cznic/sqlite/-/blob/master/CHANGELOG.md>
- Go module page: <https://pkg.go.dev/modernc.org/sqlite> (version `v1.64.0`)
- Security policy: <https://github.com/modernc-org/sqlite/blob/master/SECURITY.md>
- Vulnerability databases: <https://osv.dev/>, <https://vuln.go.dev/>
- Upstream SQLite CVE record: <https://www.cve.org/CVERecord?id=CVE-2026-119586>

## Decision

Proposed: keep `modernc.org/sqlite v1.64.0` as the single direct dependency of `tools/t3-quota-mcp`, pinned and verified with `go.sum`, and do not change the version here.

## Other options

- **A SQLite driver that needs a C compiler (CGo):** Requires CGo, a C compiler, and `libsqlite3` headers at build time, which makes builds and cross-compilation harder. Switching later is small in Go code (`database/sql`), but adds ongoing toolchain cost.
- **Calling the `sqlite3` CLI program:** Requires `sqlite3` to be installed on the user's machine, varies across OS versions, spawns processes for each query, and adds parsing and CLI-command surface (including dot-commands). Switching later requires replacing the read-only SQLite helpers in `sources_t3.go`.

## Consequences

- Keeps `make check-tool` and builds pure Go with no C compiler or external `sqlite3` binary.
- Carries a transpiled C runtime (`modernc.org/libc v1.80.1` and other indirect modules in `go.sum`), so transitive versions must stay synchronized and locked with `go.sum`.
- `modernc.org/sqlite v1.64.0` embeds SQLite `3.54.1`, which is listed under CVE-2026-119586 for the CLI shell `.recover` command; our Go driver path is not `.recover`, and we should re-evaluate when a `modernc.org/sqlite` release embeds SQLite `3.55.0` or later.
- Revisit this ADR on version updates, any new OSV or Go vulnerability database entry affecting `modernc.org/sqlite` or its transitive modules, or if project policy changes.
