# Contributing

Read [AGENTS.md](AGENTS.md) and the [decisions](docs/adr/README.md) first.

1. Run `make setup` once. It turns on the Git hooks:
   - `pre-commit` checks the content staged in the index;
   - `commit-msg` checks the subject and the whole message;
   - `pre-push` checks every outgoing commit and runs `make check`.
2. Work on a branch, never on `main`. Before committing, set your
   [GitHub noreply address](https://docs.github.com/en/account-and-profile/how-tos/email-preferences/setting-your-commit-email-address)
   for this clone. Keep personal addresses out of commit messages and trailers too.
3. Run `make check`. It needs Python 3.11 or newer, Go 1.26, and make, and it checks:
   - links between the documents;
   - private data, such as home folders, email addresses, IP addresses,
     tokens, and your own user name;
   - shared files that the hooks of other projects would refuse;
   - the logo files;
   - the quota tool (`gofmt`, `go vet`, and its tests).
4. Get a review of the exact commit before a push, as [AGENTS.md](AGENTS.md#7-review) describes.

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/),
for example `fix: keep the weekly limit when a reading is incomplete`.

A change to the shared rules reaches other projects only when it is copied there.

## Checks on GitHub

On pull requests and pushes to `main`, [CI](.github/workflows/ci.yml) runs two jobs.
Both become required when `main` is protected.

- **make check** runs the same command as step 3. Keep the local hooks enabled.
  They also check commit messages and outgoing commits.
- **Betterleaks** scans the checked-out files and the full Git history without
  sending credentials to providers. The log hides findings. If the check fails,
  investigate privately and follow [SECURITY.md](SECURITY.md) for a real leak.

[Dependabot](.github/dependabot.yml) proposes monthly updates for GitHub Actions
and the quota tool's Go dependencies. Update the Betterleaks version and checksum
together by hand. See [ADR 0014](docs/adr/0014-public-ci.md) for the sources.

## Before the owner merges

The first push of a new branch checks every reachable commit. An email address
inherited from `main` can block that push even when CI passed. Check author,
committer and co-author addresses and the final message before merging.

For Dependabot, use [Squash and merge](https://docs.github.com/en/pull-requests/reference/pull-request-merges).
Keep the Conventional Commit title and the bot's noreply attribution. Remove
the bot's `Signed-off-by` line with GitHub's support address from the proposed
squash message. A merge commit or rebase keeps the original sign-off in history.
If you cannot produce a clean commit, leave the PR open.
