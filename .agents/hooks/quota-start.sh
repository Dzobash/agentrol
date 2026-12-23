#!/bin/sh
# Runs before an agent's tool call and refuses a start on a subscription that is too low.
# The decision and the limits are in the quota tool (tools/t3-quota-mcp in agentrol, ADR 0009).
# Usage, from the settings of an agent tool: quota-start.sh <claude|codex|antigravity|vibe|cursor|grok|muse>
#
# If the quota tool is missing, fails, or hangs, every start is refused. Other tool calls still work.

tool=$1
input=$(cat)

# Grok also runs the entries of Claude and Cursor. Its own entry does the check, so that it runs only once.
if [ -n "${GROK_HOOK_EVENT:-}" ] && [ "$tool" != grok ]; then
  printf '{}\n'
  exit 0
fi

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

# Without the quota tool, look at the call as plain text. Quotes inside a text are escaped in
# JSON, so a pattern with a plain quote finds only real fields and never the text of a task.
flat=$(printf '%s' "$input" | tr -d ' \t\r\n' | tr '[:upper:]' '[:lower:]')
case $flat in
  # Some agent tools send the arguments as one text, so take away one level of escaping.
  *'"tool_input":"{'*|*'"arguments":"{'*|*'"args":"{'*|*'"toolinput":"{'*) flat=$(printf '%s' "$flat" | sed 's/\\\(.\)/\1/g') ;;
esac
case $flat in # The order of the lines matters.
  # These always start something.
  *delegate_task'"'*|*create_threads'"'*|*t3_thread_launch'"'*|*t3_thread_send_attachments'"'*) ;;
  *schedule_task'"'*|*run_scheduled_task_now'"'*) ;;
  *spawn_agent'"'*|*spawn_subagent'"'*|*spawn_agents_on_csv'"'*|*invoke_subagent'"'*|*run_workflow'"'*|*agents_spawn'"'*|*agents.spawn'"'*) ;;
  *'name":"agent"'*|*'name":"task"'*|*'name":"workflow"'*|*'name":"remotetrigger"'*|*'name":"spawn"'*) ;;
  *'name":"swarm"'*'"action":"add"'*|*'"action":"add"'*'name":"swarm"'*) ;;
  *'name":"swarm"'*'"action":"model"'*|*'"action":"model"'*'name":"swarm"'*) ;;
  # These only start something with a new text, a waiting message, or another model.
  *t3_queue'"'*'"action":"edit"'*|*'"action":"edit"'*t3_queue'"'*) ;;
  *t3_queue'"'*'"action":"promote_to_steer"'*|*'"action":"promote_to_steer"'*t3_queue'"'*) ;;
  *t3_thread_configure'"'*'"modelselection":'*|*'"modelselection":'*t3_thread_configure'"'*) ;;
  # A message passes only if it is the single word STOP, with nothing attached.
  *'"attachments":'*|*'"outputschema":'*) ;;
  *'"message":"stop"'*|*'"message":"stop."'*|*'"message":"stop!"'*|*'"input":"stop"'*) allow ;;
  *t3_thread_send'"'*|*send_message'"'*|*send_subagent_message'"'*|*'name":"sendmessage"'*|*send_input'"'*|*followup_task'"'*) ;;
  *) allow ;;
esac

why='Start refused: the quota tool is missing, too old, or failed. Ask the owner to install it: make -C tools/t3-quota-mcp install, in the agentrol folder.'
case $tool in
  antigravity|vibe|grok) printf '{"decision":"deny","reason":"%s"}\n' "$why" ;;
  cursor) printf '{"permission":"deny","user_message":"%s","agent_message":"%s"}\n' "$why" "$why" ;;
  *) printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"%s"}}\n' "$why" ;;
esac
