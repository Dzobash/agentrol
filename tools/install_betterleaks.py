#!/usr/bin/env python3
"""Installs the pinned Betterleaks for the pre-push hook (ADR 0015). Uses only the standard library.

  install_betterleaks.py [--dest FILE]     default: ~/.local/bin/betterleaks

Only the owner of the computer runs this. It downloads the official Linux x64 archive, compares
it with the checksum in tools/betterleaks.json before opening it, and takes only the program out.
"""

import argparse
import hashlib
import http.client
import io
import os
import platform
import sys
import tarfile
import tempfile
import urllib.request
from pathlib import Path

from check import read_pin

URL = "https://github.com/betterleaks/betterleaks/releases/download/v{0}/betterleaks_{0}_linux_x64.tar.gz"
NAME = "betterleaks"
ARCHIVE_LIMIT = 200 * 1024 * 1024
PROGRAM_LIMIT = 500 * 1024 * 1024


class Refused(Exception):
    """Nothing was installed. The message says why."""


class HttpsOnly(urllib.request.HTTPRedirectHandler):
    """GitHub sends the download to another host. It must stay encrypted on the way."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        if not newurl.lower().startswith("https://"):
            raise Refused("the download was sent to an address without HTTPS")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def download(url: str) -> bytes:
    if not url.startswith("https://"):
        raise Refused("the download address does not use HTTPS")
    with urllib.request.build_opener(HttpsOnly).open(url, timeout=60) as answer:
        data = answer.read(ARCHIVE_LIMIT + 1)
    if len(data) > ARCHIVE_LIMIT:
        raise Refused("the archive is larger than expected")
    return data


def verify(archive: bytes, digest: str) -> None:
    if hashlib.sha256(archive).hexdigest() != digest:
        raise Refused("the checksum of the download differs from tools/betterleaks.json")


def program_from(archive: bytes) -> bytes:
    """Read the one program into memory. No name or link from the archive ever reaches the disk."""
    with tarfile.open(fileobj=io.BytesIO(archive), mode="r:gz") as tar:
        members = [member for member in tar if member.name == NAME]
        if len(members) != 1 or not members[0].isreg() or not 0 < members[0].size <= PROGRAM_LIMIT:
            raise Refused("the archive does not hold exactly one regular file named betterleaks")
        return tar.extractfile(members[0]).read()


def install(program: bytes, dest: Path) -> None:
    """Replace dest in one step, so that a broken or half-written program is never there."""
    if dest.is_dir():
        raise Refused("the destination is a folder, not a file")
    dest.parent.mkdir(parents=True, exist_ok=True)
    handle, name = tempfile.mkstemp(prefix=f".{NAME}-", dir=dest.parent)
    try:
        with os.fdopen(handle, "wb") as file:
            file.write(program)
            file.flush()
            os.fchmod(file.fileno(), 0o755)
            os.fsync(file.fileno())
        os.replace(name, dest)
    except BaseException:
        os.unlink(name)
        raise


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Install the pinned Betterleaks.")
    parser.add_argument("--dest", type=Path, default=Path.home() / ".local" / "bin" / NAME)
    dest = parser.parse_args(argv).dest.absolute()
    try:
        if (platform.system(), platform.machine()) != ("Linux", "x86_64"):
            raise Refused("only Linux on x64 has a pinned checksum")
        version, digest = read_pin()
        archive = download(URL.format(version))
        verify(archive, digest)
        install(program_from(archive), dest)
    except (Refused, OSError, ValueError, EOFError, http.client.HTTPException, tarfile.TarError) as error:
        print(f"Betterleaks was not installed: {error}", file=sys.stderr)
        return 1
    print(f"Betterleaks {version} is installed. Its checksum matched.")
    if str(dest.parent) not in os.environ.get("PATH", "").split(os.pathsep):
        print("Its folder is not in your PATH yet. Add it, or the pre-push hook will not find the program.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
