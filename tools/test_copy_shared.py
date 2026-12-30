#!/usr/bin/env python3
"""Tests for tools/copy_shared.py. Uses temporary Git repositories and made-up files."""

import ast
import contextlib
import io
import json
import os
import resource
import shutil
import sys
import tempfile
import tomllib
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
        self.put(self.master, ".agents/publishing.md", "publishing 1\n")
        self.put(self.master, ".agents/dependencies.md", "dependencies 1\n")
        self.put(self.master, ".agents/skills/README.md", "table 1\n")
        self.put(self.master, ".agents/skills/podman/SKILL.md", "podman 1\n")
        self.put(self.master, ".agents/skills/retired/SKILL.md", "retired\n")
        self.save(self.master)
        self.put(self.project, "AGENTS.md", "# Rules\n\nfirst\n\n" + OWN)
        self.put(self.project, ".agents/skills/wrap-up/SKILL.md", "ours\n")
        self.put(self.project, ".claude/skills/new/SKILL.md", "ours too\n")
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
                self.assertEqual((self.project / ".claude/skills/new/SKILL.md").read_text(), "ours too\n")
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
        for name in ("AGENTS.md", ".agents/routing.md", ".agents/publishing.md", ".agents/dependencies.md",
                     ".agents/skills/README.md",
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
        shutil.rmtree(self.project / ".claude")
        (self.project / ".claude").symlink_to(outside)
        self.save(self.project)
        self.refused(".claude is a link", "--skills", "links")
        self.assertEqual(list(outside.iterdir()), [])

    def test_the_master_copy_itself_is_refused(self):
        self.project = self.master
        self.refused("master copy itself", "--skills", "links")
        self.refused("master copy itself", "--skills", "links", "--try")

    def test_wrong_kinds_of_files_stop_the_copy_before_it_writes(self):
        outside = self.base / "outside.txt"
        record, table = copy_shared.RECORD, ".agents/skills/README.md"
        cases = {
            "record links outside": (record, lambda p: p.symlink_to(outside)),
            "record is a folder": (record, lambda p: self.put(p, "x", "x")),
            "record of another tool": (record, lambda p: p.write_text("{}")),
            "table is a broken link": (table, lambda p: p.symlink_to(outside)),
            "table is a folder": (table, lambda p: self.put(p, "x", "x")),
            "routing is a folder": (".agents/routing.md", lambda p: self.put(p, "x", "x")),
            "skill file is an empty folder": (".agents/skills/podman/SKILL.md", lambda p: p.mkdir()),
            "links folder is a file": (".claude/skills", lambda p: p.write_text("x")),
            "links parent is a file": (".claude", lambda p: p.write_text("x")),
        }
        for title, (name, make) in cases.items():
            with self.subTest(title):
                self.setUp()
                self.update_master()
                outside = self.base / "outside.txt"
                path = self.project / name
                if name.startswith(".claude"):
                    shutil.rmtree(self.project / ".claude")
                path.parent.mkdir(parents=True, exist_ok=True)
                make(path)
                if git(self.project, "status", "--porcelain").stdout:  # Git does not see an empty folder.
                    self.save(self.project)
                self.refused(name, "--skills", "links")
                self.assertFalse(outside.exists())
                self.assertIn("first", (self.project / "AGENTS.md").read_text())

    def test_a_detached_checkout_is_refused_but_a_worktree_works(self):
        git(self.project, "switch", "--detach")
        self.refused("no branch", "--skills", "links")
        git(self.project, "worktree", "add", "-b", "other", str(self.base / "tree"))
        self.project = self.base / "tree"
        code, out = self.copy("--skills", "links")
        self.assertEqual(code, 0, out)

    def test_unusual_file_names_are_recognised(self):
        for name in ('.agents/skills/q"s/SKILL.md', ".agents/skills/podman/a\tb\u00e4.md",
                     ".agents/skills/podman/.claude/skills/nested.md"):
            self.put(self.master, name, "odd 1\n")
        self.save(self.master)
        self.put(self.project, '.agents/skills/q"s/SKILL.md', "ours\n")
        self.save(self.project)
        self.refused('q"s', "--skills", "copies")
        git(self.project, "rm", "-rq", '.agents/skills/q"s')
        self.save(self.project)
        self.first_copy("copies")
        self.update_master()
        code, out = self.copy()
        self.assertEqual(code, 0, out)

    def test_the_mode_is_remembered_and_a_mix_needs_a_choice(self):
        self.first_copy("copies")
        shutil.rmtree(self.project / ".claude")
        self.save(self.project)
        code, out = self.copy()
        self.assertEqual(code, 0, out)
        self.assertFalse((self.project / ".claude/skills/podman").is_symlink())
        shutil.rmtree(self.project / ".claude/skills/podman")
        (self.project / ".claude/skills/podman").symlink_to("../../.agents/skills/podman")
        (self.project / copy_shared.RECORD).unlink()
        self.save(self.project)
        self.refused("both links and copies")

    def test_a_hard_link_to_another_place_is_not_written_through(self):
        self.first_copy("copies")
        outside = self.base / "outside.md"
        os.link(self.project / ".agents/routing.md", outside)
        self.put(self.master, ".agents/routing.md", "routes 2\n")
        self.save(self.master)
        self.assertEqual(self.copy()[0], 0)
        self.assertEqual(outside.read_text(), "routes 1\n")

    def test_a_failed_write_keeps_the_old_file(self):
        path = self.base / "folder" / "rules.md"
        copy_shared.write(path, b"old\n", 0o755)
        old_limit = resource.getrlimit(resource.RLIMIT_FSIZE)
        resource.setrlimit(resource.RLIMIT_FSIZE, (4096, old_limit[1]))  # like a full disk
        try:
            with self.assertRaises(OSError):
                copy_shared.write(path, b"x" * 100_000)
        finally:
            resource.setrlimit(resource.RLIMIT_FSIZE, old_limit)
        self.assertEqual((path.read_text(), path.stat().st_mode & 0o777), ("old\n", 0o755))
        self.assertEqual(os.listdir(path.parent), [path.name])

    def test_new_places_that_git_ignores_stop_the_copy(self):
        self.add_check(1)
        for rule, mode, named in ((".agents/hooks/", "links", ".agents/hooks/quota-start.sh"), (".vibe/", "links", ".vibe/hooks.toml"),
                                  ("shared.json", "links", copy_shared.RECORD), (".claude/skills/podman", "links", ".claude/skills/podman"),
                                  (".claude/skills/podman/", "copies", ".claude/skills/podman/SKILL.md"), (".agents/", "copies", "more")):
            with self.subTest(rule):
                self.put(self.project, ".gitignore", rule + "\n")
                self.save(self.project)
                self.refused(named, "--skills", mode)
                self.assertFalse((self.project / ".agents/routing.md").exists())
        self.put(self.project, ".gitignore", "")
        self.save(self.project)
        self.first_copy("copies")
        self.put(self.project, ".gitignore", ".agents/\n.claude/\n.vibe/\n")  # Git goes on with files it tracks.
        self.save(self.project)
        self.put(self.master, ".agents/routing.md", "routes 2\n")
        self.save(self.master)
        code, out = self.copy()
        self.assertEqual(code, 0, out)

    def test_a_change_that_git_was_told_to_hide_stops_the_copy(self):
        self.first_copy("copies")
        self.update_master()
        for name in ("AGENTS.md", ".agents/routing.md", ".claude/skills/podman/SKILL.md"):
            for on, off in (("--skip-worktree", "--no-skip-worktree"), ("--assume-unchanged", "--no-assume-unchanged")):
                with self.subTest(name=name, flag=on):
                    path = self.project / name
                    old = path.read_bytes()
                    self.assertEqual(git(self.project, "update-index", on, name).returncode, 0)
                    path.write_bytes(b"ours\n" + old)
                    self.refused(f"Git hides changes to {name}")
                    self.assertEqual(path.read_bytes(), b"ours\n" + old)
                    path.write_bytes(old)
                    git(self.project, "update-index", off, name)
        git(self.project, "sparse-checkout", "set", "docs")
        self.refused("Git hides changes to .agents/")
        git(self.project, "sparse-checkout", "disable")
        code, out = self.copy()
        self.assertEqual(code, 0, out)

    def test_a_project_can_switch_between_links_and_copies(self):
        self.first_copy("links")
        # Git tracks the link, but would ignore the files that replace it.
        for place, rule in ((".gitignore", ".claude/skills/podman"), (".claude/skills/.gitignore", "podman/"),
                            (".git/info/exclude", ".claude/skills/podman/SKILL.md")):
            with self.subTest(place):
                self.put(self.project, place, rule + "\n")
                self.save(self.project)
                self.refused(".claude/skills/podman/SKILL.md", "--skills", "copies")
                self.put(self.project, place, "")
        self.first_copy("copies")
        copied = self.project / ".claude/skills/podman"
        self.assertFalse(copied.is_symlink())
        self.assertEqual((copied / "SKILL.md").read_text(), "podman 1\n")
        self.assertIn(".claude/skills/podman/SKILL.md", git(self.project, "ls-files").stdout)
        self.first_copy("links")
        self.assertTrue(copied.is_symlink())

    def test_a_trial_works_with_its_own_branch_name_and_tracked_tools(self):
        self.put(self.project, ".tools/scan", "tracked\n")
        self.put(self.project, "Makefile", "check:\n\t@test -f .tools/scan\n")
        self.save(self.project)
        git(self.project, "switch", "-c", "copy-try")
        code, out = self.copy("--skills", "links", "--try")
        self.assertEqual(code, 0, out)

    def test_make_never_runs_or_changes_the_values(self):
        makefile = Path(copy_shared.__file__).resolve().parent.parent / "Makefile"
        (self.master / "tools").mkdir()
        self.put(self.master, "tools/copy_shared.py", "import sys\nprint(sys.argv[1:])\n")
        shutil.copy(makefile, self.master / "Makefile")
        marker = self.base / "marker"
        for value in (f"`touch {marker}`", f"$(shell touch {marker})", "/tmp/project$1", f"\";touch {marker};\"", "-dash", "a b'\"c", ""):
            for target in ("copy", "copy-try"):
                with self.subTest(value=value, target=target):
                    result = run("make", "--no-print-directory", "-C", str(self.master), target, "TO=" + value,
                                 "REF=" + (value or "x"), "SKILLS=" + value)
                    self.assertFalse(marker.exists())
                    if "$" in value:
                        self.assertIn("dollar sign", result.stderr)
                        continue
                    self.assertEqual(result.returncode, 0, result.stderr)
                    sent = ast.literal_eval(result.stdout)
                    self.assertEqual(sent[-2:], ["--", value])
                    self.assertIn("--ref=" + (value or "x"), sent)
                    self.assertEqual([a for a in sent if a.startswith("--skills")], ["--skills=" + value] if value else [])

    def test_personal_git_settings_do_not_hide_old_versions(self):
        self.first_copy("copies")
        # A stand-in for a signing program, so that Git shows a signature block for a commit.
        signer = self.base / "signer"
        signer.write_text("#!/bin/sh\ncat >/dev/null\ncase \"$*\" in *--verify*) echo 'Good signature' >&2;; *)\n"
                          "echo '[GNUPG:] SIG_CREATED ' >&2\n"
                          "printf '%s\\n' '-----BEGIN PGP SIGNATURE-----' '' 'x' '-----END PGP SIGNATURE-----';; esac\n")
        signer.chmod(0o755)
        for key, value in (("gpg.program", str(signer)), ("commit.gpgSign", "true"), ("log.showSignature", "true"),
                           ("diff.noprefix", "true"), ("color.ui", "always")):
            git(self.master, "config", key, value)
        for text in ("second", "third"):  # The second copy has to recognise the version of the first one.
            self.put(self.master, "AGENTS.md", f"# Rules\n\n{text}\n\n## 9. Master only\n")
            self.save(self.master)
            code, out = self.copy()
            self.assertEqual(code, 0, out)
            self.save(self.project)
        self.assertIn("Good signature", git(self.master, "log", "-1").stdout)
        self.put(self.master, ".agents/skills/aaa/SKILL.md", "shared\n")
        self.save(self.master)
        self.put(self.project, ".agents/skills/aaa/SKILL.md", "ours\n")
        self.save(self.project)
        self.refused(".agents/skills/aaa/SKILL.md")

    def test_a_submodule_in_the_shared_places_is_refused(self):
        for place, refused in ((".agents", True), (".claude", True), (".agents/skills", True), (".claude/skills", True),
                               (".agents/skills/podman", True), (".claude/skills/podman", True), (".claude/other", False)):
            with self.subTest(place):
                self.setUp()
                commit = git(self.master, "rev-parse", "HEAD").stdout.strip()
                git(self.project, "rm", "-rq", "--ignore-unmatch", place)
                shutil.rmtree(self.project / place, ignore_errors=True)
                git(self.project, "update-index", "--add", "--cacheinfo", f"160000,{commit},{place}")
                self.assertEqual(git(self.project, "commit", "-m", "chore: submodule").returncode, 0)
                (self.project / place).mkdir(parents=True)
                if refused:
                    self.refused(f"{place} is a Git submodule", "--skills", "links")
                    self.assertEqual(list((self.project / place).iterdir()), [])
                else:
                    code, out = self.copy("--skills", "links")
                    self.assertEqual(code, 0, out)

    def add_check(self, limit):
        """The quota check as the master has it: a shared script, and one entry per agent tool (ADR 0009)."""
        self.put(self.master, ".agents/hooks/quota-start.sh", f"#!/bin/sh\necho {limit}\n")
        self.put(self.master, ".claude/settings.json", json.dumps({"hooks": {"PreToolUse": [
            {"matcher": f"start{limit}", "hooks": [{"type": "command", "command": "sh x/.agents/hooks/quota-start.sh"}]}]}}))
        self.put(self.master, ".agents/hooks.json", json.dumps({"quota-start": {"PreToolUse": [
            {"matcher": f"start{limit}", "hooks": [{"command": "sh .agents/hooks/quota-start.sh"}]}]}}))
        self.put(self.master, ".vibe/hooks.toml", f'[[hooks]]\nname = "quota-start"\nmatch = "start{limit}"\n'
                 'command = "sh .agents/hooks/quota-start.sh"\n')
        self.save(self.master)

    def test_the_quota_check_joins_the_projects_own_settings(self):
        own_hook = {"matcher": "Bash", "hooks": [{"type": "command", "command": "ours"}]}
        self.put(self.project, ".claude/settings.json", json.dumps(
            {"permissions": {"allow": ["Read"], "deny": []}, "hooks": {"PreToolUse": [own_hook], "Stop": []}}))
        self.put(self.project, ".vibe/hooks.toml", '# ours\n[[hooks]]\nname = "ours"\ncommand = "ours"\n')
        self.save(self.project)
        for limit in (1, 2):  # The second copy replaces the old entry instead of adding another one.
            self.add_check(limit)
            self.first_copy("links")
            claude = json.loads((self.project / ".claude/settings.json").read_text())
            self.assertEqual(claude["permissions"], {"allow": ["Read"], "deny": []})
            self.assertEqual(claude["hooks"]["Stop"], [])
            self.assertEqual([g["matcher"] for g in claude["hooks"]["PreToolUse"]], ["Bash", f"start{limit}"])
            self.assertEqual(list(json.loads((self.project / ".agents/hooks.json").read_text())), ["quota-start"])
            vibe = (self.project / ".vibe/hooks.toml").read_text()
            self.assertEqual([h["name"] for h in tomllib.loads(vibe)["hooks"]], ["ours", "quota-start"])
            self.assertTrue(vibe.startswith("# ours\n") and f"start{limit}" in vibe)
            self.assertTrue(os.access(self.project / ".agents/hooks/quota-start.sh", os.R_OK))
        code, out = self.copy()
        self.assertEqual((code, git(self.project, "status", "--porcelain").stdout), (0, ""), out)

    def test_the_projects_own_hooks_near_the_quota_check_stay(self):
        own = {"matcher": "x", "hooks": [{"type": "command", "command": "sh .agents/hooks/quota-start.sh.backup"}]}
        after = {"quota-start": {"PostToolUse": [{"hooks": [{"command": "ours"}]}]}, "ours": {"PreToolUse": []}}
        self.put(self.project, ".claude/settings.json", json.dumps({"hooks": {"PreToolUse": [own]}}))
        self.put(self.project, ".agents/hooks.json", json.dumps(after))
        self.put(self.project, ".vibe/hooks.toml", '[[hooks]]\nname = "quota-start"\ncommand = "ours"\n')
        self.save(self.project)
        for limit in (1, 2):
            self.add_check(limit)
            self.first_copy("links")
            claude = json.loads((self.project / ".claude/settings.json").read_text())["hooks"]["PreToolUse"]
            self.assertEqual((claude[0], len(claude)), (own, 2))
            gemini = json.loads((self.project / ".agents/hooks.json").read_text())
            self.assertEqual(gemini["quota-start"]["PostToolUse"], after["quota-start"]["PostToolUse"])
            self.assertEqual(gemini["quota-start"]["PreToolUse"][0]["matcher"], f"start{limit}")
            self.assertEqual((len(gemini["quota-start"]["PreToolUse"]), gemini["ours"]), (1, after["ours"]))
            vibe = tomllib.loads((self.project / ".vibe/hooks.toml").read_text())["hooks"]
            self.assertEqual([h["command"] for h in vibe], ["ours", "sh .agents/hooks/quota-start.sh"])

    def test_the_first_unsafe_claude_entry_is_replaced_or_stops_the_copy(self):
        name = ".claude/settings.json"
        entry = lambda **hook: json.dumps({"hooks": {"PreToolUse": [{"matcher": "start", "hooks": [{"type": "command", **hook}]}]}})
        script = "x/.agents/hooks/quota-start.sh"
        changed = f"changed the entry of the quota check in {name}"
        for own, message in (({"args": [script]}, None), ({"args": ["x/.agents/hooks/./quota-start.sh"]}, changed),
                             ({}, "only a shell"), ({"args": [script + ".local", "claude"]}, "only a shell")):
            with self.subTest(own):
                self.setUp()
                self.add_check(1)
                self.put(self.master, name, entry(command="sh", args=[script]))
                self.save(self.master)
                self.refused("would have a hook whose command is only a shell", "--skills", "links")
                self.put(self.master, name, entry(command="sh x/.agents/hooks/quota-start.sh"))
                self.put(self.master, ".grok/hooks/quota-start.json", entry(command="sh x/.agents/hooks/quota-start.sh grok"))
                self.save(self.master)
                self.put(self.project, name, entry(command="sh", **own))
                self.save(self.project)
                if message:
                    self.refused(message, "--skills", "links")
                    continue
                self.first_copy("links")
                self.assertEqual((self.project / name).read_text().count("quota-start.sh"), 1)
                self.assertNotIn("args", (self.project / name).read_text())
                self.assertTrue((self.project / ".grok/hooks/quota-start.json").is_file())

    def test_an_old_master_without_settings_leaves_no_unsafe_hook(self):
        for command, stops in (("sh", True), ("/bin/bash", True), ("test -x /bin/sh", False), ("sh ours.sh", False)):
            with self.subTest(command):
                self.setUp()
                self.put(self.project, ".claude/settings.json", json.dumps({"hooks": {"PreToolUse": [{"hooks": [{"command": command, "args": ["x"]}]}]}}))
                self.save(self.project)
                self.refused("only a shell", "--skills", "links") if stops else self.first_copy("links")
            with self.subTest(command, file="toml"):
                self.setUp()
                self.put(self.project, ".vibe/hooks.toml", f'[[hooks]]\nname = "ours"\ncommand = "{command}"\n')
                self.save(self.project)
                self.refused("only a shell", "--skills", "links") if stops else self.first_copy("links")

    def test_a_linked_hooks_folder_is_never_read(self):
        self.add_check(1)
        self.first_copy("links")
        outside = self.base / "outside"
        shutil.move(self.project / ".agents/hooks", outside)
        (self.project / ".agents/hooks").symlink_to(outside)
        self.save(self.project)
        self.refused(".agents/hooks is a link")

    def test_a_private_settings_file_stays_private(self):
        self.add_check(1)
        path = self.project / ".claude/settings.json"
        self.put(self.project, ".claude/settings.json", "{}")
        self.save(self.project)
        path.chmod(0o600)
        self.first_copy("links")
        self.assertIn("quota-start.sh", path.read_text())
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)

    def test_other_line_ends_in_the_vibe_settings(self):
        name = ".vibe/hooks.toml"
        for change in (lambda t: t.rstrip("\n"), lambda t: t.replace("\n", "\r\n")):
            self.setUp()
            self.add_check(1)
            self.first_copy("links")
            path = self.project / name
            path.write_bytes(change(path.read_text()).encode())
            self.save(self.project)
            self.add_check(2)
            self.first_copy("links")
            hook, = tomllib.loads(path.read_bytes().decode())["hooks"]
            self.assertEqual(hook["match"], "start2")

    def test_an_entry_of_the_check_changed_in_the_project_stops_the_copy(self):
        for name in (".claude/settings.json", ".agents/hooks.json", ".vibe/hooks.toml"):
            with self.subTest(name):
                self.setUp()
                self.add_check(1)
                self.first_copy("links")
                self.put(self.project, name, (self.project / name).read_text().replace("start1", "start1|ours"))
                self.save(self.project)
                self.add_check(2)
                self.refused(f"changed the entry of the quota check in {name}")

    def test_settings_that_cannot_be_read_stop_the_copy(self):
        self.add_check(1)
        self.put(self.project, ".claude/settings.json", "{ // a comment\n}\n")
        self.save(self.project)
        self.refused("cannot add the quota check to .claude/settings.json", "--skills", "links")

    def test_a_check_script_changed_in_the_project_stops_the_copy(self):
        self.add_check(1)
        self.first_copy("links")
        self.put(self.project, ".agents/hooks/quota-start.sh", "exit 0\n")
        self.save(self.project)
        self.refused(".agents/hooks/quota-start.sh")

    def test_a_missing_project_is_refused(self):
        with contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(copy_shared.main([""]), 1)
        self.assertIn("name the project folder", out.getvalue())

    def test_only_committed_files_of_the_master_are_copied(self):
        self.put(self.master, ".agents/routing.md", "not committed\n")
        self.first_copy("links")
        self.assertEqual((self.project / ".agents/routing.md").read_text(), "routes 1\n")

    def test_rules_that_get_too_long_for_gemini_are_copied_with_a_note(self):
        shared = len("# Rules\n\nfirst\n\n")
        for extra, note in ((0, False), (1, True)):
            with self.subTest(extra=extra):
                self.setUp()
                own = "## 9. Ours\n"
                own += "x" * (24000 + extra - shared - len(own))
                self.put(self.project, "AGENTS.md", "# Rules\n\nfirst\n\n" + own)
                self.save(self.project)
                code, out = self.copy("--skills", "links")
                self.assertEqual(code, 0, out)
                self.assertEqual("NOTE:" in out, note, out)
                self.assertEqual("Make it 1 bytes shorter" in out, note, out)
                self.assertTrue((self.project / "AGENTS.md").read_text().endswith(own))

    def test_the_files_next_to_the_rules_are_copied(self):
        self.first_copy("links")
        for name in ("publishing", "dependencies"):
            self.assertEqual((self.project / f".agents/{name}.md").read_text(), f"{name} 1\n")

    def test_a_trial_runs_the_checks_and_leaves_the_project_alone(self):
        for command, expected in (("grep -q podman .agents/skills/podman/SKILL.md", 0), ("false", 1)):
            with self.subTest(command):
                self.put(self.project, "Makefile", f"check:\n\t@test -z \"$$TO$$REF$$SKILLS\"\n\t@{command}\n")
                self.save(self.project)
                script = Path(copy_shared.__file__)
                (self.master / "tools").mkdir(exist_ok=True)
                shutil.copy(script, self.master / "tools" / script.name)
                with mock.patch.dict(os.environ, TO="a", REF="b", SKILLS="c"):
                    result = run("python3", str(self.master / "tools" / script.name), str(self.project),
                                 "--ref", "main", "--skills", "links", "--try")
                self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
                self.assertIn("checks " + ("FAILED" if expected else "passed"), result.stdout)
                self.assertEqual(git(self.project, "status", "--porcelain").stdout, "")
                self.assertFalse((self.project / ".agents/routing.md").exists())


if __name__ == "__main__":
    unittest.main()
