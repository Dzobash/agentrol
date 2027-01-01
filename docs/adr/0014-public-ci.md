# 0014: Checks and dependency updates before going public

Status: Accepted by the owner on 2026-12-24

Note (2027-01-02): the repository is public. [ADR 0023](0023-github-settings-after-going-public.md) records
the settings that were pending here.

## Context

Contributors can open a pull request without installing our hooks. A secret added
and then deleted can survive in Git history even when the current files pass
`make check`. We need checks that work on contributions from strangers.

## Decision

- Run [CI](../../.github/workflows/ci.yml) on pull requests and every push to
  `main`. Cancel superseded runs of the same PR. Use separate GitHub-hosted
  machines, read-only access to contents, no repository secrets and no saved
  checkout credentials. Follow GitHub's [guidance for untrusted code](https://docs.github.com/en/actions/reference/security/secure-use).
- **make check** runs the local gate with Go 1.26 and the
  [Ubuntu 24.04 image's Python](https://github.com/actions/runner-images/blob/main/images/ubuntu/Ubuntu2404-Readme.md)
  (at least 3.11). A shallow checkout suffices here. The hook and copy tests
  create their own repositories, identities and history.
- **Betterleaks** scans the checked-out files and all fetched history, including
  merge patches, commit messages and tag messages. Fetch all branches and tags.
  Keep Git configuration isolated. Use the [built-in rules](https://github.com/betterleaks/betterleaks/blob/v2.0.3/docs/config.md)
  without exceptions, ignore inline allow markers, redact matches and suppress
  details in the log. Leave validation and analysis off so the scanner never
  tests credentials against a provider. See the [scan guide](https://github.com/betterleaks/betterleaks/blob/v2.0.3/docs/scanning.md).
- Group [Dependabot version updates](../../.github/dependabot.yml) monthly by
  ecosystem, with `ci:` for actions and `chore:` for the quota tool's Go module.
  GitHub's [supported ecosystems](https://docs.github.com/en/code-security/reference/supply-chain-security/dependabot-options-reference)
  do not cover the Betterleaks archive URL and checksum in a shell command.
  Check for a release during scheduled local dependency scans and update both
  values together. Repeat the [dependency check](../../.agents/dependencies.md)
  for every update.

The owner accepted [all known gaps](../known-gaps.md), including the manual
`make setup` step, and agreed to publish which [AI subscriptions](../../.agents/routing.md)
are used and the decision in [ADR 0012](0012-more-routes-security-jobs-and-a-mistral-pace.md)
that Mistral may train on what Flash and Nano see. The restrictions on sending
private data and unfixed vulnerabilities still apply.

**Keep the repository private until a new full review after this change merges
says `APPROVE`.** After the switch, enable and verify
[private vulnerability reporting](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/report-privately),
[secret scanning and repository push protection](https://docs.github.com/en/code-security/getting-started/github-security-features).
[Protect main](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches)
and require both job names above. Record the actual settings then. These steps are pending.

### Dependency check on 2026-12-24

The releases below were the latest on the official project pages. None announced
deprecation, end of life, archival, feature completion or a successor. Searches of
[OSV](https://osv.dev/), [CVE records](https://nvd.nist.gov/) and the upstream
advisories found no open advisory affecting these direct pins. This check does
not cover every bundled dependency.

- [Betterleaks](https://github.com/betterleaks/betterleaks)
  [v2.0.3](https://github.com/betterleaks/betterleaks/releases/tag/v2.0.3),
  2026-12-16. The [creator of Gitleaks](https://github.com/github/advisory-database/issues/12684)
  maintains Betterleaks with Aikido's support. Report privately by
  email via the [security policy](https://github.com/betterleaks/betterleaks/security).
  Only the latest release receives security fixes. The immutable release
  [includes signed checksums](https://github.com/betterleaks/betterleaks/blob/v2.0.3/.github/workflows/release.yml).
  CI checks the [Linux x64 archive digest](https://github.com/betterleaks/betterleaks/releases/expanded_assets/v2.0.3)
  `08300905d9c526a19712779ba05084a734ed9fdcc633da72a8ec4a708a6ba2ac`
  before extraction. It relies on the reviewed digest and does not verify the
  signature at runtime. Version 1.10.0 fixed the
  [Git helper issue](https://github.com/betterleaks/betterleaks/security/advisories/GHSA-93cv-92xc-php5)
  by isolating local configuration. The maintainer contested two malware reports
  about macOS npm release candidates. We use the Linux release archive.
- GitHub maintains both actions. GitHub marks both release commits as verified.
  Pin the full commits and report security issues through GitHub's bug bounty.
  - [checkout](https://github.com/actions/checkout)
    [v7.0.1](https://github.com/actions/checkout/releases/tag/v7.0.1), 2026-07-20,
    [`3d3c42e5aac5ba805825da76410c181273ba90b1`](https://github.com/actions/checkout/commit/3d3c42e5aac5ba805825da76410c181273ba90b1).
    Outside contributions are paused. Security and major breakage fixes continue.
    The open [symlink report](https://github.com/actions/checkout/issues/2573)
    concerns a second checkout into a path controlled by the first. Each job
    checks out once. [Security contact and advisories](https://github.com/actions/checkout/security).
  - [setup-go](https://github.com/actions/setup-go)
    [v7.1.0](https://github.com/actions/setup-go/releases/tag/v7.1.0), 2026-11-17,
    [`d8cbb8045d7f43706b9177cceb36c1f91a6644d5`](https://github.com/actions/setup-go/commit/d8cbb8045d7f43706b9177cceb36c1f91a6644d5).
    The release is immutable and includes dependency fixes.
    [Security contact and advisories](https://github.com/actions/setup-go/security).

## Other options

- Use only [GitHub secret scanning](https://docs.github.com/en/code-security/concepts/secret-security/secret-scanning).
  This saves a download and manual updates, but loses an independent rule set
  and a check that can block merging. Switching later means removing the required
  check before removing the job.
- Also run Betterleaks on a hosted schedule. Unchanged history and pinned rules
  would repeat the last scan. A rule update already triggers CI. Add a schedule
  if we need to cover long-lived branches that never open a PR.

## Consequences

Full history costs time as the repository grows. Findings need private investigation.
Check any false alarm against the exact test fixture before considering an exception.
Keep running local hooks and the scheduled local dependency checks.

Dependabot can add a [support address in its sign-off](https://github.com/actions/setup-go/pull/790).
The privacy hook rejects that address on the first push of any new branch that
inherits it. Follow the [merge instructions](../../CONTRIBUTING.md#before-the-owner-merges)
to keep it out of `main` without allowing the address in arbitrary files or messages.
