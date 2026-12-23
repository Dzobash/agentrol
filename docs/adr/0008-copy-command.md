# 0008: A command that copies the shared files

Status: Accepted (owner, 2026-12-23)

The owner asked for a better way to bring the shared files into other projects. The details below
were left to the coordinator.

## Context

[ADR 0001](0001-name-and-scope.md) says that the shared files are copied by hand. The first copy of
the skills into three projects stopped in all three, for different reasons: a privacy hook took a
port example for a device id, and two projects refuse symlinks and unknown files under `.agents/`.
Each problem was found late, in its own thread.

## Decision

- **`make copy TO=<folder>`** writes the shared files of one commit into a project. It keeps the
  project's Section 9 and its own skills, and removes shared skills that no longer exist.
- **It never overwrites a local change.** Every shared file in the project must match a version from
  the history of this repository. Otherwise the command stops before it writes anything.
- **`.claude/skills/` holds links or exact copies,** as the project's checks need. The command finds
  out from the project, and asks only the first time.
- **`make copy-try TO=<folder>`** does the same in a temporary clone and runs that project's
  `make check` there. It is meant for use before a change to the shared files is merged.
- **The project records its version** in `.agents/skills/shared.json`.
- The command never commits or pushes, and refuses to write on `main`.

## Other options

- **A Git submodule or subtree:** no own tool, but `AGENTS.md` is only partly shared, and a private
  submodule does not work in a public project.
- **An agent copies by hand each time:** nothing to maintain, but slow, and each agent does it a
  little differently.
- **A GitHub Action that opens the PRs:** the most comfortable, but it needs write access to every
  project.

## Consequences

- The owner or an agent still starts the copy, and each project still reviews its own PR.
- A project that needs a different shared rule has to change it here first.
- `make copy-try` runs the other project's checks on this computer, so use it only for your own
  projects. It brings along that project's `.tools/` folder, because scanners there are not in Git.
