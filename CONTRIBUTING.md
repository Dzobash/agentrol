# Contributing

Read [AGENTS.md](AGENTS.md) and the [decisions](docs/adr/README.md) first.

1. Run `make setup` once. It turns on the Git hooks:
   - `pre-commit` checks the content staged in the index;
   - `commit-msg` checks the subject and the whole message;
   - `pre-push` checks every outgoing commit, scans it with Betterleaks, and runs `make check`.

   Then run `make install-betterleaks` once (Linux on x64). It downloads the pinned release,
   compares its checksum, and puts the program in `~/.local/bin`, which must be in your
   `PATH`. Without exactly this version, every push is blocked. Run it again when the
   version in `tools/betterleaks.json` changes.
2. Work on a branch, never on `main`. Before committing, set your
   [GitHub noreply address](https://docs.github.com/en/account-and-profile/how-tos/email-preferences/setting-your-commit-email-address)
   for this clone. Keep personal addresses out of commit messages and trailers too.
3. Run `make check`. It needs Python 3.11 or newer, Go 1.26, and make, and it checks:
   - links between the documents;
   - private data, such as home folders, email addresses, IP addresses,
     tokens, and your own user name;
   - shared files that the hooks of other projects would refuse;
   - your own [personal patterns](#personal-patterns), if you have a list;
   - the logo files;
   - the quota tool (`gofmt`, `go vet`, and its tests).
4. Get a review of the exact commit before a push, as [AGENTS.md](AGENTS.md#7-review) describes.

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/),
for example `fix: keep the weekly limit when a reading is incomplete`.

A change to the shared rules reaches other projects only when it is copied there.

## If Betterleaks blocks a push

The hook does not say what was found, only that something was. It prints a command that shows
the file and commit without the value. Never add `-v` to it: that would send the key to its provider.

- **A real key:** replace it at its provider. It is not on GitHub yet, so remove it from the
  unpushed commits too, and follow [SECURITY.md](SECURITY.md).
- **In a tag:** the messages of all your local tags are scanned, also of old ones.
- **No finding:** the scan itself failed, and the same command shows the error.

## Personal patterns

The checks cannot guess your real name, private domains, or device names. You can list them in
`~/.config/repository-privacy/personal-patterns.txt` (or under `$XDG_CONFIG_HOME`). Other projects
can use the same file. It has one of two formats.

**Rules of Betterleaks**, in [TOML](https://github.com/betterleaks/betterleaks/blob/v2.0.3/docs/config.md):

```toml
[[rules]]
id = "personal-name-1"
description = "Real name"
regex = '(?i)\bjane[ _-]example\b'
```

- Only `regex` is used here. Everything else in the file is ignored, also what would narrow a rule.
- Without `(?i)`, upper and lower case count.

**Plain lines:**

```text
# One pattern per line. Upper and lower case do not matter.
Jane Example
home.example.org
re:nas-\d+
```

- A normal line matches exactly this text, also inside a longer word. After `re:` comes a
  [regular expression](https://docs.python.org/3/library/re.html#regular-expression-syntax).

For both formats:

- The hooks and `make check` then refuse text files, file names, commit messages, tags, and
  branches with a match. They print only the place and "personal pattern found". They cannot read
  words inside a picture.
- The list must stay outside the repository. Never paste it into an issue or an AI chat.
  Agents never open it.
- Without a list you get a warning, and the other checks still run. Set
  `AGENTROL_REQUIRE_PERSONAL_PATTERNS=1` to block instead. A broken file always blocks:
  invalid TOML, a rule without `regex`, or an expression that Python cannot read or could
  read differently, such as `[[:alpha:]]`.
- A new branch is checked with its whole history. Leave out words that are already public here,
  such as your GitHub name.

`PROJECT_PRIVACY_FILE` names another file for all projects that know this variable. If it is not
set, `AGENTROL_PERSONAL_PATTERNS` does so only here. See [ADR 0015](docs/adr/0015-local-leak-scan.md).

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
by hand, in `tools/betterleaks.json` and `ci.yml` together. `make check` fails if they differ.
See [ADR 0014](docs/adr/0014-public-ci.md) for the sources.

## Before the owner merges

The first push of a new branch checks every reachable commit. An email address
inherited from `main` can block that push even when CI passed. Check author,
committer and co-author addresses and the final message before merging.

For Dependabot, use [Squash and merge](https://docs.github.com/en/pull-requests/reference/pull-request-merges).
Keep the Conventional Commit title and the bot's noreply attribution. Remove
the bot's `Signed-off-by` line with GitHub's support address from the proposed
squash message. A merge commit or rebase keeps the original sign-off in history.
If you cannot produce a clean commit, leave the PR open.

## Update the other projects

These steps are for the coordinator in this repository. `AGENTS.md` Section 9 says when they start, and gives the owner's OK.

1. **Get the merged version:** run `git fetch origin`, and check that the PR is merged and that its merge commit is in `origin/main`. Note the full SHA of `origin/main`. Every project gets this version.
2. **Find the projects:** those in T3 Code that already had an update thread, or that the owner names. Skip a project that is already on this version. If you are not sure about one, ask.
3. **Start one top-level thread per project** (`t3_thread_launch`) on the route that the quota tool names for `JOB: coordinator; risk=high`, in a new worktree and branch from that project's `origin/main`. If an earlier update there is not merged yet, continue that thread with `FOLLOW-UP:`, or have a new thread take over its branch.
4. **Write these points into the brief,** because that project cannot see this file:
   - **Role:** "You are the coordinator for this one task in this project. The owner reads this thread and answers you here." So it may publish, and it starts its own reviewer.
   - **`Approved by the owner:`** quote the "Update threads" line from Section 9, and list what it covers: this branch, one run of `make -C <path of this checkout> copy TO="$PWD" REF=<full SHA>` as the only access to this repository, the changes the project needs, its own setup and checks, commits, and review rounds. After `APPROVE` on the exact commit, also the push, the draft PR, and marking it ready once CI has passed. Say that this is the owner's explicit OK for the steps that the project's own rules gate.
   - **Still needs the owner's OK:** everything else. The owner merges.
   - What changed since the project's last copy, who wrote it (for `authors=`), and whether a hook or its settings changed. That makes the review critical.
   - If the copy stops because the project changed a shared file, or a review finds a problem in a shared file, change nothing there by hand. Report it to the owner, so that it is fixed here first.
5. **Tell the owner** which threads run, with their links.
