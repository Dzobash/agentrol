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
import tomllib
from pathlib import Path, PurePosixPath

ROOT = Path(__file__).resolve().parent.parent
SKILLS = ".agents/skills/"
LINKS = ".claude/skills"
RECORD = SKILLS + "shared.json"
SHARED = ("AGENTS.md", ".agents/routing.md", ".agents/publishing.md", ".agents/dependencies.md", ".agents/skills", ".agents/hooks")
# Settings of the agent tools belong to the project. Only the entry of the quota check is shared (ADR 0009).
SETTINGS = (".claude/settings.json", ".codex/hooks.json", ".agents/hooks.json", ".cursor/hooks.json",
            ".grok/hooks/quota-start.json", ".vibe/hooks.toml")
BARE_SHELL = re.compile(r"\s*(\S*/)?(a|ba|c|da|fi|k|tc|z)?sh\s*")
CHECK_USE = re.compile(r"quota-start\.sh(?![\w.-])")  # under any path
READ_LIMIT = 24000  # Gemini reads no more of AGENTS.md and does not say so (ADR 0010)
SECTION_9 = re.compile(rb"^## 9\. ", re.M)


class Stop(Exception):
    """A reason not to copy. Nothing has been written yet."""


def git(repo: Path, *args: str, data: bytes | None = None, fine: tuple[int, ...] = (0,)) -> bytes:
    # Hooks set GIT_DIR and similar, which would point every call at the wrong repository.
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    run = subprocess.run(["git", *args], cwd=repo, env=env, input=data, capture_output=True)
    if run.returncode not in fine:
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
        self.commit = git(root, "rev-parse", "--verify", "--end-of-options", f"{ref}^{{commit}}").decode().strip()
        self.files: dict[str, tuple[bytes, bool]] = {}
        self.known: dict[str, set[str]] = {}
        listed = git(root, "ls-tree", "-r", "-z", "--name-only", self.commit, "--", *SETTINGS).split(b"\0")
        self.settings = {n.decode(): git(root, "cat-file", "blob", f"{self.commit}:{n.decode()}") for n in listed if n}
        for entry in git(root, "ls-tree", "-r", "-z", self.commit, "--", *SHARED).split(b"\0"):
            if not entry:
                continue
            meta, _, name = entry.partition(b"\t")
            mode, _, sha = meta.decode().split()
            if mode not in ("100644", "100755"):
                raise Stop(f"{name.decode()} is not a regular file in the master copy")
            self.files[name.decode()] = (git(root, "cat-file", "blob", sha), mode == "100755")
            self.known.setdefault(name.decode(), set()).add(sha)
        self.agents, _ = split_agents(self.files.pop("AGENTS.md", (b"", False))[0], "the master copy")
        # rev-list and diff-tree, because the output of "git log" changes with personal Git settings.
        places = (*SHARED, *SETTINGS)
        commits = git(root, "rev-list", "--full-history", self.commit, "--", *places)
        history = git(root, "diff-tree", "--stdin", "--no-commit-id", "-r", "-m", "--root", "--raw", "-z", "--no-abbrev",
                      "--no-renames", "--", *places, data=commits).split(b"\0")
        for meta, name in zip(history, history[1:]):
            field = meta.decode(errors="replace").split()
            if len(field) == 5 and field[0].startswith(":") and field[1] in ("100644", "100755"):
                self.known.setdefault(os.fsdecode(name), set()).add(field[3])
        # Every version of the settings, which the project owns, so they are not among the shared files.
        self.versions = {n: [git(root, "cat-file", "blob", sha) for sha in sorted(self.known.pop(n, ()))] for n in SETTINGS}
        self.skills = {n.split("/")[2] for n in self.files if n.startswith(SKILLS) and n.count("/") > 2}
        self.old_skills = {n.split("/")[2] for n in self.known if n.startswith(SKILLS) and n.count("/") > 2}

    def had_agents(self, part: bytes) -> bool:
        for sha in self.known.get("AGENTS.md", ()):
            data = git(self.root, "cat-file", "blob", sha)
            found = SECTION_9.search(data)
            if found and data[:found.start()] == part:
                return True
        return False


def without(own, shared):
    """Remove the entries of a shared version, and everything that is empty only because of that.
    An entry that the project changed is not equal any more, so it stays."""
    if isinstance(own, dict) and isinstance(shared, dict):
        kept = {}
        for key, value in own.items():
            rest = without(value, shared[key]) if key in shared else value
            if key not in shared or rest or rest == value:
                kept[key] = rest
        return kept
    if isinstance(own, list) and isinstance(shared, list):
        return [v for v in own if v not in shared]
    return own


def merge_json(own: dict, shared: dict) -> dict:
    """Add the shared entries behind the project's own ones."""
    merged = dict(own)
    for key, value in shared.items():
        if isinstance(value, dict) and isinstance(merged.get(key), dict):
            merged[key] = merge_json(merged[key], value)
        elif isinstance(value, list) and isinstance(merged.get(key), list):
            merged[key] = merged[key] + value
        elif key not in merged:
            merged[key] = value
        elif merged[key] != value:
            raise ValueError(f"'{key}' has another value")
    return merged


def merge_settings(name: str, shared: bytes, own: bytes | None, versions: list[bytes]) -> bytes:
    """The project's settings with the current quota check instead of an earlier version of it.
    Its other settings stay as they are."""
    if own is None:
        return shared
    try:
        if name.endswith(".toml"):
            text = rest = own.decode()
            line_end = "\r\n" if "\r\n" in text else "\n"
            for version in versions:
                rest = rest.replace(version.decode().strip().replace("\n", line_end), "")
            hooks = tomllib.loads(rest).get("hooks", [])
            merged = (rest.rstrip() + 2 * line_end if rest.strip() else "") + shared.decode().replace("\n", line_end)
            before, after = tomllib.loads(text), tomllib.loads(merged)
            old = [h for v in versions for h in tomllib.loads(v.decode())["hooks"]]
            if [h for h in before.pop("hooks", []) if h not in old] != hooks or after.pop("hooks")[:-1] != hooks or before != after:
                raise ValueError("its hooks cannot be told apart")
            result = merged.encode()
        else:
            data = rest = json.loads(own)
            if not isinstance(data, dict):
                raise ValueError("it is not an object")
            for version in versions:
                rest = without(rest, json.loads(version))
            hooks = {k: v for k, v in rest.items() if k != "permissions"}
            merged = merge_json(rest, json.loads(shared))
            result = own if merged == data else (json.dumps(merged, indent=2, ensure_ascii=False) + "\n").encode()
    except (ValueError, AttributeError, TypeError, KeyError) as error:
        raise Stop(f"cannot add the quota check to {name}: {error}. Add it by hand first") from error
    if CHECK_USE.search(json.dumps(hooks)):
        raise Stop(f"the project changed the entry of the quota check in {name}. Remove that entry first, and move the change to the master copy")
    return result


def has_bare_shell(data) -> bool:
    """A hook whose command is only a shell. An agent tool that ignores the arguments next to it
    would run the input of the hook, such as the text of a task, as commands."""
    if isinstance(data, list):
        return any(map(has_bare_shell, data))
    if not isinstance(data, dict):
        return False
    return bool(BARE_SHELL.fullmatch(str(data.get("command", "")))) or any(map(has_bare_shell, data.values()))


def files_below(folder: Path) -> list[Path]:
    """Every file and link below a folder. Links are never followed."""
    found = []
    for base, dirs, names in os.walk(folder):
        found += [Path(base) / n for n in names]
        found += [Path(base) / d for d in dirs if (Path(base) / d).is_symlink()]
    return found


def check_not_master(project: Path, root: Path) -> None:
    top = Path(os.fsdecode(git(project, "rev-parse", "--show-toplevel")).rstrip("\n"))
    if top.resolve() != project:
        raise Stop("the project path must be the top folder of a Git checkout")
    common = [Path(os.fsdecode(git(p, "rev-parse", "--path-format=absolute", "--git-common-dir")).rstrip("\n")) for p in (project, root)]
    if common[0].resolve() == common[1].resolve():
        raise Stop("the project is the master copy itself")


def check_project(project: Path, root: Path) -> None:
    check_not_master(project, root)
    branch = git(project, "branch", "--show-current").decode().strip()
    if branch in ("", "main", "master"):
        raise Stop(f"the project is on {branch or 'no branch'}. Create a branch first")
    folders = sorted({n.split("/")[0] for n in SETTINGS} | {".agents/hooks", ".grok/hooks"})
    for name in (*SHARED, LINKS, *folders, *SETTINGS):
        if (project / name).is_symlink():
            raise Stop(f"{name} is a link in the project")
    if git(project, "status", "--porcelain", "--untracked-files=all", "--ignored", "--", *SHARED, LINKS, *SETTINGS).strip():
        raise Stop("the project has uncommitted or ignored files in the shared places")
    # The status above says nothing about files that Git was told not to look at.
    listed = git(project, "ls-files", "-v", "-z", "--", *SHARED, LINKS, *SETTINGS).split(b"\0")
    hidden = [os.fsdecode(entry[2:]) for entry in listed if entry[:1] == b"S" or entry[:1].islower()]
    if hidden:
        raise Stop(f"Git hides changes to {hidden[0]} (sparse checkout, skip-worktree, or assume-unchanged). Undo that first")
    for entry in git(project, "ls-files", "-s", "-z", "--", "AGENTS.md", *folders).split(b"\0"):
        meta, _, name = entry.partition(b"\t")
        place = os.fsdecode(name)
        # A submodule above, at, or below a shared place. Others, such as .claude/other, are fine.
        if meta.startswith(b"160000 ") and any(f"{s}/".startswith(f"{place}/") or place.startswith(f"{s}/") for s in (*SHARED, LINKS, *SETTINGS)):
            raise Stop(f"{place} is a Git submodule in the project")


def check_targets(project: Path, names: list[str]) -> None:
    """Every place to write must be free or a regular file, in real folders of this project.
    A name that ends with "/" is a folder."""
    for name in names:
        path = project / name
        places = [path, *path.parents] if name.endswith("/") else list(path.parents)
        for folder in places[:name.count("/")]:
            where = folder.relative_to(project).as_posix()
            if folder.is_symlink() or (folder.exists() and not folder.is_dir()):
                raise Stop(f"{where} is not a normal folder in the project")
            if os.path.lexists(folder / ".git"):
                raise Stop(f"{where} is another Git repository")
        if not name.endswith("/") and (path.is_symlink() or (path.exists() and not path.is_file())):
            raise Stop(f"{name} is not a normal file in the project")


def check_ignored(project: Path, master: Master, mode: str) -> None:
    """Git would leave out an ignored new file without a word, such as the script of the quota check."""
    skills = [n for n in master.files if n.startswith(SKILLS) and n.count("/") > 2]
    names = {"AGENTS.md", *master.files, *master.settings, RECORD}
    names |= {f"{LINKS}/{s}" for s in master.skills} if mode == "links" else {f"{LINKS}/{n[len(SKILLS):]}" for n in skills}
    # Git refuses to look behind a link, such as a skill that changes from a link to a copy. So it looks
    # at a folder that holds only the .gitignore files. It names only files that it does not track yet.
    with tempfile.TemporaryDirectory(prefix="copy-ignore-") as name:
        folder = Path(name)
        for parent in {p for n in names for p in PurePosixPath(n).parents}:
            rules = project / parent / ".gitignore"
            if rules.is_file() and not rules.is_symlink():
                (folder / parent).mkdir(parents=True, exist_ok=True)
                shutil.copyfile(rules, folder / parent / ".gitignore")
        where = os.fsdecode(git(project, "rev-parse", "--absolute-git-dir").removesuffix(b"\n"))
        found = git(folder, f"--git-dir={where}", "--work-tree=.", "check-ignore", "-z", "--stdin",
                    data=b"".join(os.fsencode(n) + b"\0" for n in sorted(names)), fine=(0, 1))  # 1: none is ignored
    ignored = [os.fsdecode(n) for n in found.split(b"\0") if n]
    if ignored:
        more = f"\n  and {len(ignored) - 5} more" if len(ignored) > 5 else ""
        raise Stop("Git ignores these places in the project, so a commit would miss them. Change its .gitignore first, "
                   "or your own Git ignore file:\n  " + "\n  ".join(ignored[:5]) + more)


def find_changes(master: Master, project: Path) -> tuple[list[str], list[Path]]:
    """Return shared files the project changed itself, and old shared files to remove."""
    changed, old = [], []
    found = [p for n in master.known if n != "AGENTS.md" and not n.startswith(SKILLS) and os.path.lexists(p := project / n)]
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
    found += [p for n in master.known if n.startswith(SKILLS) and n.count("/") == 2 and os.path.lexists(p := project / n)]
    for path in found:
        name = path.relative_to(project).as_posix()
        source = SKILLS + name[len(LINKS) + 1:] if name.startswith(LINKS + "/") else name
        if path.is_symlink() or not path.is_file() or blob_id(path.read_bytes()) not in master.known.get(source, ()):
            changed.append(name)
        elif source not in master.files:
            old.append(path)
    return sorted(set(changed)), old


def skills_mode(project: Path, master: Master, wanted: str | None) -> str:
    """The wanted mode, else the recorded one, else what the project has now."""
    recorded = None
    if os.path.lexists(project / RECORD):
        check_targets(project, [RECORD])
        try:
            data = json.loads((project / RECORD).read_bytes())
        except ValueError:
            data = None
        recorded = data.get("claude_skills") if isinstance(data, dict) and data.get("source") == "agentrol" else None
        if recorded not in ("links", "copies"):
            raise Stop(f"{RECORD} was not written by this command")
    if wanted or recorded:
        return wanted or recorded
    places = [project / LINKS / skill for skill in master.old_skills if os.path.lexists(project / LINKS / skill)]
    found = {"links" if p.is_symlink() else "copies" for p in places}
    if len(found) == 1:
        return found.pop()
    if found:
        raise Stop("the project has both links and copies. Choose --skills links or --skills copies")
    raise Stop("the project has no shared skills yet. Choose --skills links, or copies if its checks refuse links")


def write(path: Path, data: bytes, mode: int = 0o644) -> None:
    """Replace the file in one step, so that a failure leaves the old one. The new file also means
    that a hard link to another place is never written through."""
    path.parent.mkdir(parents=True, exist_ok=True)
    handle, name = tempfile.mkstemp(prefix=".copy-", dir=path.parent)
    try:
        with os.fdopen(handle, "wb") as file:
            file.write(data)
        os.chmod(name, mode)
        os.replace(name, path)
    except BaseException:
        os.unlink(name)
        raise


def write_own(path: Path, data: bytes) -> None:
    """Write a file that holds the project's own text, and keep who may read it."""
    write(path, data, path.stat().st_mode & 0o777 if path.exists() else 0o644)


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
    # The skill folders in .claude/skills/ are replaced as a whole. find_changes() has checked their content.
    check_targets(project, ["AGENTS.md", *master.files, *master.settings, RECORD, LINKS + "/"])
    check_ignored(project, master, mode)
    settings = {name: merge_settings(name, data, (project / name).read_bytes() if (project / name).exists() else None,
                                     master.versions[name])
                for name, data in master.settings.items()}
    for name in SETTINGS:  # An old version of the master copy may not have all of these files.
        data = settings.get(name) or ((project / name).read_bytes() if (project / name).is_file() else b"")
        try:
            unsafe = data and has_bare_shell(tomllib.loads(data.decode()) if name.endswith(".toml") else json.loads(data))
        except ValueError as error:
            raise Stop(f"cannot read {name}: {error}") from error
        if unsafe:
            raise Stop(f"{name} would have a hook whose command is only a shell. Copy a newer version, or remove that hook from the project")

    # From here on, files change.
    for path in old:
        path.unlink()
        for parent in path.parents:
            if not {project / SKILLS, project / LINKS} & set(parent.parents) or any(parent.iterdir()):
                break
            parent.rmdir()
    write_own(agents, master.agents + own)
    for name, (data, executable) in master.files.items():
        write(project / name, data, 0o755 if executable else 0o644)
    for name, data in settings.items():
        write_own(project / name, data)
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
    size = len(master.agents + own)
    too_long = (f"\nNOTE: AGENTS.md now has {size} bytes, but Gemini reads only the first {READ_LIMIT}. "
                f"Make it {size - READ_LIMIT} bytes shorter, usually in the project's Section 9") if size > READ_LIMIT else ""
    return (f"copied {master.commit[:10]}: {len(master.skills)} skills as {mode}, {len(old)} old files removed\n"
            f"the project's own skills, unchanged: {', '.join(kept) or 'none'}{too_long}")


def try_copy(master: Master, project: Path, wanted: str | None) -> int:
    """Copy into a temporary clone of the project's current commit and run its checks there."""
    check_not_master(project, master.root)
    with tempfile.TemporaryDirectory(prefix="copy-try-") as folder:
        clone = Path(folder).resolve() / project.name
        git(project, "clone", "--quiet", "--no-hardlinks", "--", str(project), str(clone))
        git(clone, "switch", "--quiet", "-C", "copy-try")
        print(copy(master, clone, wanted))
        git(clone, "add", "-A")
        tools = project / ".tools"  # Checked scanners that a project installs for itself, usually not in Git.
        if tools.is_dir() and not tools.is_symlink():
            shutil.rmtree(clone / ".tools", ignore_errors=True)
            shutil.copytree(project / ".tools", clone / ".tools", symlinks=True)
        env = {k: v for k, v in os.environ.items()
               if not k.startswith(("GIT_", "MAKE", "MFLAGS")) and k not in ("TO", "REF", "SKILLS")}
        result = subprocess.run(["make", "check"], cwd=clone, env=env).returncode
    print("try: the project's checks " + ("passed" if result == 0 else "FAILED, see above") + ". The project itself is unchanged")
    return 1 if result else 0


def main(args: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Copy the shared agent files into another project.")
    parser.add_argument("project")
    parser.add_argument("--ref", default="origin/main")
    parser.add_argument("--skills", choices=("links", "copies"))
    parser.add_argument("--try", dest="trial", action="store_true")
    options = parser.parse_args(args)
    try:
        if not options.project:
            raise Stop("name the project folder, for example TO=~/path/to/project")
        project = Path(options.project).expanduser().resolve()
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
    except OSError as error:
        print(f"FAILED while copying: {error}. Look at 'git status' in the project before you go on")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
