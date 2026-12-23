#!/usr/bin/env python3
"""Copies the shared agent files into another project. Uses only the standard library.

  copy_shared.py PROJECT                 write the files into the project's working tree
  copy_shared.py PROJECT --try           copy into a temporary clone and run its "make check"
  options: --ref REF (default origin/main), --skills links|copies

It writes only after every check passed, never commits, and never overwrites a shared
file that the project changed itself (ADR 0008).
"""

import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SKILLS = ".agents/skills/"
LINKS = ".claude/skills"
RECORD = SKILLS + "shared.json"
SHARED = ("AGENTS.md", ".agents/routing.md", ".agents/skills")
SECTION_9 = re.compile(rb"^## 9\. ", re.M)


class Stop(Exception):
    """A reason not to copy. Nothing has been written yet."""


def git(repo: Path, *args: str, data: bytes | None = None) -> bytes:
    # Hooks set GIT_DIR and similar, which would point every call at the wrong repository.
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    run = subprocess.run(["git", *args], cwd=repo, env=env, input=data, capture_output=True)
    if run.returncode:
        raise Stop(f"git {args[0]} failed in {repo.name}: {run.stderr.decode(errors='replace').strip()}")
    return run.stdout


def split_agents(data: bytes, where: str) -> tuple[bytes, bytes]:
    """Split AGENTS.md into the shared part and the project's own Section 9."""
    found = list(SECTION_9.finditer(data))
    if len(found) != 1:
        raise Stop(f"AGENTS.md of {where} needs exactly one heading that starts with '## 9. '")
    return data[:found[0].start()], data[found[0].start():]


def blob_id(data: bytes) -> str:
    return hashlib.sha1(b"blob %d\0" % len(data) + data).hexdigest()


class Master:
    """The shared files of one commit, and every version they ever had before it."""

    def __init__(self, root: Path, ref: str):
        self.root = root
        self.commit = git(root, "rev-parse", "--verify", f"{ref}^{{commit}}").decode().strip()
        self.files: dict[str, tuple[bytes, bool]] = {}
        for entry in git(root, "ls-tree", "-r", "-z", self.commit, "--", *SHARED).split(b"\0"):
            if not entry:
                continue
            meta, _, name = entry.partition(b"\t")
            mode, _, sha = meta.decode().split()
            if mode not in ("100644", "100755"):
                raise Stop(f"{name.decode()} is not a regular file in the master copy")
            self.files[name.decode()] = (git(root, "cat-file", "blob", sha), mode == "100755")
        self.agents, _ = split_agents(self.files.pop("AGENTS.md", (b"", False))[0], "the master copy")
        self.known: dict[str, set[str]] = {}
        history = git(root, "-c", "core.quotePath=false", "log", "--full-history", "-m", "--root", "--raw", "--no-abbrev",
                      "--no-renames", "--format=", self.commit, "--", *SHARED).decode()
        for line in history.splitlines():
            meta, _, name = line.partition("\t")
            if name and meta.split()[4] != "D":
                self.known.setdefault(name, set()).add(meta.split()[3])
        self.skills = {n.split("/")[2] for n in self.files if n.startswith(SKILLS) and n.count("/") > 2}
        self.old_skills = {n.split("/")[2] for n in self.known if n.startswith(SKILLS) and n.count("/") > 2}

    def had_agents(self, part: bytes) -> bool:
        for sha in self.known.get("AGENTS.md", ()):
            data = git(self.root, "cat-file", "blob", sha)
            found = SECTION_9.search(data)
            if found and data[:found.start()] == part:
                return True
        return False


def files_below(folder: Path) -> list[Path]:
    """Every file and link below a folder. Links are never followed."""
    found = []
    for base, dirs, names in os.walk(folder):
        found += [Path(base) / n for n in names]
        found += [Path(base) / d for d in dirs if (Path(base) / d).is_symlink()]
    return found


def check_project(project: Path, root: Path) -> None:
    top = Path(git(project, "rev-parse", "--show-toplevel").decode().strip())
    if top.resolve() != project:
        raise Stop("the project path must be the top folder of a Git checkout")
    common = [Path(git(p, "rev-parse", "--path-format=absolute", "--git-common-dir").decode().strip()) for p in (project, root)]
    if common[0].resolve() == common[1].resolve():
        raise Stop("the project is the master copy itself")
    branch = git(project, "branch", "--show-current").decode().strip()
    if branch in ("main", "master"):
        raise Stop(f"the project is on {branch}. Create a branch first")
    for name in ("AGENTS.md", ".agents", ".agents/routing.md", ".agents/skills", ".claude", LINKS):
        if (project / name).is_symlink():
            raise Stop(f"{name} is a link in the project")
    if git(project, "status", "--porcelain", "--untracked-files=all", "--ignored", "--", *SHARED, LINKS).strip():
        raise Stop("the project has uncommitted or ignored files in the shared places")


def find_changes(master: Master, project: Path) -> tuple[list[str], list[Path]]:
    """Return shared files the project changed itself, and old shared files to remove."""
    changed, old = [], []
    routing = project / ".agents/routing.md"
    found = [routing] if routing.exists() else []
    for folder in (SKILLS, LINKS + "/"):
        for skill in master.old_skills:
            place = project / folder / skill
            if place.is_symlink():
                if folder == SKILLS or os.readlink(place) != f"../../{SKILLS}{skill}":
                    changed.append(folder + skill)
                elif skill not in master.skills:
                    old.append(place)
            elif place.is_dir():
                found += files_below(place)
            elif place.exists():
                changed.append(folder + skill)
    found += [p for n in master.known if n.startswith(SKILLS) and n.count("/") == 2 and (p := project / n).is_file()]
    for path in found:
        name = path.relative_to(project).as_posix()
        source = name.replace(LINKS + "/", SKILLS, 1)
        if path.is_symlink() or blob_id(path.read_bytes()) not in master.known.get(source, ()):
            changed.append(name)
        elif source not in master.files:
            old.append(path)
    return sorted(set(changed)), old


def skills_mode(project: Path, master: Master, wanted: str | None) -> str:
    if wanted:
        return wanted
    places = [project / LINKS / skill for skill in master.old_skills]
    if any(p.is_dir() and not p.is_symlink() for p in places):
        return "copies"
    if any(p.is_symlink() for p in places):
        return "links"
    raise Stop("the project has no shared skills yet. Choose --skills links, or copies if its checks refuse links")


def write(path: Path, data: bytes, executable: bool = False) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    path.chmod(0o755 if executable else 0o644)


def copy(master: Master, project: Path, wanted: str | None) -> str:
    """Check everything first, then write. Returns a short report."""
    check_project(project, master.root)
    agents = project / "AGENTS.md"
    if not agents.is_file():
        raise Stop("the project has no AGENTS.md. Copy it by hand once and write its Section 9")
    part, own = split_agents(agents.read_bytes(), "the project")
    changed, old = find_changes(master, project)
    if not master.had_agents(part):
        changed.insert(0, "AGENTS.md, before Section 9")
    if changed:
        raise Stop("the project changed shared files itself. Move these changes to the master copy first:\n  " + "\n  ".join(changed))
    mode = skills_mode(project, master, wanted)

    for path in old:
        path.unlink()
        for parent in path.parents:
            if parent in (project / SKILLS, project / LINKS) or any(parent.iterdir()):
                break
            parent.rmdir()
    write(agents, master.agents + own, os.access(agents, os.X_OK))
    for name, (data, executable) in master.files.items():
        write(project / name, data, executable)
    for skill in sorted(master.skills):
        place = project / LINKS / skill
        if place.is_symlink():
            place.unlink()
        elif place.is_dir():
            shutil.rmtree(place)
        place.parent.mkdir(parents=True, exist_ok=True)
        if mode == "links":
            place.symlink_to(f"../../{SKILLS}{skill}")
        else:
            shutil.copytree(project / SKILLS / skill, place)
    record = {"source": "agentrol", "commit": master.commit, "claude_skills": mode}
    write(project / RECORD, (json.dumps(record, indent=2) + "\n").encode())
    kept = sorted(p.name for p in (project / SKILLS).iterdir() if p.is_dir() and p.name not in master.skills)
    return (f"copied {master.commit[:10]}: {len(master.skills)} skills as {mode}, {len(old)} old files removed\n"
            f"the project's own skills, unchanged: {', '.join(kept) or 'none'}")


def try_copy(master: Master, project: Path, wanted: str | None) -> int:
    """Copy into a temporary clone of the project's current commit and run its checks there."""
    with tempfile.TemporaryDirectory(prefix="copy-try-") as folder:
        clone = Path(folder).resolve() / project.name
        git(project, "clone", "--quiet", "--no-hardlinks", str(project), str(clone))
        git(clone, "switch", "--quiet", "-c", "copy-try")
        print(copy(master, clone, wanted))
        git(clone, "add", "-A")
        if (project / ".tools").is_dir():  # Checked scanners that a project installs for itself, not in Git.
            shutil.copytree(project / ".tools", clone / ".tools", symlinks=True)
        env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "MAKE", "MFLAGS"))}
        result = subprocess.run(["make", "check"], cwd=clone, env=env).returncode
    print("try: the project's checks " + ("passed" if result == 0 else "FAILED, see above") + ". The project itself is unchanged")
    return 1 if result else 0


def main(args: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Copy the shared agent files into another project.")
    parser.add_argument("project", type=Path)
    parser.add_argument("--ref", default="origin/main")
    parser.add_argument("--skills", choices=("links", "copies"))
    parser.add_argument("--try", dest="trial", action="store_true")
    options = parser.parse_args(args)
    try:
        project = options.project.expanduser().resolve()
        if not project.is_dir():
            raise Stop("the project folder does not exist")
        master = Master(ROOT, options.ref)
        if options.trial:
            return try_copy(master, project, options.skills)
        print(copy(master, project, options.skills))
        print("Nothing is committed. Look at the changes, run the project's checks, and get a review.")
    except Stop as reason:
        print(f"stopped, nothing was copied: {reason}")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
