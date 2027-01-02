# 0025: Check shell scripts, macOS, and Windows on GitHub

Status: Accepted by the owner on 2027-01-02

## Context

The quota tool is meant to build for macOS and Windows, but only Linux was ever tested. Nothing looked for mistakes in
the shell scripts, although one of them decides whether an agent may start. GitHub's standard machines are
[free for public repositories](https://docs.github.com/en/actions/reference/runners/github-hosted-runners).

## Decision

[CI](../../.github/workflows/ci.yml) gets three more jobs, with the same read-only rights as the others:

| Job | What it does |
|---|---|
| Shell scripts | `make check-shell`: ShellCheck for every `*.sh` file and Git hook, from the level "warning" up |
| Quota tool on macOS | `make check-tool`, so all its tests, on `macos-26` |
| Quota tool on Windows | Compiles the tool and its tests, and starts the tool, on `windows-2025` |

- **Windows runs no tests.** Many of them use `sh` scripts and Unix file modes.
- **ShellCheck comes with the Ubuntu 24.04 machine,** so nothing is downloaded. It is not part of `make check`, because
  then everyone would have to install it.
- **The jobs are not required for a merge yet.** They can be added to the rules for `main` when they have proved
  reliable.

### Dependency check on 2027-01-02

- **[ShellCheck](https://github.com/koalaman/shellcheck):** active, license GPLv3. Latest
  [release](https://github.com/koalaman/shellcheck/releases): v0.12.0 of 2026-12-02. The
  [Ubuntu 24.04 image](https://github.com/actions/runner-images/blob/main/images/ubuntu/Ubuntu2404-Readme.md) has the
  [Ubuntu package 0.9.0-1](https://packages.ubuntu.com/noble/shellcheck), and we use that one.
  - **Maintainer:** Vidar Holen, who also publishes it on [Hackage](https://hackage.haskell.org/package/ShellCheck). Volunteers of
    Ubuntu and Debian maintain the package.
  - **Verification:** `apt` checks the [signature and checksums](https://manpages.ubuntu.com/manpages/noble/man8/apt-secure.8.html)
    of Ubuntu packages. GitHub builds the image, so we trust GitHub for it, as for everything else on that machine.
  - **Known vulnerabilities:** none found for the program itself in its [own advisories](https://github.com/koalaman/shellcheck/security),
    GitHub's advisory database, [Ubuntu](https://ubuntu.com/security/cves?package=shellcheck),
    [Debian](https://security-tracker.debian.org/tracker/source-package/shellcheck), and [OSV](https://osv.dev/list?q=shellcheck).
    The search of NVD did not load, so it was not checked.
  - **Security contact:** the project names none. It only reads our scripts here, on a machine without secrets.
- **[GitHub's machines](https://github.com/actions/runner-images):** `macos-26` and `windows-2025` are fixed names, not
  "latest", and neither is announced as ending. `macos-15` ends in 2027.
- The actions are the same as before, at the same commits.

## Other options

- **Download the newest ShellCheck.** More checks, but one more pinned file to update by hand.
- **Only cross-compile on Linux.** Faster, but nothing would show whether the tool starts on those systems.
- **Make the tests work on Windows.** Worth it when somebody wants to use the tool there.

## Consequences

- A green check does not prove that the tool works with the real AI apps on macOS or Windows.
- A new machine image can bring a new ShellCheck with new warnings.
- When GitHub retires an image, its name in `ci.yml` must change. Dependabot does not do that.
