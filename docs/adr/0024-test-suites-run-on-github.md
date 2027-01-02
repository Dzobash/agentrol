# 0024: The test suites run on GitHub, not before every push

Status: Accepted by the owner on 2027-01-02

## Context

The `pre-push` hook ran the whole `make check`, so every push waited for all tests on the owner's computer. GitHub
runs the same command on every pull request, and [the rules for `main`](0023-github-settings-after-going-public.md)
refuse a merge until it passes. The owner wants GitHub to do as much of this work as possible.

## Decision

The `pre-push` hook no longer runs the test suites. It still does everything that must happen before data leaves
the computer:

- the check for private data in every outgoing commit, and the Betterleaks scan ([ADR 0015](0015-local-leak-scan.md));
- `tools/check.py` on the files in the working tree. It takes about a second, and also finds broken links.

`make check` stays the gate. Whoever makes a change still runs it once before the review, as
[AGENTS.md](../../AGENTS.md#6-build-dependencies--forge-security) says.

## Other options

- **Keep the full run in the hook.** A failed test shows up before the push, but every push waits, also one that
  changes only a sentence. Going back means one line in `.githooks/pre-push`.
- **Move the scans to GitHub too.** The hook would be gone, but GitHub sees private data only when it has already
  left the computer.

## Consequences

- A failed test can now show up a few minutes after the push, on the pull request.
- GitHub checks a branch only when it has a pull request. Without one, nobody runs the tests after a push.
- If `make check` is ever no longer required on GitHub, put the full run back into the hook.
