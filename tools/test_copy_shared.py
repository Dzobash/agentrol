#!/usr/bin/env python3
"""Tests for tools/copy_shared.py. Uses temporary Git repositories and made-up files."""

import contextlib
import io
import json
import os
import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import copy_shared  # noqa: E402
from test_check import git, run  # noqa: E402

OWN = "## 9. Project rules\n\nonly ours\n"


class CopyTest(unittest.TestCase):
    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="copytest-")).resolve()
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.master, self.project = self.base / "master", self.base / "project"
        for repo in (self.master, self.project):
            repo.mkdir()
            git(repo, "init", "-b", "main")
            git(repo, "config", "user.name", "Test Builder")
            git(repo, "config", "user.email", "builder@example.com")
        self.put(self.master, "AGENTS.md", "# Rules\n\nfirst\n\n## 9. Master only\n")
        self.put(self.master, ".agents/routing.md", "routes 1\n")
        self.put(self.master, ".agents/skills/README.md", "table 1\n")
        self.put(self.master, ".agents/skills/podman/SKILL.md", "podman 1\n")
        self.put(self.master, ".agents/skills/retired/SKILL.md", "retired\n")
        self.save(self.master)
        self.put(self.project, "AGENTS.md", "# Rules\n\nfirst\n\n" + OWN)
        self.put(self.project, ".agents/skills/wrap-up/SKILL.md", "ours\n")
        self.save(self.project)
        git(self.project, "switch", "-c", "sync")

    def put(self, repo, name, text):
        path = repo / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)

    def save(self, repo):
        git(repo, "add", "-A")
        self.assertEqual(git(repo, "commit", "-m", "chore: save").returncode, 0)

    def copy(self, *args):
        out = io.StringIO()
        with mock.patch.object(copy_shared, "ROOT", self.master), contextlib.redirect_stdout(out):
            code = copy_shared.main([str(self.project), "--ref", "main", *args])
        return code, out.getvalue()

    def refused(self, text, *args):
        before = git(self.project, "status", "--porcelain", "--ignored").stdout
        code, out = self.copy(*args)
        self.assertEqual(code, 1, out)
        self.assertIn(text, out)
        self.assertEqual(git(self.project, "status", "--porcelain", "--ignored").stdout, before)

    def first_copy(self, mode):
        code, out = self.copy("--skills", mode)
        self.assertEqual(code, 0, out)
        self.save(self.project)

    def update_master(self):
        self.put(self.master, "AGENTS.md", "# Rules\n\nsecond\n\n## 9. Master only\n")
        self.put(self.master, ".agents/skills/podman/SKILL.md", "podman 2\n")
        self.put(self.master, ".agents/skills/fresh/run.sh", "echo hi\n")
        (self.master / ".agents/skills/fresh/run.sh").chmod(0o755)
        git(self.master, "rm", "-rq", ".agents/skills/retired")
        self.save(self.master)

    def test_first_copy_and_update_in_both_modes(self):
        for mode in ("links", "copies"):
            with self.subTest(mode):
                self.setUp()
                self.first_copy(mode)
                self.update_master()
                code, out = self.copy()  # the mode is found from the project
                self.assertEqual(code, 0, out)
                self.assertEqual((self.project / "AGENTS.md").read_text(), "# Rules\n\nsecond\n\n" + OWN)
                self.assertEqual((self.project / ".agents/skills/wrap-up/SKILL.md").read_text(), "ours\n")
                for folder in (".agents/skills", ".claude/skills"):
                    self.assertEqual((self.project / folder / "podman/SKILL.md").read_text(), "podman 2\n")
                    self.assertTrue(os.access(self.project / folder / "fresh/run.sh", os.X_OK))
                    self.assertFalse(os.path.lexists(self.project / folder / "retired"))
                self.assertEqual((self.project / ".claude/skills/podman").is_symlink(), mode == "links")
                record = json.loads((self.project / copy_shared.RECORD).read_text())
                self.assertEqual(record["commit"], git(self.master, "rev-parse", "HEAD").stdout.strip())
                self.assertEqual(record["claude_skills"], mode)

    def test_a_shared_file_changed_in_the_project_stops_the_copy(self):
        self.first_copy("copies")
        self.update_master()
        for name in ("AGENTS.md", ".agents/routing.md", ".agents/skills/README.md",
                     ".agents/skills/podman/SKILL.md", ".claude/skills/podman/SKILL.md",
                     ".agents/skills/podman/extra.md", ".agents/skills/retired/SKILL.md"):
            with self.subTest(name):
                path = self.project / name
                old = path.read_text() if path.exists() else ""
                self.put(self.project, name, "local change\n" + old)
                self.save(self.project)
                self.refused(name)
                git(self.project, "revert", "--no-edit", "HEAD")

    def test_an_old_version_with_the_same_content_as_another_file_is_known(self):
        self.put(self.master, ".agents/skills/twin/SKILL.md", "podman 1\n")
        self.save(self.master)
        self.first_copy("copies")
        self.update_master()
        self.put(self.master, ".agents/skills/twin/SKILL.md", "twin 2\n")
        self.save(self.master)
        code, out = self.copy()
        self.assertEqual(code, 0, out)

    def test_an_own_skill_with_a_shared_name_is_not_overwritten(self):
        self.put(self.project, ".agents/skills/podman/SKILL.md", "our own podman\n")
        self.save(self.project)
        self.refused(".agents/skills/podman/SKILL.md", "--skills", "links")

    def test_unsafe_places_are_refused(self):
        self.refused("no shared skills yet")
        self.put(self.project, ".agents/skills/draft/SKILL.md", "not saved\n")
        self.refused("uncommitted", "--skills", "links")
        shutil.rmtree(self.project / ".agents/skills/draft")
        git(self.project, "switch", "main")
        self.refused("Create a branch first", "--skills", "links")
        git(self.project, "switch", "sync")
        outside = self.base / "outside"
        outside.mkdir()
        (self.project / ".claude").symlink_to(outside)
        self.save(self.project)
        self.refused(".claude is a link", "--skills", "links")
        self.assertEqual(list(outside.iterdir()), [])

    def test_the_master_copy_itself_is_refused(self):
        self.project = self.master
        self.refused("master copy itself", "--skills", "links")

    def test_only_committed_files_of_the_master_are_copied(self):
        self.put(self.master, ".agents/routing.md", "not committed\n")
        self.first_copy("links")
        self.assertEqual((self.project / ".agents/routing.md").read_text(), "routes 1\n")

    def test_a_trial_runs_the_checks_and_leaves_the_project_alone(self):
        for command, expected in (("grep -q podman .agents/skills/podman/SKILL.md", 0), ("false", 1)):
            with self.subTest(command):
                self.put(self.project, "Makefile", f"check:\n\t@{command}\n")
                self.save(self.project)
                script = Path(copy_shared.__file__)
                (self.master / "tools").mkdir(exist_ok=True)
                shutil.copy(script, self.master / "tools" / script.name)
                result = run("python3", str(self.master / "tools" / script.name), str(self.project),
                             "--ref", "main", "--skills", "links", "--try")
                self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
                self.assertEqual(git(self.project, "status", "--porcelain").stdout, "")
                self.assertFalse((self.project / ".agents/routing.md").exists())


if __name__ == "__main__":
    unittest.main()
