# Contributing

> **TL;DR:** Small fixes and questions are welcome, and you don't need an AI subscription. Fork the
> project, make your change, run `make check`, and open a pull request. Found only a typo? An issue
> is fine too.

Changing the rules, the routing, or the tool? Then read [AGENTS.md](AGENTS.md) and the
[decisions](docs/adr/README.md) first. For a small fix, the steps below are enough.

**Is the name you log in to your computer with also a word in this project, such as `claude`?** The
checks refuse that name to protect your privacy, so here they would block every commit. Only in this
case, put `LOGNAME=you` in front of the command, as in `LOGNAME=you make check`, and do the same for
`git commit` and `git push`. The checks then no longer look for your user name. Everything else is still checked.

1. Run `make setup` once. It turns on the Git hooks:
   - `pre-commit` checks the content staged in the index;
   - `commit-msg` checks the subject and the whole message;
   - `pre-push` checks every outgoing commit, scans it with Betterleaks, and checks links and private
     data in your files. It does not run the tests, so do step 3 yourself.

   Then run `make install-betterleaks` once (Linux on x64). It downloads the pinned release,
   compares its checksum, and puts the program in `~/.local/bin`, which must be in your
   `PATH`. Without exactly this version, every push is blocked. Run it again when the
   version in `tools/betterleaks.json` changes. On another system, download that version from its
   [release page](https://github.com/betterleaks/betterleaks/releases), compare it with the
   `checksums.txt` there, and put the program in your `PATH` yourself.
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
   Without an AI reviewer, push to your fork and leave "Local review" in the pull request empty. The
   maintainer gets the review.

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

On pull requests and pushes to `main`, [CI](.github/workflows/ci.yml) runs five jobs.
**make check** and **Betterleaks** must pass before a merge.

- **make check** runs the same command as step 3, with all tests. Keep the local hooks enabled.
  They find private data and keys before a push, when it is not too late.
- **Betterleaks** scans the checked-out files and the full Git history without
  sending credentials to providers. The log hides findings. If the check fails,
  investigate privately and follow [SECURITY.md](SECURITY.md) for a real leak.
- **Shell scripts** looks for mistakes with [ShellCheck](https://www.shellcheck.net/). With ShellCheck
  installed, `make check-shell` does the same on your computer.
- **Quota tool on macOS** runs the tests of the quota tool.
- **Quota tool on Windows** only compiles the tool and its tests, and starts it.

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
