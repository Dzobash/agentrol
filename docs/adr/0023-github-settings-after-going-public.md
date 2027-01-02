# 0023: GitHub settings after going public

Status: Accepted by the owner on 2027-01-02

Completes the pending steps of [ADR 0014](0014-public-ci.md).

## Context

The repository became public on 2027-01-02. Strangers can now read everything and open pull requests. The
owner wants GitHub to run as many checks as possible, so that less has to run on the owner's computer. GitHub offers
[CodeQL](https://docs.github.com/en/code-security/code-scanning/enabling-code-scanning/configuring-default-setup-for-code-scanning)
without a paid licence only for public repositories.

## Decision

The owner set this on GitHub. It was read back on 2027-01-02.

| Setting | Value |
|---|---|
| Rules for `main` | Nobody can bypass them. A pull request is required, with 0 approvals. No deletion, no force push, linear history |
| Required checks | `make check` and `Betterleaks` |
| Merging | Squash only. GitHub deletes a merged branch |
| Workflow token | Read-only, and it cannot approve pull requests |
| CodeQL | Default setup for Go, Python, and GitHub Actions, also every week. Not a required check |
| Secret scanning and push protection | On |
| Dependabot | Alerts and security updates on, next to the monthly updates in [`dependabot.yml`](../../.github/dependabot.yml) |
| Private vulnerability reporting | On. [SECURITY.md](../../SECURITY.md) names it |
| Wiki | Off |

These features are not on. GitHub's documentation was checked on 2027-01-02 for a public repository of a personal
account without a paid plan
([overview](https://docs.github.com/en/code-security/getting-started/github-security-features),
[what needs a licence](https://docs.github.com/en/get-started/learning-about-github/about-github-advanced-security)).

| Feature | Why it is not on |
|---|---|
| Own patterns for secret scanning, AI-detected secrets, delegated bypass of push protection, own Dependabot triage rules, security overview | Not available: they need a paid licence, which GitHub sells only for Team and Enterprise plans |
| Secret scanning for general patterns, and validity checks | Off, as GitHub set them. The documentation does not clearly say whether a personal account can use them. Betterleaks also looks for general patterns |
| Dependency review on pull requests | Not set up. The documentation disagrees about whether it is free here. Dependabot alerts report known vulnerabilities in the Go modules |
| Approval for every workflow run from a fork | GitHub's default stays: only first-time contributors need approval. The workflow token is read-only and CI uses no secrets |
| Rule that actions must be pinned to a full commit | Off. The workflow already pins them, and a review checks changes to it |
| Releases that cannot be changed | Off. There are no releases |

The scan for private data and keys before a push stays on the computer
([ADR 0015](0015-local-leak-scan.md)). Push protection refuses a push with a key that GitHub recognises, but
the data has already left the computer by then, and anyone who can push can bypass it. GitHub also does not
know the private-data rules in `tools/check.py` or the personal patterns.

## Other options

- **Require CodeQL too:** a finding could then never be merged by mistake, but a false alarm would block that
  pull request until the owner dismisses it. It can be added to the rules later with one click.
- **Require an approval on GitHub:** the owner works alone and cannot approve their own pull request. The local
  review in [AGENTS.md](../../AGENTS.md#7-review) takes its place.

## Consequences

- These settings are not files in this repository, so no check notices a change. Compare them with this
  table when something about the repository changes.
- CodeQL findings are visible only to people with write access. Treat a real one as
  [SECURITY.md](../../SECURITY.md) says.
- Everything in old issues, pull requests, and commits is public now, too.
