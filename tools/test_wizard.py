#!/usr/bin/env python3
"""Tests for write_env in the wizard template. Uses temporary folders and made-up values."""

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

TEMPLATE = Path(__file__).resolve().parent.parent / ".agents/skills/wizard/template.sh"
# Git sets some of these for its hooks, and the owner's own ignore rules must not matter here.
CLEAN = {**{k: v for k, v in os.environ.items() if not k.startswith("GIT_")},
         "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_SYSTEM": os.devnull}
LIBRARY = TEMPLATE.read_text().split("# STAGES: author this section.")[0]


class WriteEnvTest(unittest.TestCase):
    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="wizard test-")).resolve()
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.file = self.base / ".env"

    def run_library(self, commands, env_file=".env", **more):
        return subprocess.run(["bash", "-c", LIBRARY + "\n" + commands], cwd=self.base, capture_output=True, text=True,
                              env={**CLEAN, "ENV_FILE": env_file, **more})

    def repo(self, name, ignore=".env\n", tracked=()):
        """A repository in its own folder, with these rules and tracked files."""
        folder = self.base / name
        folder.mkdir()
        (folder / ".gitignore").write_text(ignore)
        for file in tracked:
            (folder / file).write_text("A=old\n")
        for command in (["init", "-q"], ["add", "-f", ".gitignore", *tracked]):
            subprocess.run(["git", *command], cwd=folder, env=CLEAN, check=True)
        return folder

    def refused(self, target, env_file=None, **more):
        """Nothing was written, and an existing file did not change."""
        def state():
            return {p: (p.lstat().st_mode, p.read_bytes() if p.is_file() else b"") for p in self.base.rglob("*")}
        if not target.exists() and target.parent.is_dir():
            before = state()
            self.refuse_once(env_file or target, more)
            self.assertEqual(state(), before)
            target.write_text("A=old\n")
        target.chmod(0o644)
        before = state()
        self.refuse_once(env_file or target, more)
        self.assertEqual(state(), before)

    def refuse_once(self, env_file, more):
        result = self.run_library("write_env A made-up\necho went on", str(env_file), **more)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("nothing was changed", result.stdout)
        self.assertNotIn("went on", result.stdout)

    def only(self, *names):
        """No temporary file stayed."""
        self.assertEqual(sorted(os.listdir(self.base)), sorted(names))

    def test_a_new_file_is_private_and_a_value_is_replaced(self):
        result = self.run_library("umask 022\nwrite_env A 'it'\\''s $x'\nwrite_env B two\nwrite_env A three\n_existing B; printf ' %s' \"$A\"")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(result.stdout.endswith("two three"), result.stdout)
        self.assertEqual(self.file.read_text(), "B='two'\nA='three'\n")
        self.assertEqual(self.file.stat().st_mode & 0o777, 0o600)
        self.only(".env")

    def test_a_value_with_an_apostrophe_round_trips(self):
        """', $, \\ and & survive: the exact saved line, _existing in a later run, and bash sourcing."""
        for value in ("it's $x \\ & \"q\"", "a'&b 'c'", "'", "tail'"):
            with self.subTest(value=value):
                written = self.run_library('write_env A "$TESTVALUE"\nprintf "var=<%s>\\n" "$A"', TESTVALUE=value)
                self.assertEqual(written.returncode, 0, written.stderr)
                self.assertIn(f"var=<{value}>", written.stdout)
                # One single-quoted line; every ' inside it is written as '\''.
                self.assertEqual(self.file.read_text(), "A='" + value.replace("'", "'\\''") + "'\n")
                # A later run reads the saved value back, and bash sourcing gives the same text.
                read = self.run_library('printf "existing=<%s>\\n" "$(_existing A)"\n. ./.env\nprintf "sourced=<%s>\\n" "$A"')
                self.assertEqual(read.returncode, 0, read.stderr)
                self.assertIn(f"existing=<{value}>", read.stdout)
                self.assertIn(f"sourced=<{value}>", read.stdout)
        self.only(".env")

    def test_an_existing_multiline_or_unclosed_value_is_refused(self):
        """A saved value that runs over lines or leaves a quote open is not replaced:
        removing only its first line would leave the continuation behind as garbage."""
        for saved in ("A='line1\nline2'\n", 'A="line1\nline2"\n', "A='\n", 'A="foo\\"\n'):
            with self.subTest(saved=saved):
                self.file.write_text(saved)
                before = self.file.read_bytes()
                result = self.run_library("write_env A made-up\necho went on")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("nothing was changed", result.stdout)
                self.assertNotIn("went on", result.stdout)
                self.assertEqual(self.file.read_bytes(), before)
        self.only(".env")

    def test_a_multiline_value_of_another_key_is_neither_read_nor_replaced(self):
        """A continuation line of another key's multiline value must not read as this
        key's value, and write_env refuses the whole file instead of leaving the
        stray lines behind as garbage."""
        for saved in ("B='first\nA=inside\nlast'\n", 'B="first\nA=inside\nlast"\n'):
            with self.subTest(saved=saved):
                self.file.write_text(saved)
                before = self.file.read_bytes()
                result = self.run_library("write_env A new\necho went on")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("nothing was changed", result.stdout)
                self.assertNotIn("went on", result.stdout)
                self.assertEqual(self.file.read_bytes(), before)
                read = self.run_library('rc=0; _existing A || rc=$?; printf "rc=%s" "$rc"')
                self.assertEqual(read.returncode, 0, read.stderr)
                self.assertIn("rc=2", read.stdout)
                self.assertNotIn("inside", read.stdout)
        self.only(".env")

    def test_an_unquoted_value_with_a_quote_or_backslash_is_refused(self):
        """An unquoted value holding a quote or a backslash can open a multiline
        value or escape a newline when the file is read, so the whole file is
        refused and the key is not read out of the continuation lines."""
        for saved in ('B=prefix"first\nA=inside\nEND=last"\n',
                      "B=prefix'first\nA=inside\nEND=last'\n",
                      "B=line1\\\nA=inside\n"):
            with self.subTest(saved=saved):
                self.file.write_text(saved)
                before = self.file.read_bytes()
                result = self.run_library("write_env A new\necho went on")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("nothing was changed", result.stdout)
                self.assertNotIn("went on", result.stdout)
                self.assertEqual(self.file.read_bytes(), before)
                read = self.run_library('rc=0; _existing A || rc=$?; printf "rc=%s" "$rc"')
                self.assertEqual(read.returncode, 0, read.stderr)
                self.assertIn("rc=2", read.stdout)
                self.assertNotIn("inside", read.stdout)
        self.only(".env")

    def test_an_unquoted_value_with_a_backtick_or_dollar_is_refused(self):
        """An unquoted value holding a backtick or $ can open a multiline value
        (`...`, $(...), $'...'), so the whole file is refused and no key is read
        out of the continuation lines."""
        for saved in (b"B=`first\nA=inside\nEND=last`\n",
                      b"B=$(first\nA=inside\nEND=last)\n",
                      b"B=$'first\nA=inside\nEND=last'\n"):
            with self.subTest(saved=saved):
                self.file.write_bytes(saved)
                before = self.file.read_bytes()
                result = self.run_library("write_env A new\necho went on")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("nothing was changed", result.stdout)
                self.assertNotIn("went on", result.stdout)
                self.assertEqual(self.file.read_bytes(), before)
                read = self.run_library('rc=0; _existing A || rc=$?; printf "rc=%s" "$rc"')
                self.assertEqual(read.returncode, 0, read.stderr)
                self.assertIn("rc=2", read.stdout)
                self.assertNotIn("inside", read.stdout)
        self.only(".env")

    def test_a_file_with_nul_bytes_is_refused_and_not_read(self):
        """A NUL byte (binary or UTF-16 file) makes the whole file unreadable:
        write_env changes nothing, and no key is read out of it."""
        self.file.write_bytes(b"A=x\x00y\nB='keep'\n")
        before = self.file.read_bytes()
        result = self.run_library("write_env A new\necho went on")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("nothing was changed", result.stdout)
        self.assertNotIn("went on", result.stdout)
        self.assertEqual(self.file.read_bytes(), before)
        for key in ("A", "B"):
            with self.subTest(key=key):
                read = self.run_library(f'rc=0; _existing {key} || rc=$?; printf "rc=%s" "$rc"')
                self.assertEqual(read.returncode, 0, read.stderr)
                self.assertIn("rc=2", read.stdout)
                for fragment in ("x", "y", "keep"):
                    self.assertNotIn(fragment, read.stdout)
        self.only(".env")

    def test_a_latin1_byte_in_an_unrelated_setting_is_preserved(self):
        """A Latin-1 byte (0xE9) is not UTF-8, so under a UTF-8 locale grep can
        mistake the file for binary and drop unrelated lines. Validation and
        the greps must run in the C locale; write_env replaces only this key's
        line and keeps the other setting byte-for-byte."""
        for saved, expected in ((b"B='caf\xe9'\nA='old'\n", b"B='caf\xe9'\nA='new'\n"),
                                (b"B=caf\xe9\nA='old'\n", b"B=caf\xe9\nA='new'\n")):
            with self.subTest(saved=saved):
                self.file.write_bytes(saved)
                result = self.run_library("write_env A new", LC_ALL="C.UTF-8")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(self.file.read_bytes(), expected)
        self.only(".env")

    def test_an_existing_single_line_value_is_still_replaced(self):
        """Balanced single- and double-quoted values and unquoted ones are still updated."""
        for saved in ("A='it'\\''s'\n", 'A="plain"\n', "A=unquoted\n", "A=''\n", 'A="a\\"b"\n'):
            with self.subTest(saved=saved):
                self.file.write_text(saved)
                result = self.run_library("write_env A new")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(self.file.read_text(), "A='new'\n")
        self.only(".env")

    def test_a_link_stays_and_the_file_becomes_private(self):
        real = self.base / "real folder"
        real.mkdir()
        (real / "settings").write_text("# ours\nA=one\n")
        (real / "settings").chmod(0o644)
        self.file.symlink_to("real folder/settings")
        self.assertEqual(self.run_library("write_env B two").returncode, 0)
        self.assertTrue(self.file.is_symlink())
        self.assertEqual((real / "settings").read_text(), "# ours\nA=one\nB='two'\n")
        self.assertEqual((real / "settings").stat().st_mode & 0o777, 0o600)
        self.assertEqual(os.listdir(real), ["settings"])
        (real / "settings").unlink()  # a link to a file that does not exist yet
        self.assertEqual(self.run_library("write_env B two").returncode, 0)
        self.assertEqual((real / "settings").read_text(), "B='two'\n")
        self.only(".env", "real folder")

    def test_only_a_file_that_git_ignores_and_does_not_track_is_written(self):
        repo = self.repo("project")
        self.assertEqual(self.run_library("write_env A one", str(repo / ".env")).returncode, 0)
        self.assertEqual((repo / ".env").read_text(), "A='one'\n")
        self.refused(repo / "settings")
        self.refused(repo / "[a-z]*")  # a name, not a pattern
        self.refused(self.repo("tracked", ".env\n", [".env"]) / ".env")  # its rule changes nothing

    def test_the_repository_of_the_real_file_decides(self):
        here, other = self.repo("here"), self.repo("other", "secret\n", ["tracked"])
        link = here / ".env"
        for name, saved in (("secret", True), ("open", False), ("tracked", False)):
            with self.subTest(name):
                link.symlink_to(f"../other/{name}")
                if saved:
                    self.assertEqual(self.run_library("write_env A one", str(link)).returncode, 0)
                    self.assertEqual((other / name).read_text(), "A='one'\n")
                    self.assertTrue(link.is_symlink())
                else:
                    self.refused(other / name, link)
                link.unlink()
        # The settings of a Git hook name another repository, where the same name is ignored.
        self.refused(other / ".env", GIT_DIR=str(here / ".git"), GIT_WORK_TREE=str(here))

    def nested(self, name, outer_ignore, inner_ignore=".env\n", outer_tracked=()):
        """An outer repository with an inner one in its "inner" folder.

        Files the outer repository should track are written and added before the
        inner repository exists, because Git refuses to track files inside one.
        The inner repository's ignore rule goes into .git/info/exclude: a nested
        .gitignore would also be read by the outer repository's check-ignore.
        """
        outer = self.repo(name, outer_ignore)
        inner = outer / "inner"
        inner.mkdir()
        for file in outer_tracked:
            (inner / file).write_text("A=old\n")
        if outer_tracked:
            subprocess.run(["git", "add", "-f", *[f"inner/{f}" for f in outer_tracked]],
                           cwd=outer, env=CLEAN, check=True)
        subprocess.run(["git", "init", "-q"], cwd=inner, env=CLEAN, check=True)
        (inner / ".git/info/exclude").write_text(inner_ignore)
        return outer, inner

    def test_a_nested_repository_does_not_hide_the_outer_one(self):
        # The outer repository tracks inner/.env, although the inner one ignores it.
        _, inner = self.nested("tracked", "*.log\n", outer_tracked=[".env"])
        self.refused(inner / ".env")
        # The outer repository does not ignore inner/.env, although the inner one does.
        _, inner = self.nested("not-ignored", "*.log\n")
        self.refused(inner / ".env")
        # Both repositories ignore the file and do not track it: allowed.
        _, inner = self.nested("both-ignore", "inner/\n")
        result = self.run_library("write_env A one", str(inner / ".env"))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((inner / ".env").read_text(), "A='one'\n")

    def test_a_broken_outer_git_refuses_despite_a_fine_inner_one(self):
        outer, inner = self.nested("broken", "inner/\n")
        shutil.rmtree(outer / ".git")
        (outer / ".git").write_text("gitdir: gone\n")
        self.refused(inner / ".env")

    def test_a_git_that_cannot_answer_counts_as_no(self):
        broken = self.base / "broken"
        (broken / "deep").mkdir(parents=True)
        (broken / ".git").write_text("gitdir: gone\n")
        self.refused(broken / "deep/.env")
        repo = self.repo("project")
        (repo / ".git/index").write_text("no index")
        self.refused(repo / ".env")
        (self.base / "bin").mkdir()
        (self.base / "bin/git").write_text("#!/bin/sh\nexit 127\n")
        (self.base / "bin/git").chmod(0o755)
        self.refused(self.base / ".env", PATH=f"{self.base}/bin:{os.environ['PATH']}")

    def test_git_never_sees_the_temporary_file(self):
        repo = self.repo("project")
        (self.base / "bin").mkdir()
        (self.base / "bin/mv").write_text('#!/bin/sh\nls -A "$(dirname "$3")" > ../seen; git status --porcelain -uall >> ../seen; exit 1\n')
        (self.base / "bin/mv").chmod(0o755)
        result = self.run_library(f"cd '{repo}'\nwrite_env A one", PATH=f"{self.base}/bin:{os.environ['PATH']}")
        self.assertIn("is unchanged", result.stdout)
        self.assertEqual((self.base / "seen").read_text(), ".gitignore\nnew\nA  .gitignore\n")
        self.assertEqual(sorted(os.listdir(repo)), [".git", ".gitignore"])

    def test_links_are_followed_without_readlink_f(self):
        (self.base / "bin").mkdir()
        old = self.base / "bin/readlink"  # as on older macOS
        old.write_text(f'#!/bin/sh\n[ "$1" = -f ] && exit 1\nexec {shutil.which("readlink")} "$@"\n')
        old.chmod(0o755)
        path = f"{self.base}/bin:{os.environ['PATH']}"
        (self.base / "far").mkdir()
        (self.base / "far/next").symlink_to("settings")
        for first in ("far/next", self.base / "far/next"):
            with self.subTest(first):
                self.file.symlink_to(first)
                self.assertEqual(self.run_library("write_env A one", PATH=path).returncode, 0)
                self.assertTrue(self.file.is_symlink() and (self.base / "far/next").is_symlink())
                self.assertEqual((self.base / "far/settings").read_text(), "A='one'\n")
                (self.base / "far/settings").unlink()
                self.file.unlink()
        self.file.symlink_to(".env")  # a circle
        result = self.run_library("write_env A one", PATH=path)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("nothing was changed", result.stdout)
        self.assertTrue(self.file.is_symlink())
        self.only(".env", "bin", "far")

    def test_a_failure_keeps_every_saved_value(self):
        saved = "".join(f"KEY{n}='made up {'x' * 100}'\n" for n in range(200))
        broken = 'mkdir bin; printf "#!/bin/sh\\nexit 1\\n" > bin/{0}; chmod +x bin/{0}; PATH="$PWD/bin:$PATH"\n'
        for title, prepare in {
            "full disk": "trap '' XFSZ; ulimit -f 4\n",    # the write fails
            "interrupted": "ulimit -f 4\n",                 # a signal ends it in the middle of the write
            "no temporary file": broken.format("mktemp"),
            "no rename": broken.format("mv"),
        }.items():
            with self.subTest(title):
                self.file.write_text(saved)
                self.file.chmod(0o640)
                result = self.run_library(prepare + "write_env NEW value\necho went on")
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn("went on", result.stdout)
                self.assertIn("is unchanged", result.stdout)
                self.assertEqual(self.file.read_text(), saved)
                self.assertEqual(self.file.stat().st_mode & 0o777, 0o640)
                shutil.rmtree(self.base / "bin", ignore_errors=True)
                self.only(".env")

    def test_a_file_that_cannot_be_read_is_not_replaced(self):
        self.file.mkdir()
        result = self.run_library("write_env A one")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("couldn't read or change", result.stdout)
        self.assertTrue(self.file.is_dir())
        self.only(".env")


if __name__ == "__main__":
    unittest.main()
