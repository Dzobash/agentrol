#!/usr/bin/env python3
"""Tests for tools/check.py. Uses temporary Git repositories and made-up data.

Private-looking values are built from pieces so that this file itself passes
the private-data check.
"""

import io
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402

REPO = Path(__file__).resolve().parent.parent

# A minimal Makefile so the copied pre-push hook ("exec make check") works.
TEMP_MAKEFILE = "check: check-docs\n\ncheck-docs:\n\tpython3 tools/check.py\n"


def clean_env(extra=None):
    # Hooks set GIT_DIR, GIT_INDEX_FILE, etc.; strip them so temporary repos never touch the real repo.
    # Also isolate from the user's global and system Git config (e.g. commit signing).
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    env["GIT_CONFIG_GLOBAL"] = os.devnull
    env["GIT_CONFIG_SYSTEM"] = os.devnull
    if extra:
        env.update(extra)
    return env


def run(*args, cwd=None, env=None):
    return subprocess.run(args, capture_output=True, text=True, cwd=cwd, env=clean_env(env))


def git(repo, *args, hooks=True, env=None):
    cmd = ["git", "-C", str(repo)]
    if not hooks:
        # Simulates history that was committed without the hooks active, so the
        # pre-push gate has to be the line of defense.
        cmd += ["-c", "core.hooksPath=.git/hooks"]
    return run(*cmd, *args, env=env)


class RouteTest(unittest.TestCase):
    def test_the_rules_and_the_program_say_the_same(self):
        text = (REPO / ".agents/routing.md").read_text()
        policy = json.loads((REPO / "tools/t3-quota-mcp/routes.json").read_text())
        self.assertEqual(check.check_routes(text, policy), [])
        for old, new in [(word, "changed") for word in ("two tasks", "takes one", "−15", "+20", "50%", "more than 10 points", "within 10 points", "(`haiku`)")] + [
                         ("`claude-opus-5-6`", "`other`"), ("| Anthropic |", "| Google |"), ("Claude Opus 5.6", "Claude"),
                         ("| `lead` |", "| `hard-lead` |"), ("| `opinion` |", "| `other` |"), ("`m5-flash` and `m5-nano` also", "`m5-nano` also"),
                         ("`sol@high`, `sonnet@high`", "`sonnet@high`, `sol@high`"),
                         ("core seats | `opus@high`", "core seats | `opus@medium`"),
                         ("`sonnet@medium` |\n| `hard-lead`", "`sonnet@medium`, `hosted-opus@high` |\n| `hard-lead`")]:
            with self.subTest(old=old):
                self.assertTrue(check.check_routes(text.replace(old, new), policy))
        policy["rows"]["lead"]["routes"].append("hosted-opus@high")
        self.assertTrue(check.check_routes(text, policy))


class RepoTest(unittest.TestCase):
    """A temporary Git repository with the real hooks and the real check.py."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="checktest-"))
        self.repo = self.base / "repo"
        self.remote = self.base / "remote.git"
        (self.repo / "tools").mkdir(parents=True)
        shutil.copy(REPO / "tools" / "check.py", self.repo / "tools" / "check.py")
        shutil.copytree(REPO / ".githooks", self.repo / ".githooks")
        (self.repo / "Makefile").write_text(TEMP_MAKEFILE)
        git(self.repo, "init", "-b", "main")
        run("git", "init", "--bare", "-b", "main", str(self.remote))
        git(self.repo, "config", "user.name", "Test Builder")
        git(self.repo, "config", "user.email", "builder@example.com")
        git(self.repo, "config", "core.hooksPath", ".githooks")
        git(self.repo, "remote", "add", "origin", str(self.remote))

    def tearDown(self):
        shutil.rmtree(self.base, ignore_errors=True)

    def commit(self, message, hooks=True, env=None):
        git(self.repo, "add", "-A")
        return git(self.repo, "commit", "-m", message, hooks=hooks, env=env)

    def output(self, result):
        return result.stdout + result.stderr


class IsolationTest(unittest.TestCase):
    def test_git_env_vars_do_not_affect_a_second_repository(self):
        base = Path(tempfile.mkdtemp(prefix="checkiso-"))
        try:
            other = base / "other"
            other.mkdir()
            git(other, "init", "-b", "main")
            git(other, "config", "user.name", "Other User")
            git(other, "config", "user.email", "other@example.com")
            # A commit starts maintenance in the background. Its lock file would come and go between the snapshots.
            git(other, "config", "maintenance.auto", "false")
            (other / "keep.txt").write_text("unchanged\n")
            git(other, "add", "keep.txt")
            self.assertEqual(git(other, "commit", "-m", "chore: keep").returncode, 0)

            def snapshot():
                objects = sorted(p.relative_to(other / ".git").as_posix()
                                 for p in (other / ".git" / "objects").rglob("*") if p.is_file())
                return (
                    git(other, "rev-parse", "HEAD").stdout,
                    git(other, "show-ref").stdout,
                    (other / ".git" / "HEAD").read_bytes(),
                    (other / ".git" / "config").read_bytes(),
                    (other / ".git" / "index").read_bytes(),
                    git(other, "status", "--short").stdout,
                    objects,
                )

            before = snapshot()
            env = clean_env({
                "GIT_DIR": str(other / ".git"),
                "GIT_INDEX_FILE": str(other / ".git" / "index"),
            })
            result = subprocess.run(
                [sys.executable, "-m", "unittest", "test_check.StagedTest.test_a_clean_staged_commit_passes"],
                cwd=Path(__file__).resolve().parent,
                env=env,
                capture_output=True,
                text=True,
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertEqual(snapshot(), before)
        finally:
            shutil.rmtree(base, ignore_errors=True)

    def test_global_gitconfig_does_not_affect_temp_repos(self):
        base = Path(tempfile.mkdtemp(prefix="checkcfg-"))
        try:
            (base / ".gitconfig").write_text("[commit]\n\tgpgsign = true\n[tag]\n\tgpgsign = true\n[gpg]\n\tprogram = /nonexistent/gpg\n")
            env = clean_env({"HOME": str(base)})
            result = subprocess.run(
                [sys.executable, "-m", "unittest", "test_check.StagedTest.test_a_clean_staged_commit_passes"],
                cwd=Path(__file__).resolve().parent,
                env=env,
                capture_output=True,
                text=True,
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        finally:
            shutil.rmtree(base, ignore_errors=True)


class StagedTest(RepoTest):
    def test_staged_content_is_checked_not_the_working_file(self):
        path = self.repo / "notes.md"
        path.write_text("the config lives in " + "/home/" + "er" + "in\n")
        git(self.repo, "add", "notes.md")
        path.write_text("all clean now\n")  # the working file no longer holds it
        result = git(self.repo, "commit", "-m", "chore: add notes")
        self.assertNotEqual(result.returncode, 0)
        out = self.output(result)
        self.assertIn("notes.md", out)
        self.assertIn("home folder of a real user", out)
        self.assertNotIn("er" + "in", out)  # the value itself is never printed

    def test_a_clean_staged_commit_passes(self):
        (self.repo / "notes.md").write_text("plain notes\n")
        git(self.repo, "add", "notes.md")
        result = git(self.repo, "commit", "-m", "chore: add notes")
        self.assertEqual(result.returncode, 0, self.output(result))

    def test_clean_staged_content_passes_even_with_dirty_working_file(self):
        path = self.repo / "notes.md"
        path.write_text("plain notes\n")
        git(self.repo, "add", "notes.md")
        path.write_text("the config lives in " + "/home/" + "er" + "in\n")
        result = git(self.repo, "commit", "-m", "chore: add notes")
        self.assertEqual(result.returncode, 0, self.output(result))


class PushTest(RepoTest):
    def start(self):
        self.assertEqual(self.commit("chore: start").returncode, 0)
        push = git(self.repo, "push", "origin", "main")
        self.assertEqual(push.returncode, 0, self.output(push))

    def test_a_leak_that_a_later_commit_removed_is_still_caught(self):
        self.start()
        (self.repo / "list.txt").write_text("mail some" + "one@" + "now" + "here.test\n")
        self.assertEqual(self.commit("chore: add the list", hooks=False).returncode, 0)
        git(self.repo, "rm", "-q", "list.txt")
        self.assertEqual(self.commit("chore: drop the list", hooks=False).returncode, 0)
        push = git(self.repo, "push", "origin", "main")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("commit", out)
        self.assertIn("list.txt", out)
        self.assertIn("email address", out)
        self.assertNotIn("now" + "here.test", out)  # the value itself is never printed

    def test_private_data_in_a_commit_message_is_caught(self):
        self.start()
        (self.repo / "notes.md").write_text("clean notes\n")
        self.assertEqual(self.commit("chore: notes for " + "/home/" + "da" + "ve", hooks=False).returncode, 0)
        push = git(self.repo, "push", "origin", "main")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("commit", out)
        self.assertIn("home folder of a real user", out)

    def test_a_clean_new_branch_pushes(self):
        self.start()
        git(self.repo, "switch", "-c", "feature")
        (self.repo / "extra.md").write_text("more clean text\n")
        self.assertEqual(self.commit("feat: add extra notes").returncode, 0)
        push = git(self.repo, "push", "origin", "feature")
        self.assertEqual(push.returncode, 0, self.output(push))

    def test_an_old_commit_with_a_port_example_does_not_block_a_new_branch(self):
        guide = self.repo / ".agents" / "guide.md"
        guide.parent.mkdir()
        guide.write_text("use 8080:" + "8080\n")
        self.assertEqual(self.commit("docs: add a guide").returncode, 0)
        guide.write_text("use 18080:8080\n")
        self.assertEqual(self.commit("docs: change the port").returncode, 0)
        push = git(self.repo, "push", "origin", "main")
        self.assertEqual(push.returncode, 0, self.output(push))

    def test_deleting_a_remote_branch_is_not_checked(self):
        self.start()
        git(self.repo, "switch", "-c", "feature")
        (self.repo / "extra.md").write_text("more clean text\n")
        self.assertEqual(self.commit("feat: add extra notes").returncode, 0)
        push = git(self.repo, "push", "origin", "feature")
        self.assertEqual(push.returncode, 0, self.output(push))
        delete = git(self.repo, "push", "origin", "--delete", "feature")
        self.assertEqual(delete.returncode, 0, self.output(delete))

    def test_private_data_in_a_merge_conflict_resolution_is_caught(self):
        (self.repo / "notes.md").write_text("line 1\n")
        self.start()
        git(self.repo, "switch", "-c", "side")
        (self.repo / "notes.md").write_text("from side\n")
        self.assertEqual(self.commit("feat: side edit").returncode, 0)
        git(self.repo, "switch", "main")
        (self.repo / "notes.md").write_text("from main\n")
        self.assertEqual(self.commit("feat: main edit").returncode, 0)
        merge = git(self.repo, "merge", "--no-commit", "side")
        self.assertNotEqual(merge.returncode, 0)
        (self.repo / "notes.md").write_text("resolved for " + "/home/" + "fr" + "ank\n")
        self.assertEqual(self.commit("Merge branch 'side'", hooks=False).returncode, 0)
        push = git(self.repo, "push", "origin", "main")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("commit ", out)
        self.assertIn("notes.md", out)
        self.assertEqual(out.count("home folder of a real user"), 1, out)
        self.assertNotIn("fr" + "ank", out)

    def test_new_branch_checks_commits_only_on_another_remote(self):
        self.start()
        other = self.base / "other.git"
        run("git", "init", "--bare", "-b", "main", str(other))
        git(self.repo, "remote", "add", "other", str(other))
        git(self.repo, "switch", "-c", "feature")
        (self.repo / "leak.txt").write_text("mail some" + "one@" + "now" + "here.test\n")
        self.assertEqual(self.commit("chore: add leak", hooks=False).returncode, 0)
        self.assertEqual(git(self.repo, "push", "other", "feature", hooks=False).returncode, 0)
        push = git(self.repo, "push", "origin", "feature")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("commit ", out)
        self.assertIn("leak.txt", out)
        self.assertIn("email address", out)
        self.assertNotIn("now" + "here.test", out)

    def test_new_branch_checks_all_commits_even_with_stale_remote_refs(self):
        (self.repo / "leak.txt").write_text("mail some" + "one@" + "now" + "here.test\n")
        self.assertEqual(self.commit("chore: start with leak", hooks=False).returncode, 0)
        self.assertEqual(git(self.repo, "push", "origin", "main", hooks=False).returncode, 0)
        git(self.repo, "switch", "-c", "feature")
        git(self.repo, "rm", "-q", "leak.txt")
        (self.repo / "clean.md").write_text("clean text\n")
        self.assertEqual(self.commit("feat: remove leak").returncode, 0)
        # Replace origin with a new, empty repository so refs/remotes/origin/main is stale.
        empty = self.base / "empty.git"
        run("git", "init", "--bare", "-b", "main", str(empty))
        git(self.repo, "remote", "set-url", "origin", str(empty))
        push = git(self.repo, "push", "origin", "feature")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("commit ", out)
        self.assertIn("leak.txt", out)
        self.assertIn("email address", out)
        self.assertNotIn("now" + "here.test", out)

    def test_private_data_in_ref_name_is_caught_and_deletion_is_allowed(self):
        self.start()
        bad_branch = "notes-" + "some" + "one@" + "now" + "here.test"
        git(self.repo, "switch", "-c", bad_branch)
        push = git(self.repo, "push", "origin", bad_branch)
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("destination ref: email address", out)
        self.assertNotIn("now" + "here.test", out)
        self.assertNotIn(bad_branch, out)

        # Also catch a private tag name pointing to a blob (not a commit).
        (self.repo / "item.txt").write_text("plain\n")
        blob_sha = git(self.repo, "hash-object", "-w", "item.txt").stdout.strip()
        bad_tag = "tag-" + "some" + "one@" + "now" + "here.test"
        self.assertEqual(git(self.repo, "tag", bad_tag, blob_sha).returncode, 0)
        push_tag = git(self.repo, "push", "origin", bad_tag)
        self.assertNotEqual(push_tag.returncode, 0)
        out_tag = self.output(push_tag)
        self.assertIn("destination ref: email address", out_tag)
        self.assertNotIn("now" + "here.test", out_tag)
        self.assertNotIn(bad_tag, out_tag)

        # Simulate the bad ref already existing on origin; deleting it must succeed.
        git(self.repo, "push", "origin", bad_branch, hooks=False)
        delete = git(self.repo, "push", "origin", "--delete", bad_branch)
        self.assertEqual(delete.returncode, 0, self.output(delete))

    def test_ref_not_pointing_to_a_commit_is_refused(self):
        self.start()
        (self.repo / "item.txt").write_text("plain\n")
        blob_sha = git(self.repo, "hash-object", "-w", "item.txt").stdout.strip()
        self.assertEqual(git(self.repo, "tag", "blob-tag", blob_sha).returncode, 0)
        blob_push = git(self.repo, "push", "origin", "blob-tag")
        self.assertNotEqual(blob_push.returncode, 0)
        self.assertIn("does not point to a commit", self.output(blob_push))

    def test_malformed_pre_push_line_is_refused(self):
        for line in ("only two\n", "one two three four five\n"):
            bad_line = subprocess.run(
                [sys.executable, "tools/check.py", "--pre-push"],
                input=line,
                cwd=self.repo,
                env=clean_env(),
                capture_output=True,
                text=True,
            )
            self.assertEqual(bad_line.returncode, 1, line)
            self.assertIn("exactly four fields", bad_line.stdout, line)

    def test_private_data_in_author_or_committer_is_caught(self):
        self.start()
        (self.repo / "a.md").write_text("clean\n")
        author_env = {"GIT_AUTHOR_EMAIL": "al" + "ice@" + "now" + "here.test"}
        self.assertEqual(self.commit("chore: bad author", hooks=False, env=author_env).returncode, 0)
        push_author = git(self.repo, "push", "origin", "main")
        self.assertNotEqual(push_author.returncode, 0)
        out_author = self.output(push_author)
        self.assertIn("commit ", out_author)
        self.assertIn("email address", out_author)
        self.assertNotIn("now" + "here.test", out_author)

        git(self.repo, "switch", "-c", "committer-check", "origin/main")
        (self.repo / "b.md").write_text("clean\n")
        committer_env = {"GIT_COMMITTER_EMAIL": "bo" + "b@" + "now" + "here.test"}
        self.assertEqual(self.commit("chore: bad committer", hooks=False, env=committer_env).returncode, 0)
        push_committer = git(self.repo, "push", "origin", "committer-check")
        self.assertNotEqual(push_committer.returncode, 0)
        out_committer = self.output(push_committer)
        self.assertIn("commit ", out_committer)
        self.assertIn("email address", out_committer)
        self.assertNotIn("now" + "here.test", out_committer)

    def test_private_data_in_an_annotated_tag_message_is_caught(self):
        self.start()
        tag_msg = "release for " + "/home/" + "gi" + "na"
        self.assertEqual(git(self.repo, "tag", "-a", "v1.0", "-m", tag_msg).returncode, 0)
        push = git(self.repo, "push", "origin", "v1.0")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("tag ", out)
        self.assertIn("home folder of a real user", out)
        self.assertNotIn("gi" + "na", out)
        self.assertEqual(git(self.repo, "tag", "-a", "v1.1", "-m", "clean release").returncode, 0)
        clean_push = git(self.repo, "push", "origin", "v1.1")
        self.assertEqual(clean_push.returncode, 0, self.output(clean_push))


class SymlinkTest(RepoTest):
    def test_a_symlink_pointing_outside_is_refused(self):
        outside = self.base / "outside.txt"
        outside.write_text("leak-marker ghp_" + "B" * 36 + "\n")
        os.symlink(outside, self.repo / "link.md")
        result = self.commit("chore: add a link")
        self.assertNotEqual(result.returncode, 0)
        out = self.output(result)
        self.assertIn("link.md", out)
        self.assertIn("symlink outside the repository", out)
        self.assertNotIn("leak-marker", out)  # the target is never opened

    def test_a_symlink_inside_the_repository_is_allowed(self):
        (self.repo / "notes.md").write_text("clean text\n")
        os.symlink("notes.md", self.repo / "link.md")
        result = self.commit("chore: add a link")
        self.assertEqual(result.returncode, 0, self.output(result))

    def test_tracked_folder_replaced_by_outside_symlink_is_never_opened(self):
        docs = self.repo / "docs"
        docs.mkdir()
        (docs / "guide.md").write_text("# Clean\n")
        (self.repo / "index.md").write_text("[guide](docs/guide.md#clean)\n")
        self.assertEqual(self.commit("chore: add docs").returncode, 0)
        outside = self.base / "outside-docs"
        outside.mkdir()
        (outside / "guide.md").write_text("# Clean\nleak-marker ghp_" + "B" * 36 + "\n")
        shutil.rmtree(docs)
        os.symlink(outside, docs)
        result = run("python3", "tools/check.py", cwd=self.repo)
        self.assertEqual(result.returncode, 1)
        self.assertIn("docs/guide.md: symlink outside the repository", result.stdout)
        self.assertIn("index.md: symlink outside the repository", result.stdout)
        self.assertNotIn("leak-marker", result.stdout)
        self.assertNotIn("key or token", result.stdout)


class FileNameTest(RepoTest):
    def test_private_data_in_a_file_name_is_refused(self):
        (self.repo / ("cv-some" + "one@" + "now" + "here.test.txt")).write_text("plain text\n")
        result = self.commit("chore: add a cv")
        self.assertNotEqual(result.returncode, 0)
        out = self.output(result)
        self.assertIn("./<file name with private data>", out)
        self.assertIn("email address", out)
        self.assertNotIn("now" + "here.test", out)

        docs = self.repo / "docs"
        docs.mkdir()
        (docs / ("cv-some" + "one@" + "now" + "here.test.pdf")).write_text("plain text\n")
        result = self.commit("chore: add nested cv")
        self.assertNotEqual(result.returncode, 0)
        out = self.output(result)
        self.assertIn("docs/<file name with private data>", out)
        self.assertIn("email address", out)
        self.assertNotIn("now" + "here.test", out)

    def test_private_data_in_a_folder_name_is_not_printed(self):
        folder = self.repo / "people" / ("some" + "one@" + "now" + "here.test")
        folder.mkdir(parents=True)
        (folder / "notes.md").write_text("plain text\n")
        result = self.commit("chore: add folder")
        self.assertNotEqual(result.returncode, 0)
        out = self.output(result)
        self.assertIn("people/<file name with private data>", out)
        self.assertIn("email address", out)
        self.assertNotIn("now" + "here.test", out)


class CommitMsgHookTest(RepoTest):
    def test_a_non_conventional_subject_is_rejected(self):
        (self.repo / "notes.md").write_text("plain notes\n")
        git(self.repo, "add", "notes.md")
        result = git(self.repo, "commit", "-m", "updated the checks")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Conventional Commits", self.output(result))

    def test_a_conventional_message_with_a_trailer_is_accepted(self):
        (self.repo / "notes.md").write_text("plain notes\n")
        git(self.repo, "add", "notes.md")
        message = "feat(check): harden the private data checks\n\nCo-Authored-By: GLM-5.3 <noreply@z.ai>\n"
        result = git(self.repo, "commit", "-m", message)
        self.assertEqual(result.returncode, 0, self.output(result))

    def test_private_data_in_the_message_body_is_rejected(self):
        (self.repo / "notes.md").write_text("plain notes\n")
        git(self.repo, "add", "notes.md")
        result = git(self.repo, "commit", "-m", "chore: notes\n\nfor " + "/home/" + "ca" + "rol\n")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("home folder of a real user", self.output(result))


class WorkingTest(RepoTest):
    def test_the_working_check_still_covers_working_files(self):
        (self.repo / "draft.md").write_text("host at 192.168." + "1.9\n")  # unstaged and untracked
        result = run("python3", "tools/check.py", cwd=self.repo)
        self.assertEqual(result.returncode, 1)
        self.assertIn("IP address", result.stdout)

    def test_a_shared_file_that_other_projects_would_refuse_is_caught(self):
        guide = self.repo / ".agents" / "guide.md"
        guide.parent.mkdir()
        for value in ("127.0.0.1:8080:" + "8080", "-p8080:" + "8080", "1a2b:" + "3C4D", "0003:" + "1A2B:3C4D.0001"):
            guide.write_text(f"use {value} here\n")
            result = run("python3", "tools/check.py", cwd=self.repo)
            self.assertEqual(result.returncode, 1, value)
            self.assertIn(".agents/guide.md: device id", result.stdout)
            self.assertNotIn(value, result.stdout)
        guide.write_text("use 127.0.0.1:18080:8080 or 8080:80 at 12:34:56 on 2001:db8::1\n")
        (self.repo / "notes.md").write_text("8080:" + "8080 is fine in a file that is not shared\n")
        result = run("python3", "tools/check.py", cwd=self.repo)
        self.assertEqual(result.returncode, 0, result.stdout)

    def test_rules_that_an_agent_tool_would_cut_off_are_refused(self):
        rules = self.repo / "AGENTS.md"
        rules.write_text("x" * 24000)
        self.assertEqual(run("python3", "tools/check.py", cwd=self.repo).returncode, 0)
        rules.write_text("x" * 23998 + "\u00e9y")  # 24000 characters, but one byte more
        result = run("python3", "tools/check.py", cwd=self.repo)
        self.assertEqual(result.returncode, 1)
        self.assertIn("AGENTS.md: 24001 bytes", result.stdout)

    def test_a_skill_link_that_breaks_in_a_copy_is_caught(self):
        skill = self.repo / ".agents" / "skills" / "demo" / "SKILL.md"
        skill.parent.mkdir(parents=True)
        (self.repo / ".agents" / "routing.md").write_text("# Routing\n")
        skill.write_text("[routing](../../routing.md)\n")
        result = run("python3", "tools/check.py", cwd=self.repo)
        self.assertEqual(result.returncode, 1)
        self.assertIn("SKILL.md: link that would break in a copy", result.stdout)
        skill.write_text("[routing](../../../.agents/routing.md)\n")
        result = run("python3", "tools/check.py", cwd=self.repo)
        self.assertEqual(result.returncode, 0, result.stdout)

    def test_broken_link_and_missing_heading_never_print_private_values(self):
        (self.repo / "other.md").write_text("# Clean Heading\n")
        bad_link = "/home/" + "er" + "in/secret.md"
        bad_anchor = "sec-" + "some" + "one@" + "now" + "here.test"
        (self.repo / "notes.md").write_text(f"[a]({bad_link})\n[b](other.md#{bad_anchor})\n")
        result = run("python3", "tools/check.py", cwd=self.repo)
        self.assertEqual(result.returncode, 1)
        self.assertIn("broken link", result.stdout)
        self.assertIn("missing heading", result.stdout)
        self.assertNotIn("er" + "in", result.stdout)
        self.assertNotIn("secret.md", result.stdout)
        self.assertNotIn("sec-", result.stdout)
        self.assertNotIn("now" + "here.test", result.stdout)

    def test_unreadable_file_and_git_error_print_short_safe_messages(self):
        missing = self.repo / ("/home/" + "er" + "in/missing-msg.txt")
        msg_result = run("python3", "tools/check.py", "--commit-msg", str(missing), cwd=self.repo)
        self.assertEqual(msg_result.returncode, 1)
        self.assertIn("file could not be read", msg_result.stdout)
        self.assertNotIn("Traceback", msg_result.stdout + msg_result.stderr)
        self.assertNotIn("er" + "in", msg_result.stdout + msg_result.stderr)

        git_result = run("python3", "tools/check.py", "--staged", cwd=self.repo, env={"GIT_DIR": str(self.base / ("nope-" + "er" + "in"))})
        self.assertEqual(git_result.returncode, 1)
        self.assertIn("check failed", git_result.stdout)
        self.assertNotIn("Traceback", git_result.stdout + git_result.stderr)
        self.assertNotIn("er" + "in", git_result.stdout + git_result.stderr)

        if os.geteuid() != 0:
            secret = self.repo / ("notes-" + "some" + "one@" + "now" + "here.test.txt")
            secret.write_text("plain\n")
            secret.chmod(0)
            try:
                work_result = run("python3", "tools/check.py", cwd=self.repo)
            finally:
                secret.chmod(0o600)
            self.assertEqual(work_result.returncode, 1)
            self.assertIn("./<file name with private data>: file could not be read", work_result.stdout)
            self.assertNotIn("Traceback", work_result.stdout + work_result.stderr)
            self.assertNotIn("now" + "here.test", work_result.stdout + work_result.stderr)


class PatternsTest(unittest.TestCase):
    def test_ipv4_addresses(self):
        separators = [" ", "_", "-", ".", "/", ":", "@", "=", '"', "'", "[", "]", "(", ")"]
        ipv4 = "192.168." + "1.9"
        for prefix in ("host", "node1"):
            for sep in separators:
                sample = f"{prefix}{sep}{ipv4}{sep}log"
                self.assertIn("IP address", check.check_private(sample), sample)
        flagged = [
            ipv4,
            ipv4 + ".",
            "host-" + ipv4 + ".log",
            "host_" + ipv4 + ".log",
            "host." + ipv4 + ".log",
            "node1." + ipv4 + ".log",
            ipv4 + "_notes",
            "10.0." + "0.1.txt",
        ]
        for value in flagged:
            self.assertIn("IP address", check.check_private("see " + value + " end"), value)
        allowed = [
            "0.0.0.0",
            "192.0.2.1",
            "node1.192.0.2.1.log",
            "192.0.2.1.",
            "192.0.2.1.log",
            "1.2.3",
            "v1.2.3",
            "v1.2.3.4",
            "v1.2.3.4.5",
            "1.2.3.4.5",
            "node1.1.2.3.4.5.log",
            ipv4 + ".10",
        ]
        for value in allowed:
            self.assertNotIn("IP address", check.check_private("see " + value + " end"), value)

    def test_ipv4_with_dot_port_in_network_traces(self):
        priv = "192.168." + "1.9"
        doc = "192.0.2.1"
        flagged = [
            f"{priv}.443",
            f"{priv}.51000",
            f"{priv}.256",
            f"{priv}.443 > {doc}.51000",
            f"{doc}.443 > {priv}.51000",
            f"{priv}.80 > {doc}.53",
            f"{doc}.80 > {priv}.53",
            f"{priv}.80 < {doc}.53",
            f"{doc}.80 < {priv}.53",
            f"{priv}.443 > {priv}.51000",
        ]
        for line in flagged:
            self.assertIn("IP address", check.check_private(line), line)
        self.assertEqual(check.check_private(f"{priv}.443 > {priv}.51000"), ["IP address", "IP address"])
        allowed = [
            "1.2.3.4.5",
            f"{priv}.255",
            f"{priv}.80",
            f"{doc}.443 > {doc}.51000",
            f"{doc}.80 < {doc}.53",
            f"{priv}." + "0" * 5000 + "80",
        ]
        for line in allowed:
            self.assertNotIn("IP address", check.check_private(line), line)

    def test_separator_matrix_for_non_ipv4_patterns(self):
        separators = [" ", "_", "-", ".", "/", ":", "@", "=", '"', "'", "[", "]", "(", ")"]
        ipv6 = "fe80::" + "1"
        token = "github_pat_" + "A" * 40
        akia = "AKIA" + "A1B2C3D4E5F6G7H8"
        home = "/home/" + "er" + "in"
        user = "pat" + "rick"
        host = "lab" + "box01"
        cases = [
            (ipv6, "IPv6 address"),
            (token, "key or token"),
            (akia, "key or token"),
            (home, "home folder of a real user"),
            (user, "your user name"),
            (host, "this computer's name"),
        ]
        with mock.patch.object(check.getpass, "getuser", return_value=user):
            with mock.patch.object(check.socket, "gethostname", return_value=host):
                for prefix in ("host", "node1"):
                    for sep in separators:
                        for value, expected in cases:
                            sample = f"{prefix}{sep}{value}{sep}end"
                            self.assertIn(expected, check.check_private(sample), f"{expected}: {prefix}{sep}...{sep}end")

    def test_image_scale_names_are_allowed(self):
        for good in ("icon@2x.png", "logo@2x-dark.png", "logo@2x_dark.png", "logo@3x-v2.webp", "hero@1x.jpg", "mark@2x.SVG"):
            self.assertEqual(check.check_private(good), [], good)
        for bad in ("al" + "ice@" + "2x.com", "al" + "ice@" + "2x-dark.com", "al" + "ice@" + "12x.png", "al" + "ice@" + "2x.png.test", "al" + "ice@" + "2y.png"):
            self.assertIn("email address", check.check_private(bad), bad)

    def test_home_folder_path_styles(self):
        priv = "er" + "in"
        styles = [
            ("/home/{name}", "you"),
            ("/Users/{name}", "user"),
            ("C:\\Users\\{name}", "Public"),
            ("d:\\users\\{name}", "Default"),
            ("Z:\\UsErS\\{name}", "public"),
            ("C:\\\\Users\\\\{name}", "default"),
            ("c:\\\\users\\\\{name}", "runner"),
            ("\\/home\\/{name}", "root"),
            ("\\/Users\\/{name}", "you"),
            ("C:/Users/{name}", "Public"),
            ("d:/users/{name}", "Default"),
            ("/mnt/c/Users/{name}", "you"),
            ("/mnt/d/users/{name}", "Public"),
            ("%2Fhome%2F{name}", "user"),
            ("%2fhome%2f{name}", "runner"),
            ("%2FUsers%2F{name}", "root"),
            ("C:%5CUsers%5C{name}", "Default"),
        ]
        for template, safe_name in styles:
            self.assertIn("home folder of a real user", check.check_private(template.format(name=priv)), template)
            self.assertNotIn("home folder of a real user", check.check_private(template.format(name=safe_name)), template)
            self.assertNotIn("home folder of a real user", check.check_private(template.format(name="<name>")), template)
            self.assertNotIn("home folder of a real user", check.check_private(template.format(name="$USER")), template)
        # Keep lowercase REST paths free of false alarms.
        self.assertNotIn("home folder of a real user", check.check_private("GET /users/profile"))

    def test_aws_placeholder_is_not_a_token(self):
        self.assertNotIn("key or token", check.check_private("AWS_AKIA_ACCESS_KEY_README"))
        self.assertNotIn("key or token", check.check_private("AKIA" + "a1b2c3d4e5f6g7h8"))
        self.assertNotIn("key or token", check.check_private("AKIA" + "A1B2C3D4E5F6G7H89"))
        self.assertIn("key or token", check.check_private("AKIA" + "A1B2C3D4E5F6G7H8"))

    def test_git_ssh_addresses_and_safe_account_names(self):
        for host in ("github.com", "gitlab.com", "codeberg.org", "example.com", "sub.example.org"):
            self.assertEqual(check.check_private(f"git@{host}:org/repo.git"), [], host)
        for bad in ("al" + "ice@" + "github.com", "git@sub." + "github.com", "git@private." + "corp.test"):
            self.assertIn("email address", check.check_private(bad), bad)
        for safe_name in ("runner", "root"):
            with mock.patch.object(check.getpass, "getuser", return_value=safe_name):
                self.assertEqual(check.check_private(f"built by {safe_name} in /home/{safe_name}"), [], safe_name)

    def test_local_user_and_computer_names_are_caught(self):
        user = "pat" + "rick"
        host = "lab" + "box01"
        with mock.patch.object(check.getpass, "getuser", return_value=user):
            with mock.patch.object(check.socket, "gethostname", return_value=host):
                found = check.check_private(f"run by {user} on {host}")
                found_underscore = check.check_private(f"dir_{user}_data host_{host}_bak")
        self.assertIn("your user name", found)
        self.assertIn("this computer's name", found)
        self.assertIn("your user name", found_underscore)
        self.assertIn("this computer's name", found_underscore)

    def test_bad_svg_and_bad_png_are_refused_without_raw_bytes(self):
        svg_errors = check.check_stored("logo.svg", "100644", b"<svg><script>alert(1)</script></svg>")
        self.assertTrue(any("not allowed in a logo file" in e for e in svg_errors))
        raw_chunk = ("le" + "ak").encode()
        bad_png = b"\x89PNG\r\n\x1a\n" + (0).to_bytes(4, "big") + raw_chunk + b"\x00\x00\x00\x00"
        png_errors = check.check_stored("logo.PNG", "100644", bad_png)
        self.assertEqual(png_errors, ["metadata in image"])
        self.assertNotIn("le" + "ak", " ".join(png_errors))
        self.assertEqual(check.check_stored("bad.PNG", "100644", b"not png"), ["not a PNG file"])

    def test_ipv6_addresses(self):
        flagged = [
            "fd12:3456" + ":789a::" + "1",      # a unique-local address
            "fe80:0:0:0:" + "0:0:0:1",          # a link-local address, written out
            "2a00:1450:4000" + "::1",
            "fe80::" + "1",                     # short link-local (two groups)
            "fe80::" + "abcd",
            "fd00::" + "1",                     # short unique-local (two groups)
            "fc00::" + "2",
            "ff02::" + "1",                     # short multicast (two groups)
            "2a00::" + "1",                     # short global unicast (two groups)
            "2001::" + "1",
            "fe80::" + "1:",                    # followed by a colon
            "2a00:1450:4000" + "::1:",
            "2a00:1450:4000" + ":::",
            "fe80::" + "1%eth0",                # followed by a zone
            "fe80::" + "1%enp3s0:",
            "host:" + "fe80::" + "1",           # preceded by a colon
            "host_" + "fe80::" + "1",           # preceded by an underscore
            "[fe80::" + "1]:8080",              # bracketed with port
        ]
        for value in flagged:
            self.assertIn("IPv6 address", check.check_private("server " + value + " is down"), value)
        allowed = [
            "2001:db8::1",
            "2001:db8:0:0:0:0:0:1",
            "::1",
            "::",
            "2001:db8::/32",
            "2001:db8::1:",
            "2001:db8::1%eth0",
        ]
        for value in allowed:
            self.assertNotIn("IPv6 address", check.check_private("see " + value + " here"), value)
        not_addresses = [
            "a::b",
            "12:34:56",
            "std::vector",
            "12::30",
            "02:00:5e:10:20:30",
            "e" * 40,
            "fe80::/10",
            "0123456789abcdef::1",
        ]
        for value in not_addresses:
            self.assertNotIn("IPv6 address", check.check_private("code " + value + " end"), value)

    def test_github_pat_tokens(self):
        self.assertIn("key or token", check.check_private("run with github_pat_" + "A" * 40))
        self.assertIn("key or token", check.check_private("run with TOKEN_github_pat_" + "A" * 40))
        self.assertIn("key or token", check.check_private("run with my_ghp_" + "B" * 36))
        self.assertIn("key or token", check.check_private("run with ghp_" + "B" * 36))
        self.assertNotIn("key or token", check.check_private("github_pat_" + "short" + " is not a token"))

    def test_repository_relative_paths_are_checked(self):
        self.assertIn("email address", check.check_private("docs/cv-some" + "one@" + "now" + "here.test.pdf"))
        self.assertIn("key or token", check.check_private("keys/github_pat_" + "A" * 40 + ".txt"))

    def test_symlink_text_without_opening_the_target(self):
        self.assertIn("symlink outside the repository", check.check_link_text("/e" + "tc/hosts", REPO))
        self.assertIn("symlink outside the repository", check.check_link_text("../../" + "notes.txt", REPO / "docs"))
        self.assertEqual(check.check_link_text("missing" + ".md", REPO), [])


class CommitMessageTest(unittest.TestCase):
    def test_subjects(self):
        good = [
            "feat: add a rule",
            "fix(api)!: change the response shape",
            "docs(adr): explain the choice",
            "perf: fewer round trips",
            'Merge branch "feature" into main',
            'Revert "feat: add a rule"',
            'fixup! feat: add a rule',
            'squash! fix: handle empty input',
        ]
        for subject in good:
            self.assertEqual(check.check_commit_message(subject)[0], [], subject)
        bad = ["updated the checks", "Feature: add something", "feat:missing space", "fix (): nothing", "Merge", "fixup!"]
        for subject in bad:
            self.assertNotEqual(check.check_commit_message(subject)[0], [], subject)

    def test_private_data_in_a_body(self):
        message = "feat: add notes\n\nfor " + "/home/" + "da" + "ve\n"
        errors = check.check_commit_message(message)[0]
        self.assertTrue(any("home folder of a real user" in e for e in errors))

    def test_the_trailers_of_the_routing_table_pass(self):
        text = (REPO / ".agents" / "routing.md").read_text()
        trailers = re.findall(r"[\w][\w .+-]* <noreply@[\w.-]+>", text)
        self.assertTrue(trailers)
        for trailer in trailers:
            message = f"feat: add a rule\n\nCo-Authored-By: {trailer}\n"
            self.assertEqual(check.check_private(message), [], trailer)


def run_classes_in_parallel() -> int:
    classes = [obj for obj in globals().values()
               if isinstance(obj, type) and issubclass(obj, unittest.TestCase) and obj is not RepoTest]
    loader = unittest.defaultTestLoader
    t0 = time.monotonic()

    def run_one(cls):
        buf = io.StringIO()
        result = unittest.TextTestRunner(stream=buf, verbosity=1).run(loader.loadTestsFromTestCase(cls))
        return result, buf.getvalue()

    with ThreadPoolExecutor() as pool:
        outcomes = list(pool.map(run_one, classes))
    total = sum(res.testsRun for res, _ in outcomes)
    ok = all(res.wasSuccessful() for res, _ in outcomes)
    for res, out in outcomes:
        if not res.wasSuccessful():
            sys.stderr.write(out)
    print(f"Ran {total} tests in {time.monotonic() - t0:.3f}s\n\n{'OK' if ok else 'FAILED'}")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(run_classes_in_parallel())
