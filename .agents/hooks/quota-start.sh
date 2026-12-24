#!/bin/sh
# Runs before an agent's tool call and refuses a start on a subscription that is too low.
# The decision and the limits are in the quota tool (tools/t3-quota-mcp in agentrol, ADR 0009).
# Usage, from the settings of an agent tool: quota-start.sh <claude|codex|antigravity|vibe|cursor|grok|muse>
#
# If the quota tool is missing, fails, or hangs, every start is refused. Other tool calls still work.

tool=$1
input=$(cat)

# Grok can also run the Claude entry. Claude always writes hook_event_name, and Grok writes hookEventName.
case $tool$input in
  *'"hook_event_name"'*) ;;
  claude*'"hookEventName"'*) tool=grok ;;
esac

# Some agent tools let a call through when its hook takes too long, so give up before that.
limit=
command -v timeout >/dev/null 2>&1 && limit='timeout 25'

mine=$HOME/go/bin/t3-quota-mcp
other=$(command -v t3-quota-mcp)
[ "$other" = "$mine" ] && other=
for program in "$mine" "$other"; do
  if [ -x "$program" ] && answer=$(printf '%s' "$input" | $limit "$program" --start-check "$tool" 2>/dev/null) && [ -n "$answer" ]; then
    case $answer in
      *'(unknown): the quota check does not know this agent tool'*) continue ;; # too old, and its answer has the wrong format
    esac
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
  *'"tool_input":"{'*|*'"arguments":"{'*|*'"args":"{'*) flat=$(printf '%s' "$flat" | sed 's/\\\(.\)/\1/g') ;;
esac
if [ "$tool" = grok ]; then
  # Grok does not document its tools. So a call passes only if no tool name in it looks like a start.
  # Text without its escapes can only add names here, so a task text can never hide one.
  raw=$(printf '%s' "$input" | tr -d ' \t\r\n')
  case $raw in
    *'"toolInput":{'*) # In a wrapper, the inner arguments can be one text that is a plain object.
      printf '%s' "$raw" | grep -qE '"(input|arguments|args)":"\{[^{}]*\}"' && raw=$(printf '%s' "$raw" | sed 's/\\\(.\)/\1/g; s/":"{/":{/g; s/}"/}/g') ;;
    *'"toolInput":"{'*) raw=$(printf '%s' "$raw" | sed 's/\\\(.\)/\1/g') ;; # all arguments are one text
  esac
  plain=$(printf '%s' "$raw" | sed 's/\\\(.\)/\1/g')
  names=$(printf '%s' "$raw" | grep -oE '"toolName":"[^"]*"')
  case $names in # A wrapper names the real tool in its arguments, so there every name counts.
    *use_tool'"'*|*tool_call'"'*) names=$(printf '%s' "$plain" | grep -oE '"(tool|name|tool_?[nN]ame)":"[^"]*"' | grep -vE '(use_tool|tool_call)"$') ;;
  esac
  [ -n "$names" ] || names='"toolName":"unknown_task"'
  names=$(printf '%s\n' "$names" | sed 's/^"[^"]*":"/_/; s/"$/_/; s/\([a-z]\)\([A-Z]\)/\1_\2/g' | tr '[:upper:]' '[:lower:]')

  t3='delegate_task|create_threads|t3_thread_launch|t3_thread_send|t3_thread_send_attachments|schedule_task|run_scheduled_task_now'
  printf '%s' "$plain" | grep -qE '"action":"(edit|promote_to_steer)"' && t3="$t3|t3_queue"
  printf '%s' "$plain" | grep -q '"modelSelection":' && t3="$t3|t3_thread_configure"
  starts=$(
    printf '%s\n' "$names" | grep -E "[^a-z]($t3)_\$"
    # Other names with "__" belong to MCP servers that start nothing.
    printf '%s\n' "$names" | grep -vE '.__.|_(get|list|read|wait|kill|stop|cancel|delete|status|output)_' |
      grep -E 'agent|task|workflow|schedul|spawn|swarm|message|send_input|remote_trigger'
  )
  [ -n "$starts" ] || allow

  # A message passes only if its one text is the single word STOP, with nothing attached.
  if ! printf '%s\n' "$starts" | grep -qvE '(t3_thread_send|message|send_input)_$'; then
    rest=$(printf '%s' "$raw" | sed -E 's/"(message|input|text|prompt)":"[Ss][Tt][Oo][Pp][.!]?"//')
    case $rest in
      *'"message":'*|*'"input":"'*|*'"text":'*|*'"prompt":'*|*'"task":'*|*'"arguments":"'*|*'"args":"'*|*'"attachments":'*|*'"outputSchema":'*) ;;
      "$raw") ;; # no STOP
      *) allow ;;
    esac
  fi
fi
case $tool$flat in # The order of the lines matters.
  grok*) ;; # decided above
  # These always start something.
  *delegate_task'"'*|*create_threads'"'*|*t3_thread_launch'"'*|*t3_thread_send_attachments'"'*) ;;
  *schedule_task'"'*|*run_scheduled_task_now'"'*) ;;
  *spawn_agent'"'*|*spawn_agents_on_csv'"'*|*invoke_subagent'"'*|*run_workflow'"'*|*agents_spawn'"'*|*agents.spawn'"'*) ;;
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
  *t3_thread_send'"'*|*send_message'"'*|*'name":"sendmessage"'*|*send_input'"'*|*followup_task'"'*) ;;
  *) allow ;;
esac

why='Start refused: the quota tool is missing, too old, or failed. Ask the owner to install it: make -C tools/t3-quota-mcp install, in the agentrol folder.'
case $tool in
  antigravity|vibe|grok) printf '{"decision":"deny","reason":"%s"}\n' "$why" ;;
  cursor) printf '{"permission":"deny","user_message":"%s","agent_message":"%s"}\n' "$why" "$why" ;;
  *) printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"%s"}}\n' "$why" ;;
esac
