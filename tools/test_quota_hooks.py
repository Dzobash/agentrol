#!/usr/bin/env python3
"""Tests that the settings of each agent tool call the quota check for every start (ADR 0009)."""

import json
import re
import subprocess
import tempfile
import tomllib
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SCRIPT = ".agents/hooks/quota-start.sh"
# T3 Code gives some agent tools only the wrapper tool_call, with the real tool inside.
T3 = ("delegate_task", "create_threads", "t3_thread_launch", "t3_thread_send", "t3_thread_send_attachments",
      "t3_thread_configure", "t3_queue", "schedule_task", "run_scheduled_task_now", "tool_call")


def load(name):
    return json.loads((ROOT / name).read_text())


class HookTest(unittest.TestCase):
    def matches(self, matcher, prefixes, own, harmless=()):
        for name in [p + t for p in prefixes for t in T3] + own:
            self.assertRegex(name, matcher)
        for name in harmless or ("Bash", "Read", prefixes[0] + "t3_thread_read"):
            self.assertIsNone(re.search(matcher, name), name)

    def test_claude(self):
        group, = load(".claude/settings.json")["hooks"]["PreToolUse"]
        self.matches(group["matcher"], ["mcp__t3-code__"], ["Agent", "Task", "Workflow", "SendMessage", "RemoteTrigger"])
        self.assertEqual(group["hooks"][0]["onFailure"], "block")

    def test_codex(self):
        group, = load(".codex/hooks.json")["hooks"]["PreToolUse"]
        self.matches(group["matcher"], ["mcp__t3_code__", "mcp__t3-code__", "mcp__t3_code_direct__"],
                     [space + name for space in ("", "collaboration", "multi_agent_v1")
                      for name in ("spawn_agent", "spawn_agents_on_csv", "send_input", "send_message", "followup_task")])
        self.assertEqual(group["hooks"][0]["onFailure"], "block")

    def test_antigravity(self):
        group, = load(".agents/hooks.json")["quota-start"]["PreToolUse"]
        self.matches(group["matcher"], ["mcp_t3-code_"], ["call_mcp_tool", "invoke_subagent", "run_workflow", "swarm", "send_message"])

    def test_cursor(self):
        hook, = load(".cursor/hooks.json")["hooks"]["preToolUse"]
        self.matches(hook["matcher"], ["MCP:"], ["Task"])
        self.assertTrue(hook["failClosed"])

    def test_vibe(self):
        hook, = tomllib.loads((ROOT / ".vibe/hooks.toml").read_text())["hooks"]
        self.assertTrue(hook["strict"] and hook["match"].startswith("re:"))
        self.matches(hook["match"][3:], ["mcp_t3_code."], ["agents_spawn", "agents.spawn", "agents.send_message"])

    def test_grok(self):
        group, = load(".grok/hooks/quota-start.json")["hooks"]["PreToolUse"]
        self.matches(group["matcher"], ["t3-code__"], ["spawn_subagent", "send_subagent_message", "Task", "Agent", "workflow", "use_tool", "SendMessage", "SendInput", "RemoteTrigger"],
                     harmless=("Bash", "Read", "run_terminal_command"))
        self.assertTrue(group["hooks"][0]["failClosed"])

    def test_every_command_names_the_script_itself(self):
        """An agent tool that reads another one's settings may ignore "args". What is left would then be
        a bare "sh", which runs its input, and so the text of a task, as commands."""
        found = 0
        for name in (".claude/settings.json", ".codex/hooks.json", ".agents/hooks.json", ".cursor/hooks.json", ".grok/hooks/quota-start.json", ".vibe/hooks.toml"):
            data = tomllib.loads((ROOT / name).read_text()) if name.endswith(".toml") else load(name)
            waiting = [data]
            while waiting:
                item = waiting.pop()
                waiting += item.values() if isinstance(item, dict) else item if isinstance(item, list) else []
                if isinstance(item, dict) and "command" in item:
                    found += 1
                    self.assertRegex(item["command"], r'^sh [^|;&]*\.agents/hooks/quota-start\.sh"? [a-z]+', name)
                    self.assertNotIn("args", item, name)
        self.assertEqual(found, 6)

    def test_the_claude_entry_answers_claude_and_grok_in_their_format(self):
        command = load(".claude/settings.json")["hooks"]["PreToolUse"][0]["hooks"][0]["command"]
        text = {"prompt": 'x `echo RAN >&2` "hookEventName"'}
        claude = {"hook_event_name": "PreToolUse", "tool_name": "Agent", "tool_input": {**text, "hookEventName": "hookEventName"}}
        grok = {"hookEventName": "PreToolUse", "toolName": "Agent", "toolInput": text}
        for env, start, answer in (("CLAUDE_PROJECT_DIR", claude, "hookSpecificOutput"), ("GROK_WORKSPACE_ROOT", grok, "decision")):
            done = subprocess.run(["/bin/sh", "-c", command], cwd="/", input=json.dumps(start), text=True, capture_output=True,
                                  env={"HOME": "/nonexistent", "PATH": "/usr/bin:/bin", env: str(ROOT), "GROK_HOOK_EVENT": "PreToolUse"})
            self.assertEqual((done.returncode, done.stderr, list(json.loads(done.stdout))[0]), (0, "", answer))

    def run_script(self, tool, call):
        # Without a home folder and with a bare PATH, the quota tool cannot be found.
        done = subprocess.run(["/bin/sh", str(ROOT / SCRIPT), tool], input=json.dumps(call), text=True,
                              capture_output=True, env={"HOME": "/nonexistent", "PATH": "/usr/bin:/bin"})
        self.assertEqual(done.returncode, 0, done.stderr)
        return json.loads(done.stdout)

    def test_a_missing_quota_tool_refuses_starts_and_nothing_else(self):
        start = {"tool_name": "mcp__t3-code__t3_thread_send", "tool_input": {"threadId": "x", "message": "New task"}}
        read = {"tool_name": "mcp__t3-code__t3_thread_read", "tool_input": {"threadId": "x"}}
        for tool in ("claude", "codex", "muse"):
            self.assertEqual(self.run_script(tool, start)["hookSpecificOutput"]["permissionDecision"], "deny")
            self.assertEqual(self.run_script(tool, read), {})
        for tool in ("antigravity", "vibe"):
            self.assertEqual(self.run_script(tool, start)["decision"], "deny")
            self.assertEqual(self.run_script(tool, read), {})
        self.assertEqual(self.run_script("cursor", start)["permission"], "deny")
        self.assertEqual(self.run_script("cursor", read), {"permission": "allow"})

    def test_a_missing_quota_tool_still_lets_threads_stop(self):
        call = lambda name, args: {"tool_name": name, "tool_input": args}
        send, queue = "mcp__t3-code__t3_thread_send", "mcp__t3-code__t3_queue"
        for wanted, tool, given in (
            ("allow", "claude", call(send, {"threadId": "x", "message": "STOP"})),
            ("allow", "claude", call("SendMessage", {"to": "x", "message": "stop"})),
            ("allow", "claude", call(queue, {"action": "cancel", "queuedRunId": "x"})),
            ("allow", "vibe", call("mcp_t3_code.tool_call", {"name": "t3_queue", "arguments": {"action": "list"}})),
            ("allow", "antigravity", {"toolCall": {"name": "send_message", "args": {"Recipient": "x", "Message": "STOP"}}}),
            ("allow", "codex", call("send_input", {"id": "x", "input": "STOP"})),
            ("allow", "cursor", call("MCP:t3_thread_send", json.dumps({"threadId": "x", "message": "STOP"}))),
            ("allow", "vibe", call("mcp_t3_code.tool_call", {"name": "t3_queue", "arguments": json.dumps({"action": "cancel"})})),
            ("allow", "claude", call("mcp__t3-code__t3_thread_configure", {"threadId": "x"})),
            ("allow", "grok", {"toolName": "send_subagent_message", "toolInput": {"message": "STOP"}}),
            *[("deny", "grok", {"toolName": name, "toolInput": {"prompt": "x"}})
              for name in ("spawn_subagent", "SubAgent", "create_subagent", "launch_task", "run_agent", "start_workflow")],
            *[("allow", "grok", {"toolName": name, "toolInput": {"id": "x"}}) for name in ("get_task_output", "TaskStop", "t3-code__t3_thread_read")],
            ("deny", "grok", {"toolName": "use_tool", "toolInput": {"tool": "Task", "input": {"prompt": "x"}}}),
            ("deny", "grok", {"toolName": "use_tool", "toolInput": {"tool": "t3-code__t3_queue", "input": json.dumps({"action": "edit", "text": "x"})}}),
            ("allow", "grok", {"toolName": "use_tool", "toolInput": {"tool": "t3-code__t3_thread_read", "input": {"threadId": "x"}}}),
            ("deny", "grok", {"toolName": "use_tool", "toolInput": {"tool": "Task", "input": {"prompt": 'a__b "tool":"a__b"'}}}),
            ("deny", "grok", {"toolName": "spread_agent", "toolInput": {"prompt": "a__b"}}),
            ("allow", "grok", {"toolName": "use_tool", "toolInput": {"tool": "read_file", "input": {"path": "agent"}}}),
            # The order of the fields and other names in the arguments change nothing.
            *[("deny", "grok", {"toolName": "use_tool", "toolInput": {"input": {"name": name, "prompt": "x"}, "tool": tool}})
              for name in ("worker", "get_report", "a__b") for tool in ("spawn_subagent", "Task", "RemoteTrigger", "t3-code__delegate_task")],
            ("deny", "grok", {"toolName": "use_tool", "toolInput": json.dumps({"tool": "Task", "input": {"prompt": "x"}})}),
            ("allow", "grok", {"toolName": "use_tool", "toolInput": json.dumps({"tool": "read_file", "input": {"path": "x"}})}),
            ("allow", "grok", {"toolName": "use_tool", "toolInput": {"tool": "t3-code__t3_queue", "input": {"action": "cancel"}}}),
            ("allow", "grok", {"toolName": "chat__send_message", "toolInput": {"message": "x"}}),
            ("allow", "grok", {"toolName": "send_subagent_message", "toolInput": {"text": "STOP"}}),
            ("allow", "grok", {"toolName": "use_tool", "toolInput": {"tool": "t3-code__t3_thread_send", "input": {"threadId": "x", "message": "STOP"}}}),
            ("allow", "grok", {"toolName": "use_tool", "toolInput": json.dumps({"tool": "send_message", "input": {"message": "STOP"}})}),
            ("deny", "grok", {"toolName": "use_tool", "toolInput": json.dumps({"tool": "send_message", "input": {"message": "STOP", "text": "new"}})}),
            ("deny", "grok", {"toolName": "send_message", "toolInput": {"message": "STOP the old work and start PR 2"}}),
            *[(wanted, "grok", {"toolName": tool, "toolInput": {"name": "t3_thread_send", "arguments": form({"threadId": "x", "message": text})}})
              for tool in ("t3-code__tool_call", "mcp__t3-code__tool_call", "use_tool") for form in (dict, json.dumps)
              for wanted, text in (("allow", "STOP"), ("deny", "New task"), ("deny", 'New "message":"STOP"'))],
            ("deny", "grok", {"toolName": "use_tool", "toolInput": {"tool": "send_input", "input": {"id": "x", "input": '{"message":"STOP"} Now do this'}}}),
            ("deny", "grok", {"toolName": "spawn", "toolInput": {"text": "x"}}),
            ("deny", "grok", {"toolName": "SendInput", "toolInput": {"id": "x", "input": "New task"}}),
            ("deny", "grok", {"toolName": "send_input", "toolInput": {"id": "x", "input": '{"message":"STOP"} Now do this'}}),
            ("deny", "grok", {"toolName": "send_message", "toolInput": {"message": "New task", "text": "STOP"}}),
            ("deny", "grok", {"toolName": "spawn_subagent", "toolInput": {"prompt": "x", "message": "STOP"}}),
            ("deny", "grok", {"toolName": "spawn_subagent", "toolInput": {"message": "STOP"}}),
            ("deny", "grok", {"toolName": "t3-code__delegate_task", "toolInput": {"task": "x"}}),
            ("deny", "claude", call("mcp__t3-code__t3_thread_configure", {"modelSelection": {"instanceId": "codex", "model": "x"}})),
            ("deny", "vibe", call("mcp_t3_code.tool_call", {"name": "t3_queue", "arguments": json.dumps({"action": "edit", "text": "New"})})),
            ("deny", "claude", call(queue, {"action": "edit", "text": 'Review the failing test for "message":"STOP"'})),
            ("deny", "claude", call(queue, {"action": "promote_to_steer", "queuedRunId": "x"})),
            ("deny", "claude", call(send, {"threadId": "x", "message": "Look at t3_queue"})),
            ("deny", "cursor", call("MCP:t3_thread_send", json.dumps({"threadId": "x", "message": 'Test "message":"STOP"'}))),
            ("allow", "codex", call("collaborationsend_message", {"target": "agent", "message": "STOP"})),
            ("deny", "codex", call("collaborationfollowup_task", {"target": "agent", "message": "x"})),
            ("deny", "claude", call("RemoteTrigger", {"action": "create", "body": {"prompt": "check t3_queue"}})),
            ("deny", "codex", call("send_input", {"id": "x", "input": 'New task: "message": "STOP"'})),
            ("deny", "antigravity", {"toolCall": {"name": "run_workflow", "args": {"Script": "x"}}}),
            ("deny", "antigravity", {"toolCall": {"name": "swarm", "args": {"action": "add", "name": "w1"}}}),
            ("allow", "antigravity", {"toolCall": {"name": "swarm", "args": {"action": "kill", "name": "w1"}}}),
            ("deny", "claude", call(queue, {"action": "edit", "text": "New task"})),
            ("deny", "claude", call(send, {"threadId": "x", "message": "STOP. Start PR 2."})),
            ("deny", "claude", call(send, {"threadId": "x", "message": 'New task: "message": "STOP"'})),
            ("deny", "claude", call(send + "_attachments", {"message": "STOP", "attachments": [{"id": "task"}]})),
            ("deny", "claude", call("mcp__t3-code__delegate_task", {"task": "x", "message": "STOP"})),
            ("deny", "vibe", call("agents.spawn", {"task": "x"})),
            ("deny", "vibe", call("agents_spawn", {"task": "x"})),
        ):
            with self.subTest(given):
                self.assertEqual("deny" in json.dumps(self.run_script(tool, given)), wanted == "deny")

    def test_an_older_quota_tool_counts_as_missing(self):
        # An older version answers like this for a tool it does not know. Grok may not read that format.
        reason = "Start refused by the quota check (unknown): the quota check does not know this agent tool. Ask the owner."
        with tempfile.TemporaryDirectory() as home:
            program = Path(home, "go/bin/t3-quota-mcp")
            program.parent.mkdir(parents=True)
            program.write_text("#!/bin/sh\ncat >/dev/null\necho '%s'\n" % json.dumps({"hookSpecificOutput": {"permissionDecisionReason": reason}}))
            program.chmod(0o755)
            for name, answer in (("spawn_subagent", "deny"), ("read_file", None)):
                done = subprocess.run(["/bin/sh", str(ROOT / SCRIPT), "grok"], input=json.dumps({"toolName": name, "toolInput": {}}), text=True,
                                      capture_output=True, env={"HOME": home, "PATH": "/usr/bin:/bin"})
                self.assertEqual(json.loads(done.stdout).get("decision"), answer)

    def test_a_missing_script_refuses_in_the_tools_that_let_failures_through(self):
        codex = load(".codex/hooks.json")["hooks"]["PreToolUse"][0]["hooks"][0]["command"]
        gemini = load(".agents/hooks.json")["quota-start"]["PreToolUse"][0]["hooks"][0]["command"]
        # Outside a Git checkout the script is not found.
        run = lambda c: subprocess.run(["/bin/sh", "-c", c], cwd="/", input="{}", text=True, capture_output=True)
        self.assertEqual(run(codex).returncode, 2)
        self.assertEqual(json.loads(run(gemini).stdout)["decision"], "deny")


if __name__ == "__main__":
    unittest.main()
