#!/bin/sh
# Runs before an agent's tool call and refuses a start on a subscription that is too low.
# The decision and the limits are in the quota tool (tools/t3-quota-mcp in agentrol, ADR 0009).
# Usage, from the settings of an agent tool: quota-start.sh <claude|codex|antigravity|vibe|cursor|muse>
#
# If the quota tool is missing or fails, every start is refused. Other tool calls still work.

tool=$1
input=$(cat)

for program in "$HOME/go/bin/t3-quota-mcp" "$(command -v t3-quota-mcp)"; do
  if [ -x "$program" ] && answer=$(printf '%s' "$input" | "$program" --start-check "$tool" 2>/dev/null) && [ -n "$answer" ]; then
    printf '%s\n' "$answer"
    exit 0
  fi
done

# Some agent tools call this script for every MCP tool, so look for a start by name.
case $input in
  *delegate_task*|*create_threads*|*t3_thread_launch*|*t3_thread_send*|*t3_thread_configure*|*t3_queue*|*schedule_task*|*run_scheduled_task_now*) ;;
  *spawn_agent*|*invoke_subagent*|*agents_spawn*|*send_message*|*send_input*|*followup_task*) ;;
  *'"Agent"'*|*'"Task"'*|*'"Workflow"'*|*'"SendMessage"'*|*'"RemoteTrigger"'*) ;;
  *) [ "$tool" = cursor ] && printf '{"permission":"allow"}\n' || printf '{}\n'; exit 0 ;;
esac

why='Start refused: the quota tool is missing, too old, or failed. Ask the owner to install it: make -C tools/t3-quota-mcp install, in the agentrol folder.'
case $tool in
  antigravity|vibe) printf '{"decision":"deny","reason":"%s"}\n' "$why" ;;
  cursor) printf '{"permission":"deny","user_message":"%s","agent_message":"%s"}\n' "$why" "$why" ;;
  *) printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"%s"}}\n' "$why" ;;
esac
