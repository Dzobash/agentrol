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

mine=$HOME/go/bin/t3-quota-mcp
other=$(command -v t3-quota-mcp)
[ "$other" = "$mine" ] && other=
for program in "$mine" "$other"; do
  if [ -x "$program" ] && answer=$(printf '%s' "$input" | $limit "$program" --start-check "$tool" 2>/dev/null) && [ -n "$answer" ]; then
    printf '%s\n' "$answer"
    exit 0
  fi
done

allow() {
  [ "$tool" = cursor ] && printf '{"permission":"allow"}\n' || printf '{}\n'
  exit 0
}

# Without the quota tool, look at the call as plain text. Some agent tools send the arguments
# as text inside the text, so the backslashes go too. The order of the lines matters.
flat=$(printf '%s' "$input" | tr -d ' \t\r\n\\' | tr '[:upper:]' '[:lower:]')
case $flat in
  # These always start something.
  *delegate_task*|*create_threads*|*t3_thread_launch*|*t3_thread_send_attachments*|*schedule_task*|*run_scheduled_task_now*) ;;
  *spawn_agent*|*invoke_subagent*|*run_workflow*|*agents_spawn*|*agents.spawn*|*'"spawn"'*) ;;
  *'"agent"'*|*'"task"'*|*'"workflow"'*|*'"remotetrigger"'*) ;;
  *'"swarm"'*'"action":"kill"'*|*'"swarm"'*'"action":"status"'*|*'"swarm"'*'"action":"models"'*) allow ;;
  *'"swarm"'*) ;;
  # A message passes only if it is the single word STOP: one message field, and nothing attached.
  *'"attachments":'*|*'"outputschema":'*) ;;
  *'"message":"'*'"message":"'*|*'"input":"'*'"input":"'*|*'"message":"'*'"input":"'*|*'"input":"'*'"message":"'*) ;;
  *'"message":"stop"'*|*'"message":"stop."'*|*'"message":"stop!"'*|*'"input":"stop"'*) allow ;;
  *t3_thread_send*|*send_message*|*sendmessage*|*send_input*|*followup_task*) ;;
  # These only start something with a new text or another model.
  *t3_queue*'"action":"edit"'*|*'"action":"edit"'*t3_queue*) ;;
  *t3_thread_configure*'"modelselection":'*|*'"modelselection":'*t3_thread_configure*) ;;
  *) allow ;;
esac

why='Start refused: the quota tool is missing, too old, or failed. Ask the owner to install it: make -C tools/t3-quota-mcp install, in the agentrol folder.'
case $tool in
  antigravity|vibe) printf '{"decision":"deny","reason":"%s"}\n' "$why" ;;
  cursor) printf '{"permission":"deny","user_message":"%s","agent_message":"%s"}\n' "$why" "$why" ;;
  *) printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"%s"}}\n' "$why" ;;
esac
