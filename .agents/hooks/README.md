# Quota check

`quota-start.sh` runs before an agent's tool call and refuses a start on a subscription that is too low. The rule is in [routing: Quota gate](../routing.md#quota-gate). The limits and the decision are in the quota tool `t3-quota-mcp`, which must be installed on the computer. If it is missing, every start is refused.

| Agent tool | Settings file | What the owner does once | Seen to refuse a real call |
|---|---|---|---|
| Claude | `.claude/settings.json` | Nothing | Yes, a message to a thread and a built-in sub-agent |
| Gemini (Antigravity) | `.agents/hooks.json` | Nothing | Yes, a message to a thread |
| Codex | `.codex/hooks.json` | Open `codex` in the project, type `/hooks`, and trust `quota-start.sh`. Repeat this when the entry changes. Until then Codex skips the check | Not yet |
| Mistral Vibe | `.vibe/hooks.toml` | Open `vibe` in the project and trust the folder. Until then Vibe skips the check | Not yet |
| Grok (Cursor) | `.cursor/hooks.json` | Unknown | Not yet |
| Muse | None yet | | No, so only the written rule counts there |

**It covers** new threads, delegated tasks, messages to threads, a switch to another subscription, scheduled tasks when they are saved or run by hand, and the built-in sub-agents of each tool.

**It does not see** a new task that an agent does itself, a scheduled task when it fires, or an agent that is started with a shell command.

Refusals and used exceptions are logged in `~/.cache/t3-quota-mcp/starts.log`, without the text of the tasks.
