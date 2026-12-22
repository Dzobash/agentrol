#!/usr/bin/env python3
"""Checks links, private data, and logo files. Uses only the standard library."""

import getpass
import ipaddress
import re
import socket
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SAFE_USERS = {"you", "user"}
# Public addresses in commit trailers, and reserved example domains.
SAFE_EMAIL = re.compile(r"^(noreply@.+|.+@(.+\.)?(example\.(com|org|net)|users\.noreply\.github\.com))$")
DOC_NETS = [ipaddress.ip_network(n) for n in ("192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "127.0.0.0/8")]
PNG_CHUNKS = {b"IHDR", b"PLTE", b"tRNS", b"IDAT", b"IEND", b"pHYs", b"sRGB", b"gAMA"}


def files() -> list[Path]:
    out = subprocess.run(["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"],
                         cwd=ROOT, capture_output=True, check=True).stdout
    return [ROOT / p for p in out.decode().split("\0") if p and (ROOT / p).is_file()]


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
            errors.append(f"broken link: {link}")
        elif anchor and dest.suffix == ".md" and anchor not in anchors(dest.read_text()):
            errors.append(f"missing heading: {link}")
    return errors


def check_private(text: str) -> list[str]:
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
    if re.search(r"-----BEGIN [A-Z ]*PRIVATE KEY|\b(?:gh[pousr]_|sk-|xox[bp]-|AKIA)[A-Za-z0-9_-]{16,}", text):
        errors.append("key or token")
    # The names of this computer and its user, without storing them anywhere.
    for name, what in ((getpass.getuser(), "your user name"), (socket.gethostname(), "this computer's name")):
        if len(name) > 3 and name not in SAFE_USERS and re.search(rf"\b{re.escape(name)}\b", text, re.I):
            errors.append(what)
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


def main() -> int:
    errors, checked = [], files()
    for path in checked:
        data = path.read_bytes()
        if path.suffix == ".png":
            found = check_png(data)
        else:
            try:
                text = data.decode()
            except UnicodeDecodeError:
                found = ["unexpected binary file"]
            else:
                found = check_private(text)
                if path.suffix == ".md":
                    found += check_links(path, text)
                if path.suffix == ".svg":
                    found += check_svg(text)
        errors += [f"{path.relative_to(ROOT)}: {e}" for e in found]
    print("\n".join(errors) if errors else f"docs: {len(checked)} files checked, no problems found")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
