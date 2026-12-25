#!/usr/bin/env python3
"""Tests for tools/install_betterleaks.py. Everything is made up, and nothing uses the network."""

import contextlib
import hashlib
import http.client
import io
import shutil
import sys
import tarfile
import tempfile
import unittest
import urllib.request
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import install_betterleaks as tool  # noqa: E402
import test_check  # noqa: E402,F401  (gives this process an empty home folder)

PROGRAM = b"#!/bin/sh\necho made up\n"


def archive(*members):
    """Each member is a name with its content, or a finished TarInfo."""
    out = io.BytesIO()
    with tarfile.open(fileobj=out, mode="w:gz") as tar:
        for member in members:
            if isinstance(member, tarfile.TarInfo):
                tar.addfile(member)
                continue
            info = tarfile.TarInfo(member[0])
            info.size = len(member[1])
            tar.addfile(info, io.BytesIO(member[1]))
    return out.getvalue()


def link(name, kind, target):
    info = tarfile.TarInfo(name)
    info.type, info.linkname = kind, target
    return info


class InstallTest(unittest.TestCase):
    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="installtest-")).resolve()
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.dest = self.base / "bin" / "betterleaks"
        offline = mock.patch.object(urllib.request, "build_opener", side_effect=AssertionError("no network in tests"))
        offline.start()
        self.addCleanup(offline.stop)

    def install(self, data, digest=None, dest=None, machine="x86_64"):
        out, urls = io.StringIO(), []
        pin = ("1.2.3", digest or hashlib.sha256(data).hexdigest())
        with (mock.patch.object(tool, "download", side_effect=lambda url: urls.append(url) or data),
              mock.patch.object(tool, "read_pin", return_value=pin),
              mock.patch.object(tool.platform, "system", return_value="Linux"),
              mock.patch.object(tool.platform, "machine", return_value=machine),
              contextlib.redirect_stdout(out), contextlib.redirect_stderr(out)):
            code = tool.main([] if dest == "default" else ["--dest", str(dest or self.dest)])
        return code, out.getvalue(), urls

    def refused(self, text, data, **kwargs):
        code, out, _ = self.install(data, **kwargs)
        self.assertEqual(code, 1, out)
        self.assertIn(text, out)
        self.assertEqual([p for p in self.base.rglob("*") if p.is_file()], [])

    def test_the_program_is_installed(self):
        code, out, urls = self.install(archive(("LICENSE", b"x"), ("betterleaks", PROGRAM)))
        self.assertEqual(code, 0, out)
        self.assertEqual(urls, ["https://github.com/betterleaks/betterleaks/releases/download/v1.2.3/betterleaks_1.2.3_linux_x64.tar.gz"])
        self.assertEqual(self.dest.read_bytes(), PROGRAM)
        self.assertEqual(self.dest.stat().st_mode & 0o777, 0o755)
        self.assertEqual([p.name for p in self.dest.parent.iterdir()], ["betterleaks"])
        self.assertIn("not in your PATH", out)

    def test_the_default_place_is_in_the_home_folder(self):
        code, out, _ = self.install(archive(("betterleaks", PROGRAM)), dest="default")
        self.assertEqual(code, 0, out)
        self.assertEqual((test_check.SANDBOX / ".local/bin/betterleaks").read_bytes(), PROGRAM)

    def test_another_checksum_is_refused_before_the_archive_is_opened(self):
        with mock.patch.object(tarfile, "open", side_effect=AssertionError("opened too early")):
            self.refused("checksum", b"not an archive", digest="0" * 64)

    def test_a_broken_download_gives_a_short_message(self):
        out = io.StringIO()
        with (mock.patch.object(tool, "download", side_effect=http.client.IncompleteRead(b"half")),
              mock.patch.object(tool.platform, "system", return_value="Linux"),
              mock.patch.object(tool.platform, "machine", return_value="x86_64"), contextlib.redirect_stderr(out)):
            self.assertEqual(tool.main(["--dest", str(self.dest)]), 1)
        self.assertIn("Betterleaks was not installed", out.getvalue())
        self.assertFalse(self.dest.exists())

    def test_an_older_version_is_replaced_and_kept_after_a_failure(self):
        self.dest.parent.mkdir()
        self.dest.write_bytes(b"old")
        self.assertEqual(self.install(b"bad", digest="0" * 64)[0], 1)
        self.assertEqual(self.dest.read_bytes(), b"old")
        with mock.patch.object(tool.os, "replace", side_effect=OSError("disk")):
            self.assertEqual(self.install(archive(("betterleaks", PROGRAM)))[0], 1)
        self.assertEqual(self.dest.read_bytes(), b"old")
        self.assertEqual([p.name for p in self.dest.parent.iterdir()], ["betterleaks"])
        self.assertEqual(self.install(archive(("betterleaks", PROGRAM)))[0], 0)
        self.assertEqual(self.dest.read_bytes(), PROGRAM)

    def test_a_link_at_the_destination_is_replaced_and_not_followed(self):
        self.dest.parent.mkdir()
        other = self.base / "other"
        other.write_bytes(b"untouched")
        self.dest.symlink_to(other)
        self.assertEqual(self.install(archive(("betterleaks", PROGRAM)))[0], 0)
        self.assertFalse(self.dest.is_symlink())
        self.assertEqual(other.read_bytes(), b"untouched")

    def test_only_one_regular_file_with_the_exact_name_is_taken(self):
        text = "exactly one regular file"
        self.refused(text, archive(("LICENSE", b"x")))
        self.refused(text, archive(("betterleaks", b"")))
        self.refused(text, archive(("betterleaks", PROGRAM), ("betterleaks", b"second")))
        self.refused(text, archive(link("betterleaks", tarfile.SYMTYPE, "/etc/hosts")))
        self.refused(text, archive(("LICENSE", b"x"), link("betterleaks", tarfile.LNKTYPE, "LICENSE")))
        self.refused(text, archive(link("betterleaks", tarfile.DIRTYPE, "")))
        for name in ("../betterleaks", "/betterleaks", "x/betterleaks", "./betterleaks"):
            self.refused(text, archive((name, PROGRAM)))
        self.refused("not installed", b"not an archive")

    def test_names_that_lead_outside_are_never_written(self):
        code, out, _ = self.install(archive(("../../escaped", b"x"), ("betterleaks", PROGRAM)))
        self.assertEqual(code, 0, out)
        self.assertEqual([p for p in self.base.rglob("*") if p.is_file()], [self.dest])

    def test_other_computers_and_a_folder_as_destination_are_refused(self):
        self.refused("only Linux on x64", b"", machine="aarch64")
        self.refused("a folder", archive(("betterleaks", PROGRAM)), dest=self.base)


class DownloadTest(unittest.TestCase):
    def test_only_https_is_used(self):
        with self.assertRaises(tool.Refused):
            tool.download("http://example.com/x")
        request = urllib.request.Request("https://example.com/x")
        handler = tool.HttpsOnly()
        for url in ("http://example.com/y", "ftp://example.com/y"):
            with self.assertRaises(tool.Refused):
                handler.redirect_request(request, None, 302, "", {}, url)
        self.assertEqual(handler.redirect_request(request, None, 302, "", {}, "https://example.com/y").full_url,
                         "https://example.com/y")

    def test_a_download_that_is_too_large_is_refused(self):
        opener = mock.Mock()
        opener.open.return_value = io.BytesIO(b"12345")
        with mock.patch.object(urllib.request, "build_opener", return_value=opener):
            self.assertEqual(tool.download("https://example.com/x"), b"12345")
            opener.open.return_value = io.BytesIO(b"12345")
            with mock.patch.object(tool, "ARCHIVE_LIMIT", 4), self.assertRaises(tool.Refused):
                tool.download("https://example.com/x")


if __name__ == "__main__":
    unittest.main()
