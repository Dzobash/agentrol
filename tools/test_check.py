#!/usr/bin/env python3
"""Tests for tools/check.py. Uses temporary Git repositories and made-up data.

Private-looking values are built from pieces so that this file itself passes
the private-data check.
"""

import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402

REPO = Path(__file__).resolve().parent.parent

# A minimal Makefile so the copied pre-push hook ("exec make check") works.
TEMP_MAKEFILE = "check: check-docs\n\ncheck-docs:\n\tpython3 tools/check.py\n"


def clean_env(extra=None):
    # Hooks set GIT_DIR, GIT_INDEX_FILE, etc.; strip them so temporary repos never touch the real repo.
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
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

    def test_new_branch_pushed_to_a_url_checks_all_commits(self):
        (self.repo / "leak.txt").write_text("mail some" + "one@" + "now" + "here.test\n")
        self.assertEqual(self.commit("chore: start with leak", hooks=False).returncode, 0)
        self.assertEqual(git(self.repo, "push", "origin", "main", hooks=False).returncode, 0)
        git(self.repo, "switch", "-c", "feature")
        git(self.repo, "rm", "-q", "leak.txt")
        (self.repo / "clean.md").write_text("clean text\n")
        self.assertEqual(self.commit("feat: remove leak").returncode, 0)
        # Already on origin/main, so pushing this new branch to origin skips the old commit.
        named_push = git(self.repo, "push", "origin", "feature")
        self.assertEqual(named_push.returncode, 0, self.output(named_push))
        url_remote = self.base / "url_remote.git"
        run("git", "init", "--bare", "-b", "main", str(url_remote))
        # Pushing to an unconfigured URL checks every commit, including the old leak.
        push = git(self.repo, "push", str(url_remote), "feature")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("commit ", out)
        self.assertIn("leak.txt", out)
        self.assertIn("email address", out)
        self.assertNotIn("now" + "here.test", out)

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


class PatternsTest(unittest.TestCase):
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
        ]
        for subject in good:
            self.assertEqual(check.check_commit_message(subject)[0], [], subject)
        bad = ["updated the checks", "Feature: add something", "feat:missing space", "fix (): nothing", "Merge"]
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


if __name__ == "__main__":
    unittest.main()
