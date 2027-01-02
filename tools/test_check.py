#!/usr/bin/env python3
"""Tests for tools/check.py. Uses temporary Git repositories and made-up data.

Private-looking values are built from pieces so that this file itself passes
the private-data check.
"""

import atexit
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

# No test may see the owner's home folder, list of personal patterns, or installed Betterleaks.
SANDBOX = Path(tempfile.mkdtemp(prefix="checkhome-")).resolve()
atexit.register(shutil.rmtree, SANDBOX, ignore_errors=True)
for name in [k for k in os.environ if k.startswith(("PROJECT_PRIVACY_", "AGENTROL_", "BETTERLEAKS_", "GITLEAKS_", "FAKE_"))]:
    del os.environ[name]
os.environ["HOME"] = str(SANDBOX)
os.environ["XDG_CONFIG_HOME"] = str(SANDBOX / "config")

VERSION = json.loads((REPO / "tools" / "betterleaks.json").read_text())["version"]
# Stands for a key that check.py does not know. It does not look like a real one.
MARKER = "only-" + "the-scanner-" + "knows-this"
# Reads the same history as Betterleaks would, and prints what it finds, so that the tests see if that is hidden.
FAKE_SCANNER = f"""#!{sys.executable}
import json, os, subprocess, sys
args = sys.argv[1:]
if args == ["--version"]:
    print(os.environ.get("FAKE_VERSION", "{VERSION}"))
    sys.exit()
if "FAKE_LOG" in os.environ:
    with open(os.environ["FAKE_LOG"], "a") as log:
        # Only what the tests compare. The rest belongs to the person who runs them.
        seen = {{k: v for k, v in os.environ.items() if k.startswith(("BETTERLEAKS_", "GITLEAKS_", "GIT_"))}}
        log.write(json.dumps([args, seen]) + "\\n")
revision, = [a.split("=", 1)[1] for a in args if a.startswith("--revision=")]
os.environ.update(GIT_NO_REPLACE_OBJECTS="1", GIT_GRAFT_FILE=os.devnull)
def git(*command):
    return subprocess.run(["git", *command], capture_output=True, text=True, check=True).stdout
text = git("log", "-m", "-p", "--format=%B", revision)
# Like tagMessages in sources/gogit/metadata.go of v2.0.3: every tag name, and from there each tag inside a tag.
for sha in git("for-each-ref", "--format=%(objectname)", "refs/tags").split():
    while git("cat-file", "-t", sha).strip() == "tag":
        tag = git("cat-file", "tag", sha)
        text += tag
        sha = tag.split()[1]
if "{MARKER}" in text:
    print("found {MARKER}")
    print("found {MARKER}", file=sys.stderr)
    sys.exit(1)
sys.exit(int(os.environ.get("FAKE_EXIT", "0")))
"""
SCANNER = SANDBOX / "fake-betterleaks"
SCANNER.write_text(FAKE_SCANNER)
SCANNER.chmod(0o755)

# No hook may run the test suites (ADR 0024), so every push that works here also proves that.
TEMP_MAKEFILE = "check:\n\t@echo full check started\n\t@exit 1\n"


def clean_env(extra=None):
    # Hooks set GIT_DIR, GIT_INDEX_FILE, etc.; strip them so temporary repos never touch the real repo.
    # Also isolate from the user's global and system Git config (e.g. commit signing).
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "PROJECT_PRIVACY_", "AGENTROL_"))}
    env["GIT_CONFIG_GLOBAL"] = os.devnull
    env["GIT_CONFIG_SYSTEM"] = os.devnull
    env["BETTERLEAKS_BIN"] = str(SCANNER)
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
    """The comparison of routing.md with routes.json, on fixed files. "make check" itself compares the real ones."""

    def load(self, folder=""):
        data = REPO / "tools/t3-quota-mcp/testdata" / folder
        return (data / "routing.md").read_text(), json.loads((data / "routes.json").read_text())

    def refused(self, text, policy, reason=""):
        errors = check.check_routes(text, policy)
        self.assertTrue(errors)
        self.assertIn(reason, errors[0])

    def test_a_difference_between_the_rules_and_the_program_is_found(self):
        text, policy = self.load()
        self.assertEqual(check.check_routes(text, policy), [])
        for old, new in [(word, "changed") for word in ("one on `antigravity:claude-gpt`", "three on `mistral-vibe` and `cursor`", "two on the other plans", "−15", "+20", "50%", "more than 5 points", "by 2 points, at most 6", "within 3 points", "(`haiku`)")] + [
                         ("`claude-opus-5-6`", "`other`"), ("| Anthropic |", "| Google |"), ("Claude Opus 5.6", "Claude"),
                         ("40% or less", "less than 40%"), ("including reviews", "excluding reviews"),
                         ("Grok 4.7 <noreply@x.ai>", "Grok"),
                         ("| `lead` |", "| `hard-lead` |"), ("| `opinion` |", "| `other` |"), ("`m5-flash` and `m5-nano` also", "`m5-nano` also"),
                         ("(`haiku`)", "(`haiku`, `sonnet`)"), ("`m5-flash` and `m5-nano` also", "`m5-flash`, `m5-nano` and `glm` also"),
                         ("also get no security hole", "get everything"),
                         ("`astra@medium` (provisional), `sol@high` (provisional)", "`sol@high` (provisional), `astra@medium` (provisional)"),
                         ("`m5-flash@max` (low-risk trial)", "`m5-flash@max`"),
                         ("`grok@medium` (low-risk trial)", "`grok@medium`"),
                         ("core seats | `opus@high`", "core seats | `opus@medium`"),
                         ("`m5-flash@max` (low-risk trial) |\n| `hard-lead`", "`m5-flash@max` (low-risk trial), `hosted-opus@high` |\n| `hard-lead`")]:
            with self.subTest(old=old, new=new):
                self.assertIn(old, text)
                self.refused(text.replace(old, new), policy)
        for plan, limit in (("cursor", 2), ("codex", 4)):
            bad = json.loads(json.dumps(policy))
            bad["limits"][plan] = limit
            with self.subTest(plan=plan, limit=limit):
                self.refused(text, bad)
        for field, value in (("lowSession", 39), ("lowSession", "40"), ("startPenalty", 3),
                             ("maxStartPenalty", 8), ("lowRiskOnly", {"lead": ["m5-flash@max"]})):
            bad = json.loads(json.dumps(policy))
            bad[field] = value
            with self.subTest(field=field, value=value):
                self.refused(text, bad)
        policy["rows"]["lead"]["routes"].append("hosted-opus@high")
        self.refused(text, policy)

    def test_a_setup_with_only_two_plans_passes(self):
        text, policy = self.load("two-plans")
        self.assertEqual(check.check_routes(text, policy), [])
        # Sentences about plans that are gone may stay or go.
        shorter = text.replace(" one on `antigravity:claude-gpt`, three on `mistral-vibe` and `cursor`, and", "")
        shorter = shorter[:shorter.index("## Data")]
        self.assertNotIn("claude-gpt", shorter)
        self.assertEqual(check.check_routes(shorter, policy), [])
        # What still counts is compared as before.
        self.refused(text.replace("| `second` | Second opinion | — |", "| `second` | Second opinion | `sol@high` |"), policy, "job rows")
        self.refused(text.replace("(`haiku`)", "(`sonnet`)"), policy, "overflow")
        self.refused(text, policy | {"noSecurity": ["m5-flash"]}, "security")
        self.refused(text, policy | {"refresh": {"codex": "terra", "cursor": "grok"}}, "refresh entry of cursor")
        self.refused(text, policy | {"refresh": {"codex": "haiku"}}, "refresh entry of codex")
        self.refused(text, policy | {"refresh": {"codex": "gone"}}, "refresh entry of codex")


class RepoTest(unittest.TestCase):
    """A temporary Git repository with the real hooks and the real check.py."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="checktest-"))
        self.repo = self.base / "repo"
        self.remote = self.base / "remote.git"
        (self.repo / "tools").mkdir(parents=True)
        for name in ("check.py", "betterleaks.json"):
            shutil.copy(REPO / "tools" / name, self.repo / "tools" / name)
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

    def test_a_list_of_personal_patterns_outside_does_not_affect_temp_repos(self):
        with tempfile.TemporaryDirectory(prefix="checklist-") as folder:
            broken = Path(folder) / "repository-privacy" / "personal-patterns.txt"
            broken.parent.mkdir()
            broken.write_text("re:(")  # would block every check that reads it
            for extra in ({"PROJECT_PRIVACY_FILE": str(broken)}, {"AGENTROL_PERSONAL_PATTERNS": str(broken)},
                          {"XDG_CONFIG_HOME": folder}):
                result = subprocess.run(
                    [sys.executable, "-m", "unittest", "test_check.StagedTest.test_a_clean_staged_commit_passes"],
                    cwd=Path(__file__).resolve().parent, env=clean_env(extra), capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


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

    def test_a_submodule_with_private_data_in_its_path_is_caught(self):
        self.start()
        head = git(self.repo, "rev-parse", "HEAD").stdout.strip()
        # A clean submodule path passes: a gitlink has no blob here, only its path counts.
        added = git(self.repo, "update-index", "--add", "--cacheinfo", f"160000,{head},deps/clean-sub")
        self.assertEqual(added.returncode, 0, self.output(added))
        self.assertEqual(git(self.repo, "commit", "-m", "chore: add a submodule", hooks=False).returncode, 0)
        push = git(self.repo, "push", "origin", "main")
        self.assertEqual(push.returncode, 0, self.output(push))
        # A submodule path with private data is refused, without printing the value.
        private = "deps/some" + "one@" + "now" + "here.test"
        added = git(self.repo, "update-index", "--add", "--cacheinfo", f"160000,{head},{private}")
        self.assertEqual(added.returncode, 0, self.output(added))
        self.assertEqual(git(self.repo, "commit", "-m", "chore: add another submodule", hooks=False).returncode, 0)
        push = git(self.repo, "push", "origin", "main")
        self.assertNotEqual(push.returncode, 0)
        out = self.output(push)
        self.assertIn("email address", out)
        self.assertIn("deps/<file name with private data>", out)
        self.assertNotIn("now" + "here.test", out)  # the value itself is never printed

    def test_replaced_objects_and_grafts_do_not_hide_what_is_pushed(self):
        self.start()
        clean = git(self.repo, "rev-parse", "main").stdout.strip()
        leak = self.repo / "list.txt"
        leak.write_text("mail some" + "one@" + "now" + "here.test\n")
        git(self.repo, "add", "-A")
        blob = git(self.repo, "rev-parse", ":list.txt").stdout.strip()
        other = git(self.repo, "rev-parse", "main:Makefile").stdout.strip()
        self.assertEqual(git(self.repo, "replace", blob, other).returncode, 0)
        staged = run("python3", "tools/check.py", "--staged", cwd=self.repo)
        self.assertIn("list.txt: email address", staged.stdout)
        git(self.repo, "replace", "-d", blob)

        self.assertEqual(self.commit("chore: add the list", hooks=False).returncode, 0)
        bad = git(self.repo, "rev-parse", "main").stdout.strip()
        self.assertEqual(git(self.repo, "replace", bad, clean).returncode, 0)
        self.assertIn("list.txt: email address", self.output(git(self.repo, "push", "origin", "main")))
        git(self.repo, "replace", "-d", bad)

        git(self.repo, "rm", "-q", "list.txt")
        self.assertEqual(self.commit("chore: drop the list", hooks=False).returncode, 0)
        last = git(self.repo, "rev-parse", "main").stdout.strip()
        (self.repo / ".git" / "info").mkdir(exist_ok=True)
        (self.repo / ".git" / "info" / "grafts").write_text(f"{last} {clean}\n")
        self.assertIn("list.txt: email address", self.output(git(self.repo, "push", "origin", "main")))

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

    def test_push_checks_the_working_tree_but_runs_no_test_suite(self):
        # The quick check stays in the hook, because it takes a second. The suites run on GitHub (ADR 0024).
        self.start()
        (self.repo / "note.md").write_text("clean\n")
        self.assertEqual(self.commit("docs: add a note").returncode, 0)
        (self.repo / "note.md").write_text("[gone](missing.md)\n")
        push = git(self.repo, "push", "origin", "main")
        self.assertNotEqual(push.returncode, 0)
        self.assertIn("note.md: broken link", self.output(push))
        (self.repo / "note.md").write_text("clean\n")
        push = git(self.repo, "push", "origin", "main")
        self.assertEqual(push.returncode, 0, self.output(push))
        self.assertNotIn("full check started", self.output(push))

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
        for line in ("a --all b 0\n", f"a {'1' * 40} b --output=x\n", f"a {'1' * 39} b {'0' * 40}\n"):
            bad_line = subprocess.run([sys.executable, "tools/check.py", "--pre-push"], input=line, cwd=self.repo,
                                      env=clean_env(), capture_output=True, text=True)
            self.assertEqual(bad_line.returncode, 1, line)
            self.assertIn("two full object ids", bad_line.stdout, line)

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


class BetterleaksTest(RepoTest):
    """The scan of the pre-push hook (ADR 0015), with a stand-in for the real program."""

    def setUp(self):
        super().setUp()
        self.log = self.base / "scans.jsonl"
        self.assertEqual(self.commit("chore: start").returncode, 0)

    def push(self, *refs, **env):
        return git(self.repo, "push", "origin", *refs, env={"FAKE_LOG": str(self.log), **env})

    def scans(self):
        lines = self.log.read_text().splitlines() if self.log.exists() else []
        self.log.unlink(missing_ok=True)
        return [json.loads(line) for line in lines]

    def revisions(self):
        return [args[2] for args, _ in self.scans()]

    def sha(self, name):
        return git(self.repo, "rev-parse", name).stdout.strip()

    def blocked(self, result, text):
        out = self.output(result)
        self.assertNotEqual(result.returncode, 0, out)
        self.assertIn(text, out)
        self.assertNotIn(MARKER, out)
        return out

    def test_a_key_that_only_betterleaks_knows_blocks_the_push(self):
        self.assertEqual(self.push("main").returncode, 0)
        (self.repo / "config.txt").write_text(MARKER + "\n")
        self.assertEqual(self.commit("chore: add a config").returncode, 0)  # check.py alone does not see it
        git(self.repo, "rm", "-q", "config.txt")
        self.assertEqual(self.commit("chore: drop the config").returncode, 0)
        out = self.blocked(self.push("main"), "Betterleaks found a possible secret, or could not finish")
        self.assertIn("--redact", out)
        self.assertNotIn("--silent", out)
        self.assertNotEqual(git(self.repo, "ls-remote", "origin", "main").stdout.split()[0], self.sha("main"))

    def test_a_finding_in_a_message_or_tag_blocks_the_push(self):
        git(self.repo, "switch", "-c", "feature")
        git(self.repo, "commit", "--allow-empty", "-m", "chore: note", "-m", MARKER)
        self.blocked(self.push("feature"), "Betterleaks found")
        self.assertEqual(git(self.repo, "tag", "-a", "v1", "-m", MARKER, "main").returncode, 0)
        self.blocked(self.push("v1"), "Betterleaks found")
        # The same tag inside another one, without a name of its own.
        git(self.repo, "tag", "-a", "outer", "-m", "clean", "v1")
        git(self.repo, "tag", "-d", "v1")
        self.blocked(self.push("outer"), "Betterleaks found")

    def test_only_outgoing_commits_are_scanned_with_the_flags_of_ci(self):
        flags = ["--include=merges,commit-messages,tag-messages", "--redact", "--silent", "--no-allow-signatures"]
        first = self.sha("main")
        noise = {"BETTERLEAKS_CONFIG": "/nowhere", "BETTERLEAKS_VALIDATE": "true", "GITLEAKS_CONFIG": "/nowhere"}
        self.assertEqual(self.push("main", **noise).returncode, 0)
        (args, env), = self.scans()
        self.assertEqual(args, ["git", ".", f"--revision={first}", *flags])
        self.assertEqual([k for k in env if k.startswith(("BETTERLEAKS_", "GITLEAKS_"))], [])
        self.assertEqual(env,  # only the three Git isolation variables, no other GIT_*, BETTERLEAKS_* or GITLEAKS_* from outside
                         {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_SYSTEM": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"})
        ci = (REPO / ".github/workflows/ci.yml").read_text()
        for flag in flags:
            self.assertIn(flag, ci)

        git(self.repo, "commit", "--allow-empty", "-m", "chore: more")
        second = self.sha("main")
        self.assertEqual(self.push("main").returncode, 0)
        self.assertEqual(self.revisions(), [f"--revision={first}..{second}"])

    def test_tags_are_peeled_and_equal_scans_run_once(self):
        first = self.sha("main")
        git(self.repo, "tag", "-a", "v1", "-m", "first")
        git(self.repo, "tag", "-a", "v1-again", "-m", "a tag of a tag", "v1")
        self.assertEqual(self.push("main", "v1", "v1-again").returncode, 0)
        self.assertEqual(self.revisions(), [f"--revision={first}"])
        # A moved annotated tag: the old side is a tag object too.
        git(self.repo, "commit", "--allow-empty", "-m", "chore: more")
        git(self.repo, "tag", "-f", "-a", "v1", "-m", "second")
        self.assertEqual(self.push("--force", "v1").returncode, 0)
        self.assertEqual(self.revisions(), [f"--revision={first}..{self.sha('main')}"])

    def test_a_tag_that_betterleaks_would_not_read_is_refused(self):
        git(self.repo, "tag", "-a", "v1", "-m", "first")
        tag = self.sha("v1")
        git(self.repo, "tag", "-d", "v1")
        self.blocked(self.push(f"{tag}:refs/tags/v1"), "push it by its local tag name")

    def test_a_deletion_is_not_scanned(self):
        self.assertEqual(self.push("main:refs/heads/old").returncode, 0)
        self.scans()
        self.assertEqual(self.push("--delete", "old").returncode, 0)
        self.assertEqual(self.scans(), [])

    def test_a_scanner_error_blocks_the_push(self):
        self.blocked(self.push("main", FAKE_EXIT="126"), "Betterleaks failed with exit code 126")

    def test_a_missing_or_different_betterleaks_blocks_the_push(self):
        tools = self.base / "bin"
        tools.mkdir()
        for name in ("git", "make", "python3"):
            (tools / name).symlink_to(sys.executable if name == "python3" else shutil.which(name))
        odd = "home of " + "er" + "in"
        for env, found in (({"BETTERLEAKS_BIN": "", "PATH": str(tools)}, "it was not found in PATH"),
                           ({"FAKE_VERSION": "2.0.2"}, "version 2.0.2 was found"),
                           ({"FAKE_VERSION": "dev"}, "version dev was found"),
                           ({"FAKE_VERSION": odd}, "the installed one gives no version"),
                           ({"BETTERLEAKS_BIN": str(self.base / "gone")}, "the installed one does not start")):
            with self.subTest(found=found):
                out = self.blocked(self.push("main", **env), found)
                self.assertIn(f"Betterleaks {VERSION} must check every push", out)
                self.assertIn("make install-betterleaks", out)
                self.assertNotIn(odd, out)
        self.assertEqual(self.scans(), [])
        # The same program is accepted once it is in PATH under its own name.
        (tools / "betterleaks").symlink_to(SCANNER)
        result = self.push("main", BETTERLEAKS_BIN="", PATH=str(tools))
        self.assertEqual(result.returncode, 0, self.output(result))


class PinTest(unittest.TestCase):
    def test_ci_and_the_local_scan_use_the_same_release(self):
        ci = (REPO / ".github/workflows/ci.yml").read_text()
        version, digest = check.read_pin()
        self.assertEqual(check.check_pin(ci), [])
        for old, new in ((version, "9.9.9"), (digest, "0" * 64), ("VERSION:", "OTHER:"), ("SHA256:", "OTHER:"),
                         (f"VERSION: '{version}'", f"VERSION: '{version}'\n          VERSION: '9.9.9'")):
            with self.subTest(new=new):
                self.assertIn("differs from tools/betterleaks.json", check.check_pin(ci.replace(old, new))[0])


class PersonalPatternsTest(RepoTest):
    """The owner's optional list (ADR 0015). All patterns here are made up."""

    WORD = "Zeb" + "ulon Quux" + "ington"
    REGEX = "gad" + r"get-\d+"
    MATCH = "gad" + "get-77"

    def setUp(self):
        super().setUp()
        self.list = self.base / "made-up-list.txt"
        self.list.write_text(f"\ufeff# made up\r\n\r\n  {self.WORD}  \r\nre:{self.REGEX}\r\n", encoding="utf-8")
        self.env = {"AGENTROL_PERSONAL_PATTERNS": str(self.list)}

    def check(self, *args, **env):
        return run("python3", "tools/check.py", *args, cwd=self.repo, env={**self.env, **env})

    def hidden(self, result, *texts):
        out = self.output(result)
        self.assertNotEqual(result.returncode, 0, out)
        for text in texts:
            self.assertIn(text, out)
        for secret in (self.WORD, self.REGEX, self.MATCH, "zeb" + "ulon", "quux" + "ington", "gad" + "get", self.list.name):
            self.assertNotIn(secret.lower(), out.lower())
        self.assertNotIn("Traceback", out)

    def test_a_commit_with_a_personal_pattern_is_blocked(self):
        for text in (self.WORD, self.WORD.upper(), self.MATCH, self.MATCH.title()):
            (self.repo / "notes.md").write_text(f"# Notes\n\nfor {text}.\n")
            self.hidden(self.commit("docs: add notes", env=self.env), "notes.md: personal pattern found")
            self.hidden(self.check(), "notes.md: personal pattern found")
        (self.repo / "notes.md").write_text("clean\n")
        result = self.commit("docs: add notes", env=self.env)
        self.assertEqual(result.returncode, 0, self.output(result))
        self.assertNotIn("warning", self.output(result))

    def test_a_message_with_a_personal_pattern_is_blocked(self):
        (self.repo / "notes.md").write_text("clean\n")
        self.hidden(self.commit(f"docs: add notes\n\nfor {self.WORD}", env=self.env), "commit message: personal pattern found")

    def test_file_and_folder_names_are_hidden(self):
        folder = self.repo / "people" / self.MATCH
        folder.mkdir(parents=True)
        (folder / "a.md").write_text("clean\n")
        (self.repo / f"{self.WORD}.md").write_text("[gone](gone.md)\n")
        found = ("people/<file name with private data>: personal pattern found",
                 "./<file name with private data>: personal pattern found")
        self.hidden(self.check(), "./<file name with private data>: broken link", *found)
        git(self.repo, "add", "-A")
        self.hidden(self.check("--staged"), *found)
        (self.repo / "logo.svg").write_text(f"<svg on{self.MATCH.replace('-', '')}='x' on{'zed'}='x'/>\n")
        self.list.write_text(f"{self.WORD}\nre:{self.REGEX}\non{self.MATCH.replace('-', '')}\n")
        self.hidden(self.check(), "logo.svg: not allowed in a logo file: private data", "not allowed in a logo file: onzed=")

    def test_a_push_with_a_personal_pattern_is_blocked(self):
        def push(ref):
            return git(self.repo, "push", "origin", ref, env=self.env)

        self.assertEqual(self.commit("chore: start").returncode, 0)
        self.assertEqual(push("main").returncode, 0)
        (self.repo / f"{self.MATCH}.md").write_text(f"for {self.WORD}\n")
        self.commit("chore: add", hooks=False)
        git(self.repo, "rm", "-rq", f"{self.MATCH}.md")
        self.commit(f"chore: drop {self.WORD}", hooks=False)
        result = push("main")
        # Git itself prints the name of the branch, but never the list or a match.
        self.hidden(result, "./<file name with private data>: personal pattern found")
        self.assertRegex(self.output(result), r"(?m)^commit [0-9a-f]{10}: personal pattern found$")

        git(self.repo, "switch", "-c", "clean", "origin/main")
        git(self.repo, "tag", "-a", "v1", "-m", f"for {self.WORD}")
        result = push("v1")
        self.hidden(result)
        self.assertRegex(self.output(result), r"(?m)^tag [0-9a-f]{10}: personal pattern found$")

        # Git's own error message repeats the ref name, so only the output of the check counts here.
        line = f"refs/heads/clean {git(self.repo, 'rev-parse', 'HEAD').stdout.strip()} refs/heads/{self.MATCH} {'0' * 40}\n"
        result = subprocess.run(["python3", "tools/check.py", "--pre-push"], input=line, cwd=self.repo,
                                env=clean_env(self.env), capture_output=True, text=True)
        self.hidden(result, "destination ref: personal pattern found")

    def test_a_missing_or_empty_list_warns_unless_it_is_required(self):
        gone = str(self.base / "gone.txt")
        for text in (None, "", "# only a comment\n"):
            if text is not None:
                Path(gone).write_text(text)
            for required in ("", "0"):
                result = self.check(AGENTROL_PERSONAL_PATTERNS=gone, AGENTROL_REQUIRE_PERSONAL_PATTERNS=required)
                self.assertEqual(result.returncode, 0, self.output(result))
                self.assertIn("warning: no list of personal patterns", result.stderr)
                self.assertNotIn(gone, self.output(result))
            for mode in ((), ("--staged",), ("--pre-push",), ("--commit-msg", "Makefile")):
                result = self.check(*mode, AGENTROL_PERSONAL_PATTERNS=gone, AGENTROL_REQUIRE_PERSONAL_PATTERNS="1")
                self.assertEqual(result.returncode, 1)
                self.assertIn("the list is required, but it is missing or empty", result.stdout)

    def test_a_list_that_cannot_be_used_blocks_with_a_safe_message(self):
        for bad in ("(" + self.REGEX, "", self.REGEX + "|", "(?P<" + self.WORD + ">x)"):
            self.list.write_text(f"{self.WORD}\nre:{bad}\n")
            self.hidden(self.check(), "a line that starts with re: is missing or is not a usable regular expression")
        self.list.write_bytes(b"\xff\xfe\x00")
        self.hidden(self.check(), "the list could not be read")
        self.list.unlink()
        self.list.symlink_to("gone")
        self.hidden(self.check(), "the list could not be read")
        self.list.unlink()
        self.list.mkdir()
        self.hidden(self.check(), "the list could not be read")
        self.list.rmdir()
        inside = self.repo / "list.txt"
        inside.write_text(self.WORD)
        self.hidden(self.check(AGENTROL_PERSONAL_PATTERNS=str(inside)), "the list must stay outside the repository")
        self.list.symlink_to(inside)
        self.hidden(self.check(), "the list must stay outside the repository")

    def test_the_default_place_of_the_list(self):
        (self.repo / "notes.md").write_text(self.WORD + "\n")
        home, config = self.base / "home", self.base / "config"
        for folder in (home / ".config", config):
            (folder / "repository-privacy").mkdir(parents=True)
        for path, env in ((config, {"XDG_CONFIG_HOME": str(config)}),
                          (home / ".config", {"XDG_CONFIG_HOME": "", "HOME": str(home)}),
                          (home / ".config", {"XDG_CONFIG_HOME": "relative", "HOME": str(home)})):
            place = path / "repository-privacy" / "personal-patterns.txt"
            place.write_text(self.WORD)
            self.hidden(self.check(AGENTROL_PERSONAL_PATTERNS="", **env), "notes.md: personal pattern found")
            place.unlink()

    def test_the_shared_variable_comes_first(self):
        (self.repo / "notes.md").write_text(self.WORD + "\n")
        other = self.base / "other.txt"
        other.write_text("not-in-any-" + "file\n")
        for shared, own, found in ((self.list, other, True), (other, self.list, False), ("", self.list, True)):
            result = self.check(PROJECT_PRIVACY_FILE=str(shared), AGENTROL_PERSONAL_PATTERNS=str(own))
            if found:
                self.hidden(result, "notes.md: personal pattern found")
            else:
                self.assertEqual(result.returncode, 0, self.output(result))

    def test_the_rules_of_a_betterleaks_file_are_used(self):
        spaced = self.WORD.replace(" ", "[ _-]")
        self.list.write_text(f"""# made up
title = "Made up"

[[rules]]
id = "personal-name-1"
description = "Name {self.WORD}"
regex = '(?i)\\b{spaced}\\b'
keywords = ["ignored"]

[[rules]]
id = "personal-device-1"
regex = '{self.REGEX}'
path = "ignored"
""")
        for text in (self.WORD, self.WORD.upper().replace(" ", "_"), self.MATCH):
            (self.repo / "notes.md").write_text(f"for {text}.\n")
            self.hidden(self.check(), "notes.md: personal pattern found")
            self.hidden(self.commit("docs: add notes", env=self.env), "notes.md: personal pattern found")
        (self.repo / "notes.md").write_text("clean\n")
        self.hidden(self.commit(f"docs: add notes\n\nfor {self.WORD}", env=self.env), "commit message: personal pattern found")
        (self.repo / f"{self.MATCH}.md").write_text("clean\n")
        self.hidden(self.check(), "./<file name with private data>: personal pattern found")
        (self.repo / f"{self.MATCH}.md").unlink()
        # Without (?i), upper and lower case count, as in Betterleaks. An id or description is not a pattern.
        (self.repo / "notes.md").write_text(f"{self.MATCH.upper()} personal-name-1\n")
        result = self.check()
        self.assertEqual(result.returncode, 0, self.output(result))
        self.assertNotIn("warning", self.output(result))

    def test_a_broken_betterleaks_file_blocks_with_a_safe_message(self):
        name, unusable = f'id = "{self.WORD}"', "the regex of a rule is missing or is not a usable regular expression"
        good = f"[[rules]]\nregex = '{self.REGEX}'\n"
        second = f"{good}[[rules]]\n{name}\n"
        for text, message in ((f"[[rules]]\n{name}\nregex = '{self.WORD}\n", "not valid TOML"),
                              (f"[[rules]\n{name}\n", "not valid TOML"),
                              (f"{self.WORD}\n{good}", "not valid TOML"),  # plain lines and rules in one file
                              (f"regex = {self.WORD}\n", "not valid TOML"),
                              (f"title = '{self.WORD}'\n", "has no [[rules]]"),
                              (f"[rules]\n{name}\n", "has no [[rules]]"),
                              (f"rules = []\n{name}\n", "has no [[rules]]"),
                              (f"rules = ['{self.WORD}']\n", unusable),
                              (second, unusable),
                              (second + "regex = 7\n", unusable),
                              (second + "regex = ''\n", unusable),
                              (second + f"regex = '({self.WORD}'\n", unusable),
                              # Go and Python read these differently.
                              (second + f"regex = '{self.WORD}[[:digit:]]'\n", unusable),
                              (second + f"regex = '{self.WORD}[^[:space:]]'\n", unusable),
                              (second + f"regex = '{self.WORD}[a--z]'\n", unusable),
                              (second + f"regex = '{self.WORD}\\pL'\n", unusable)):
            with self.subTest(text=text):
                self.list.write_text(text)
                self.hidden(self.check(), message)
        self.hidden(self.commit("docs: add notes", env=self.env), unusable)

    def test_how_patterns_match(self):
        def found(patterns, text):
            return check.PersonalPatterns(patterns).found_in(text)

        self.assertTrue(found("a.b", "xA.Bx"))
        self.assertFalse(found("a.b", "axb"))  # a word is never a regular expression
        self.assertTrue(found("re:a.b", "AXB"))
        self.assertTrue(found("re:^b$", "a\nb\nc"))
        self.assertTrue(found("stra\u00dfe", "STRASSE"))
        for pattern in ("Jos\u00e9", "re:jos\u00e9"):
            self.assertTrue(found(pattern, "jose\u0301"))
            self.assertFalse(found(pattern, "jose"))
        self.assertFalse(found("", "anything"))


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
        for good in ("icon@2x.png", "logo@2x-dark.png", "logo@2x_dark.png", "logo@3x-v2.webp", "hero@1x.jpg", "mark@2x.SVG",
                     "logo@2x--dark.png", "logo@2x-dark-v2.png", "logo@2x-dark_v2-b_c.png", "logo@2x_-dark.png"):
            self.assertEqual(check.check_private(good), [], good)
        for bad in ("al" + "ice@" + "2x.com", "al" + "ice@" + "2x-dark.com", "al" + "ice@" + "12x.png", "al" + "ice@" + "2x.png.test", "al" + "ice@" + "2y.png",
                    "al" + "ice@" + "2x-.png", "al" + "ice@" + "2x_.png", "al" + "ice@" + "2x-a__b.png"):
            self.assertIn("email address", check.check_private(bad), bad)

    def test_a_long_image_name_is_checked_quickly(self):
        # Long enough to take seconds with a pattern that can read it in many ways, but too short to hang the tests.
        name = "al" + "ice@" + "2x-" + "-" * 38 + ".zz"
        start = time.process_time()
        self.assertIn("email address", check.check_private(name))
        self.assertLess(time.process_time() - start, 1)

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
        for name in ("\u00e9l" + "odie", "\u0142uk" + "asz", "\u738b" + "wei"):
            self.assertIn("home folder of a real user", check.check_private(f"/home/{name}/notes"), name)
        self.assertEqual(check.check_private("/home/\u2026 and /home/you/\u00e9t\u00e9"), [])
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

    def test_default_account_names_are_ordinary_words(self):
        for name in ("ubuntu", "admin", "debian", "linux", "build", "Ubuntu"):
            with mock.patch.object(check.getpass, "getuser", return_value=name), \
                 mock.patch.object(check.socket, "gethostname", return_value=name):
                self.assertEqual(check.check_private(f"make {name} on {name}-24.04"), [], name)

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
