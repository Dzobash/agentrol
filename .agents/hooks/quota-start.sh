#!/bin/sh
# Runs before an agent's tool call and refuses a start on a subscription that is too low.
# The decision and the limits are in the quota tool (tools/t3-quota-mcp in agentrol, ADR 0009).
# Usage, from the settings of an agent tool: quota-start.sh <claude|codex|antigravity|vibe|cursor|muse>
#
# If the quota tool is missing, fails, or hangs, every start is refused. Other tool calls still work.

tool=$1
input=$(cat)

# Some agent tools let a call through when its hook takes too long, so give up before that.
limit=
command -v timeout >/dev/null 2>&1 && limit='timeout 25'

for program in "$HOME/go/bin/t3-quota-mcp" "$(command -v t3-quota-mcp)"; do
  if [ -x "$program" ] && answer=$(printf '%s' "$input" | $limit "$program" --start-check "$tool" 2>/dev/null) && [ -n "$answer" ]; then
    printf '%s\n' "$answer"
    exit 0
  fi
done

allow() {
  [ "$tool" = cursor ] && printf '{"permission":"allow"}\n' || printf '{}\n'
  exit 0
}

# Without the quota tool, find starts by name. Quotes inside a text are escaped in JSON,
# so a pattern with plain quotes only matches real fields and never the text of a task.
flat=$(printf '%s' "$input" | tr -d ' \t\r\n' | tr '[:upper:]' '[:lower:]')
case $flat in
  *delegate_task*|*create_threads*|*t3_thread_launch*|*t3_thread_send_attachments*|*schedule_task*|*run_scheduled_task_now*) ;;
  *'"attachments":'*|*'"outputschema":'*) ;;
  *t3_thread_send*'"message":"stop"'*|*'"message":"stop"'*t3_thread_send*|*'"sendmessage"'*'"message":"stop"'*) allow ;;
  *t3_queue*'"action":"edit"'*|*'"action":"edit"'*t3_queue*|*t3_queue*'\"action\":\"edit\"'*) ;;
  *t3_queue*'"action":"'*|*'"action":"'*t3_queue*) allow ;;
  *t3_thread_send*|*t3_queue*) ;;
  *t3_thread_configure*modelselection*|*modelselection*t3_thread_configure*) ;;
  *spawn_agent*|*invoke_subagent*|*agents_spawn*|*agents.spawn*|*'"spawn"'*|*send_message*|*send_input*|*followup_task*) ;;
  *'"agent"'*|*'"task"'*|*'"workflow"'*|*'"sendmessage"'*|*'"remotetrigger"'*) ;;
  *) allow ;;
esac

why='Start refused: the quota tool is missing, too old, or failed. Ask the owner to install it: make -C tools/t3-quota-mcp install, in the agentrol folder.'
case $tool in
  antigravity|vibe) printf '{"decision":"deny","reason":"%s"}\n' "$why" ;;
  cursor) printf '{"permission":"deny","user_message":"%s","agent_message":"%s"}\n' "$why" "$why" ;;
  *) printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"%s"}}\n' "$why" ;;
esac
