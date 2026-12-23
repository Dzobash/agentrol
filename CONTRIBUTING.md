# Contributing

Read [AGENTS.md](AGENTS.md) and the [decisions](docs/adr/README.md) first.

1. Run `make setup` once. It turns on the Git hooks:
   - `pre-commit` checks the content staged in the index;
   - `commit-msg` checks the subject and the whole message;
   - `pre-push` checks every outgoing commit and runs `make check`.
2. Work on a branch, never on `main`.
3. Run `make check`. It needs Python 3.11, Go 1.26, and make, and it checks:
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
