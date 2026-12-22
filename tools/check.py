#!/usr/bin/env python3
"""Checks links, private data, and logo files. Uses only the standard library.

Modes:
  no arguments       the files in the working tree ("make check")
  --staged           the content staged in the Git index (pre-commit hook)
  --pre-push         every outgoing commit, refs read from stdin (pre-push hook)
  --commit-msg FILE  a commit message (commit-msg hook)
"""

import getpass
import ipaddress
import os
import re
import socket
import subprocess
import sys
from pathlib import Path, PurePosixPath

ROOT = Path(__file__).resolve().parent.parent
SAFE_USERS = {"you", "user"}
SAFE_EMAIL = re.compile(r"^(noreply@.+|.+@(.+\.)?(example\.(com|org|net)|users\.noreply\.github\.com))$")
DOC_NETS = [ipaddress.ip_network(n) for n in ("192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "127.0.0.0/8")]
DOC6_NET = ipaddress.ip_network("2001:db8::/32")
SAFE6 = (ipaddress.IPv6Address("::"), ipaddress.IPv6Address("::1"))
# Assigned prefixes where even a two-group address (link-local, ULA, global, multicast) is real.
REAL_SHORT6 = [ipaddress.ip_network(n) for n in ("2000::/3", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8")]
IPV6_TOKEN = re.compile(r"(?<![0-9A-Za-z_])[0-9A-Fa-f:]+(?![0-9A-Za-z_])")
PNG_CHUNKS = {b"IHDR", b"PLTE", b"tRNS", b"IDAT", b"IEND", b"pHYs", b"sRGB", b"gAMA"}
KEYS = re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY|\b(?:gh[pousr]_|github_pat_|sk-|xox[bp]-|AKIA)[A-Za-z0-9_-]{16,}")
SUBJECT = re.compile(r"^(feat|fix|docs|test|refactor|ci|chore|build|perf|revert)(\([^)]+\))?!?: .+")
GIT_SUBJECT = re.compile(r"^(?:Merge|Revert) ")


def git(*args: str, text: bool = True, input_data: bytes | str | None = None):
    if isinstance(input_data, str):
        input_data = input_data.encode()
    run = subprocess.run(["git", *args], cwd=ROOT, input=input_data, capture_output=True, check=True)
    return run.stdout.decode("utf-8", "replace") if text else run.stdout


def parse_ipv6(value: str) -> tuple[ipaddress.IPv6Address, int] | None:
    token = value
    if token.startswith(":") and not token.startswith("::"):
        token = token[1:]
    candidates = (token, token[:-1]) if token.endswith(":") else (token,)
    for candidate in candidates:
        if candidate.count(":") < 2:
            continue
        try:
            address = ipaddress.IPv6Address(candidate)
        except ValueError:
            continue
        groups = sum(1 for group in candidate.split(":") if group)
        return address, groups
    return None


def check_private(text: str) -> list[str]:
    """Return the kinds of private data found. Never include the values themselves."""
    errors = []
    for user in re.findall(r"(?:/home/|/Users/)([A-Za-z0-9._-]+)", text):
        if user not in SAFE_USERS:
            errors.append("home folder of a real user")
    for mail in re.findall(r"[\w.+-]+@[\w-]+(?:\.[\w-]+)+", text):
        if not SAFE_EMAIL.match(mail):
            errors.append("email address")
    for value in re.findall(r"(?<![\w.])(?:\d{1,3}\.){3}\d{1,3}(?![\w.])", text):
        try:
            address = ipaddress.ip_address(value)
        except ValueError:
            continue
        if not any(address in net for net in DOC_NETS):
            errors.append("IP address")
    for value in IPV6_TOKEN.findall(text):
        parsed = parse_ipv6(value)
        if not parsed:
            continue
        address, groups = parsed
        if address in DOC6_NET or address in SAFE6:
            continue
        # Three or more groups, or two groups in an assigned IPv6 prefix:
        # catches short real link-local/ULA/global addresses while ignoring a::b and 12::30.
        if groups >= 3 or (groups == 2 and any(address in net for net in REAL_SHORT6)):
            errors.append("IPv6 address")
    if KEYS.search(text):
        errors.append("key or token")
    # The names of this computer and its user, without storing them anywhere.
    for name, what in ((getpass.getuser(), "your user name"), (socket.gethostname(), "this computer's name")):
        if len(name) > 3 and name not in SAFE_USERS and re.search(rf"\b{re.escape(name)}\b", text, re.I):
            errors.append(what)
    return errors


def anchors(text: str) -> set[str]:
    found: set[str] = set()
    for title in re.findall(r"^#{1,6} +(.+?) *$", re.sub(r"^ *(```|~~~).*?^ *\1", "", text, flags=re.M | re.S), re.M):
        title = re.sub(r"\[([^]]*)\]\([^)]*\)", r"\1", title).lower()
        slug = re.sub(r"[^\w\- ]", "", title).replace(" ", "-")
        n, unique = 0, slug
        while unique in found:
            n += 1
            unique = f"{slug}-{n}"
        found.add(unique)
    return found


def check_links(path: Path, text: str) -> list[str]:
    errors = []
    body = re.sub(r"^ *(```|~~~).*?^ *\1", "", text, flags=re.M | re.S)
    links = re.findall(r"\]\(([^)\s]+)\)", body) + re.findall(r'(?:src|srcset|href)="([^"]+)"', body)
    for link in links:
        if re.match(r"[a-z]+:", link):
            continue
        target, _, anchor = link.partition("#")
        dest = (path.parent / target).resolve() if target else path
        if not dest.exists() or not dest.is_relative_to(ROOT):
            errors.append("broken link")
        elif anchor and dest.is_file() and dest.suffix == ".md" and anchor not in anchors(dest.read_text(errors="replace")):
            errors.append("missing heading")
    return errors


def check_svg(text: str) -> list[str]:
    bad = re.findall(r"<(?:script|text|image|metadata|style)\b|inkscape:|sodipodi:|\bon\w+=|(?:href|url)\s*[=(]\s*[\"']?(?:https?:|data:)", text)
    return [f"not allowed in a logo file: {b}" for b in bad]


def check_png(data: bytes) -> list[str]:
    if data[:8] != b"\x89PNG\r\n\x1a\n":
        return ["not a PNG file"]
    pos, errors = 8, []
    while pos < len(data):
        kind = data[pos + 4:pos + 8]
        if kind not in PNG_CHUNKS:
            errors.append(f"metadata in image: {kind.decode('latin-1')}")
        pos += 12 + int.from_bytes(data[pos:pos + 4], "big")
    return errors


def safe_label(name: str) -> str:
    """Return name if it holds no private data; otherwise name its safe folder."""
    if not check_private(name):
        return name
    parts = PurePosixPath(name).parts
    safe_parent = []
    for part in parts[:-1]:
        if check_private(part) or check_private("/".join((*safe_parent, part))):
            break
        safe_parent.append(part)
    folder = "/".join(safe_parent) or "."
    return f"{folder}/<file name with private data>"


def check_link_text(link: str, base: Path) -> list[str]:
    """Check the stored text of a symlink. The target itself is never opened."""
    errors = check_private(link)
    target = Path(link) if os.path.isabs(link) else base / link
    try:
        outside = not target.resolve().is_relative_to(ROOT)
    except (OSError, RuntimeError):
        outside = True
    if outside:
        errors.append("symlink outside the repository")
    return errors


def check_stored(name: str, mode: str, data: bytes) -> list[str]:
    """Check one file stored in Git: its repository-relative name and its content."""
    errors = check_private(name)
    if mode == "120000":
        errors += check_link_text(data.decode("utf-8", "replace"), (ROOT / name).parent)
    elif mode == "160000":
        pass  # a submodule reference
    elif name.endswith(".png"):
        errors += check_png(data)
    else:
        try:
            text = data.decode()
        except UnicodeDecodeError:
            errors.append("unexpected binary file")
        else:
            errors += check_private(text)
            if name.endswith(".svg"):
                errors += check_svg(text)
    return errors


def files() -> list[Path]:
    out = git("ls-files", "-z", "--cached", "--others", "--exclude-standard")
    return [ROOT / p for p in out.split("\0") if p and ((ROOT / p).is_symlink() or (ROOT / p).is_file())]


def check_working() -> tuple[list[str], str]:
    errors, checked = [], 0
    for path in files():
        checked += 1
        name = path.relative_to(ROOT).as_posix()
        if path.is_symlink():
            found = check_stored(name, "120000", os.readlink(path).encode())
        else:
            data = path.read_bytes()
            found = check_stored(name, "100644", data)
            if name.endswith(".md"):
                found += check_links(path, data.decode("utf-8", "replace"))
        label = safe_label(name)
        errors += [f"{label}: {e}" for e in found]
    return errors, f"docs: {checked} files checked"


def check_staged() -> tuple[list[str], str]:
    errors, checked = [], 0
    for entry in git("ls-files", "-s", "-z").split("\0"):
        if not entry:
            continue
        meta, _, name = entry.partition("\t")
        mode, sha, stage = meta.split()
        if stage != "0":
            continue
        checked += 1
        found = check_stored(name, mode, git("cat-file", "blob", sha, text=False))
        label = safe_label(name)
        errors += [f"{label}: {e}" for e in found]
    return errors, f"index: {checked} files checked"


def check_commit(sha: str) -> list[str]:
    meta = git("show", "-s", "--format=%an <%ae>%n%cn <%ce>%n%B", sha)
    errors = [f"commit {sha[:10]}: {e}" for e in check_private(meta)]
    records = git("diff-tree", "-m", "--root", "-r", "--no-renames", "--no-commit-id", "-z", sha).split("\0")
    seen = set()
    for i in range(0, len(records) - 1, 2):  # meta record, then its NUL-terminated path
        fields, name = records[i].split(), records[i + 1]
        if len(fields) < 5 or not fields[0].startswith(":") or not name:
            continue
        mode, new_sha, status = fields[1], fields[3], fields[4]
        if status == "D" or mode == "160000":
            continue
        key = (name, mode, new_sha)
        if key in seen:
            continue
        seen.add(key)
        found = check_stored(name, mode, git("cat-file", "blob", new_sha, text=False))
        label = safe_label(name)
        errors += [f"commit {sha[:10]} {label}: {e}" for e in found]
    return errors


def remote_tips(remote: str | None) -> list[str]:
    if not remote:
        return []
    configured = set(git("remote").splitlines())
    if remote not in configured:
        return []
    return git("for-each-ref", "--format=%(objectname)", f"refs/remotes/{remote}/").split()


def peel_and_check_tag(sha: str, seen_tags: set[str]) -> tuple[str, str, list[str]]:
    """Check annotated tag objects and return (target_sha, target_type, errors)."""
    errors, cur, kind = [], sha, ""
    seen_local = set()
    while cur and cur not in seen_local:
        seen_local.add(cur)
        kind = git("cat-file", "-t", cur).strip()
        if kind != "tag":
            break
        tag_text = git("cat-file", "tag", cur)
        header, _, body = tag_text.partition("\n\n")
        if cur not in seen_tags:
            seen_tags.add(cur)
            meta = "\n".join(line for line in header.splitlines() if line.startswith(("tag ", "tagger ")))
            errors += [f"tag {cur[:10]}: {e}" for e in check_private(f"{meta}\n{body}")]
        match = re.search(r"^object ([0-9a-f]+)$", header, re.M)
        cur = match.group(1) if match else ""
    return cur, kind, errors


def check_pre_push(remote: str | None = None) -> tuple[list[str], str]:
    errors, checked = [], 0
    seen_commits, seen_tags = set(), set()
    tips = remote_tips(remote)
    for line in sys.stdin:
        parts = line.split()
        if len(parts) != 4:
            continue
        _, local_sha, _, remote_sha = parts
        if set(local_sha) == {"0"}:
            continue  # deleting a remote branch pushes no content
        try:
            target_sha, target_kind, tag_errors = peel_and_check_tag(local_sha, seen_tags)
            errors += tag_errors
            if target_kind != "commit":
                continue
            if set(remote_sha) == {"0"}:
                if tips:
                    stdin_data = f"{target_sha}\n" + "".join(f"^{tip}\n" for tip in tips)
                    commits = git("rev-list", "--stdin", input_data=stdin_data).split()
                else:
                    commits = git("rev-list", target_sha).split()
            else:
                commits = git("rev-list", f"{remote_sha}..{target_sha}").split()
        except subprocess.CalledProcessError:
            errors.append(f"the commits up to {local_sha[:10]} could not be listed")
            continue
        for sha in commits:
            if sha in seen_commits:
                continue
            seen_commits.add(sha)
            checked += 1
            errors += check_commit(sha)
    return errors, f"push: {checked} commits checked"


def check_commit_message(text: str) -> tuple[list[str], str]:
    subject = text.split("\n", 1)[0].strip()
    errors = []
    if not (SUBJECT.match(subject) or GIT_SUBJECT.match(subject)):
        errors.append("commit subject does not follow Conventional Commits")
    errors += check_private(text)
    return [f"commit message: {e}" for e in errors], "commit message checked"


def main() -> int:
    args = sys.argv[1:]
    if args == ["--staged"]:
        errors, what = check_staged()
    elif args and args[0] == "--pre-push":
        errors, what = check_pre_push(args[1] if len(args) > 1 else None)
    elif len(args) == 2 and args[0] == "--commit-msg":
        errors, what = check_commit_message(Path(args[1]).read_text())
    else:
        errors, what = check_working()
    print("\n".join(errors) if errors else f"{what}, no problems found")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
