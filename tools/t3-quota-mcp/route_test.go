package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const leadLine = "JOB: lead; risk=normal"

func routeWorld(t *testing.T, quota map[string]left) *fixture {
	t.Helper()
	f := startWorld(t, quota)
	execSQL(t, filepath.Join(f.t3Home, "userdata", "statev2.sqlite"),
		`CREATE TABLE orchestration_v2_projection_runs (
			thread_id TEXT, requested_at TEXT, completed_at TEXT, provider_instance_id TEXT, provider TEXT, status TEXT, payload_json TEXT)`,
		`UPDATE orchestration_v2_projection_threads SET payload_json =
			json_set(payload_json, '$.modelSelection.model', 'gpt-6.3-astra', '$.modelSelection.options.reasoningEffort', 'medium')
			WHERE thread_id='codex-thread'`).Close()
	return f
}

func runs(t *testing.T, sql ...string) {
	t.Helper()
	execSQL(t, filepath.Join(os.Getenv("T3_HOME"), "userdata", "statev2.sqlite"), sql...).Close()
}

const doneRun = `INSERT INTO orchestration_v2_projection_runs VALUES ('codex-thread',unixepoch()-60,NULL,'','codex','completed',NULL)`

func launch(line, provider, model, key, effort string) m {
	return call("delegate_task", m{"task": line, "target": m{
		"providerInstanceId": provider, "model": model, "options": m{key: effort},
	}})
}

func leadJob(line string) m {
	return launch(line, "codex", "gpt-6.3-astra", "reasoningEffort", "medium")
}

func solJob(line string) m {
	return launch(line, "codex", "gpt-6.2-sol", "reasoningEffort", "high")
}

func routeProcess(tool string, input any) *exec.Cmd {
	raw, _ := json.Marshal(input)
	cmd := exec.Command(testBinary, "--start-check", tool, "--route", "--no-live-probe")
	cmd.Stdin = bytes.NewReader(raw)
	return cmd
}

func checkRoute(t *testing.T, tool string, input any, deny bool, wants ...string) {
	t.Helper()
	answer, err := routeProcess(tool, input).Output()
	if err != nil || !json.Valid(answer) || bytes.Contains(answer, []byte(`"deny"`)) != deny {
		t.Fatalf("want deny=%v, got %s (%v)", deny, answer, err)
	}
	for _, want := range wants {
		if !bytes.Contains(answer, []byte(want)) {
			t.Errorf("missing %q in %s", want, answer)
		}
	}
}

// ADR 0011, ADR 0016. Each case replays a start that prose alone failed to prevent.
func TestRouteOwnLeadAndCriticalHosted(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {60, 44, 0}, "claude": {60, 40, 0}})
	checkRoute(t, "codex", leadJob(leadLine), true, "claudeAgent", "claude-sonnet-5-6", "effort", "high")
	checkRoute(t, "codex", launch("JOB: hard-lead; risk=critical", "antigravity", "claude-opus-5-5", "thought_level", "high"), true, "claude-opus-5-6", "medium")
	routeWorld(t, map[string]left{"codex": {60, 64, 0}, "claude": {60, 40, 0}})
	checkRoute(t, "codex", leadJob(leadLine), false)
}

// ADR 0013. Cursor runs its own entry and Claude's for the same tool call.
func TestRouteCursorRunsTwoEntries(t *testing.T) {
	cursor := func(input m, id string) m {
		out := m{"hook_event_name": "preToolUse", "cursor_version": "9.9.9", "conversation_id": "x", "tool_use_id": id}
		for k, v := range input {
			out[k] = v
		}
		return out
	}
	booked := func(want int) {
		t.Helper()
		if a, err := loadActivity(time.Now(), "vibe", "", ""); err != nil || a.started["codex"] != want || a.running["codex"] != want {
			t.Fatalf("want %d bookings, got %d (%v)", want, a.started["codex"], err)
		}
	}
	routeWorld(t, map[string]left{"codex": plenty})
	first, second, third := cursor(leadJob(leadLine), "1"), cursor(leadJob(leadLine), "2"), cursor(leadJob(leadLine), "3")
	// The entries may see another name for the tool, and the arguments as one text.
	other, args := cursor(leadJob(leadLine), "1"), first["tool_input"]
	text, _ := json.Marshal(args)
	other["tool_name"], other["tool_input"] = "MCP:delegate_task", string(text)
	checkRoute(t, "cursor", other, false)
	checkRoute(t, "claude", first, false)
	booked(1)
	checkRoute(t, "claude", second, false) // the other order, and the same text as a new call
	checkRoute(t, "cursor", second, false)
	booked(2)
	checkRoute(t, "cursor", third, true, "full")
	checkRoute(t, "claude", third, true, "full", "hookSpecificOutput")
	booked(2)

	// Both at the same time.
	routeWorld(t, map[string]left{"codex": plenty})
	done := make(chan bool)
	for _, tool := range []string{"cursor", "claude"} {
		go func() {
			answer, err := routeProcess(tool, first).Output()
			done <- err == nil && json.Valid(answer) && !bytes.Contains(answer, []byte("deny"))
		}()
	}
	if a, b := <-done, <-done; !a || !b {
		t.Fatal("a parallel entry refused the start")
	}
	booked(1)

	// The same ID with other work, or no ID, gets its own decision.
	checkRoute(t, "claude", cursor(leadJob(leadLine+"\nother"), "1"), false)
	booked(2)
	checkRoute(t, "claude", cursor(leadJob(leadLine), ""), true, "full")

	// The same call ID in another conversation is another call. Without a conversation, each entry decides alone.
	routeWorld(t, map[string]left{"codex": plenty})
	other = cursor(leadJob(leadLine), "1")
	other["conversation_id"] = "y"
	checkRoute(t, "cursor", first, false)
	checkRoute(t, "cursor", other, false)
	booked(2)
	routeWorld(t, map[string]left{"codex": plenty})
	delete(other, "conversation_id")
	checkRoute(t, "cursor", other, false)
	checkRoute(t, "claude", other, false)
	booked(2)

	// A project with only one of the two files: each entry decides alone, and as Cursor.
	for _, tool := range []string{"cursor", "claude"} {
		routeWorld(t, map[string]left{"codex": plenty})
		checkRoute(t, tool, cursor(leadJob("no job line"), "1"), true, "JOB:")
		checkRoute(t, tool, first, false)
		booked(1)
	}
	routeWorld(t, map[string]left{"claude": plenty})
	page := m{"tool_name": "Agent", "tool_input": m{"subagent_type": "web-fetch"}}
	checkRoute(t, "claude", cursor(page, "1"), true, "hookSpecificOutput", "delegate_task")
	page["tool_input"].(m)["cursor_version"] = "9.9.9" // Only the agent tool can write the field at the top.
	checkRoute(t, "claude", page, false)
}

// ADR 0009: a follow-up on a low plan passes only if no other plan is free, and the owner sees that.
func TestRouteLowQuotaExceptionIsShown(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {10, 60, 0}})
	runs(t, doneRun)
	args := send("codex-thread", "FOLLOW-UP: secret-task")["tool_input"]
	const notice = "codex is too low, and no other plan is free"
	for tool, input := range map[string]m{
		"claude":      {"tool_name": "mcp__t3-code__t3_thread_send", "tool_input": args},
		"codex":       {"tool_name": "mcp__t3_code__t3_thread_send", "tool_input": args},
		"vibe":        {"tool_name": "mcp_t3_code.t3_thread_send", "tool_input": args},
		"cursor":      {"tool_name": "MCP:t3_thread_send", "tool_input": args, "tool_use_id": "1", "conversation_id": "x"},
		"antigravity": {"toolCall": m{"name": "mcp_t3-code_t3_thread_send", "args": args}},
	} {
		checkRoute(t, tool, input, false, notice)
	}
	grok := m{"toolName": "t3-code__t3_thread_send", "toolInput": args}
	if out, err := routeProcess("grok", grok).Output(); err != nil || strings.TrimSpace(string(out)) != "{}" {
		t.Errorf("Grok approval must be {}, got %s (%v)", out, err)
	}
	log, err := os.ReadFile(routeLog())
	if err != nil || bytes.Count(log, []byte(`"reason":"Low-quota exception`)) != 6 || bytes.Contains(log, []byte("secret-task")) {
		t.Errorf("log: %s (%v)", log, err)
	}
	routeWorld(t, world(plenty))
	runs(t, doneRun)
	if out, err := routeProcess("claude", send("codex-thread", "FOLLOW-UP: fix")).Output(); err != nil || strings.TrimSpace(string(out)) != "{}" {
		t.Errorf("notice without an exception: %s (%v)", out, err)
	}
}

// The real script with a real program, for the input of all six agent tools.
func TestRouteThroughTheHookScript(t *testing.T) {
	script, err := filepath.Abs("../../.agents/hooks/quota-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[string]func(args any) m{
		"claude": func(a any) m {
			return m{"hook_event_name": "PreToolUse", "tool_name": "mcp__t3-code__delegate_task", "tool_input": a}
		},
		"codex": func(a any) m {
			return m{"hook_event_name": "PreToolUse", "tool_name": "mcp__t3_code__delegate_task", "tool_input": a}
		},
		"antigravity": func(a any) m {
			return m{"toolCall": m{"name": "call_mcp_tool", "args": m{"ToolName": "delegate_task", "Arguments": a}}}
		},
		"vibe": func(a any) m {
			return m{"hook_event_name": "pre_tool", "tool_name": "mcp_t3_code.tool_call", "tool_input": m{"name": "delegate_task", "arguments": a}}
		},
		"cursor": func(a any) m {
			return m{"hook_event_name": "preToolUse", "cursor_version": "9.9.9", "tool_name": "MCP:delegate_task", "tool_input": a}
		},
		"grok": func(a any) m {
			return m{"hookEventName": "PreToolUse", "toolName": "t3-code__delegate_task", "toolInput": a}
		},
	}
	check := func(tool string, input m, deny bool, format string) {
		t.Helper()
		raw, _ := json.Marshal(input)
		cmd := exec.Command("sh", script, tool)
		cmd.Stdin = bytes.NewReader(raw)
		answer, err := cmd.Output()
		if err != nil || !json.Valid(answer) || bytes.Contains(answer, []byte(`"deny"`)) != deny || deny && !bytes.Contains(answer, []byte(format)) {
			t.Errorf("%s: want deny=%v, got %s (%v)", tool, deny, answer, err)
		}
	}
	for tool, input := range inputs {
		f := routeWorld(t, map[string]left{"codex": plenty, "claude": plenty})
		bin := filepath.Join(f.home, "go", "bin")
		if err := errors.Join(os.MkdirAll(bin, 0o755), os.Symlink(testBinary, filepath.Join(bin, "t3-quota-mcp"))); err != nil {
			t.Fatal(err)
		}
		format := map[string]string{"claude": "hookSpecificOutput", "codex": "hookSpecificOutput", "cursor": `"permission"`}[tool]
		if format == "" {
			format = `"decision"`
		}
		check(tool, input(leadJob("no job line")["tool_input"]), true, format)
		check(tool, input(launch(leadLine, "codex", "gpt-6.2-sol", "reasoningEffort", "max")["tool_input"]), true, format)
		check(tool, input(leadJob(leadLine)["tool_input"]), false, format)
		if tool == "grok" { // Grok reads the entries of Claude and Cursor too, and must get its own format.
			for _, entry := range []string{"claude", "cursor"} {
				check(entry, input(leadJob("no job line")["tool_input"]), true, format)
			}
		}
		if tool == "cursor" {
			check("claude", input(leadJob("no job line")["tool_input"]), true, "hookSpecificOutput")
		}
	}
}

// The old answer counts for a short time only. A tool that repeats its IDs must not open a door.
func TestRouteAnswerExpires(t *testing.T) {
	now := time.Now()
	a := activity{events: []routeEvent{{Time: now.Add(-repeatLife), Call: "x", Answer: &startDecision{Allow: true}}, {Time: now}}}
	if a.answered("x", now) != nil || a.answered("", now) != nil || a.answered("x", now.Add(-time.Second)) == nil {
		t.Error("wrong lifetime")
	}
}

func TestRouteBatchAndReviewRounds(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	thread := m{"target": leadJob(leadLine)["tool_input"].(m)["target"], "prompt": leadLine}
	checkRoute(t, "claude", call("create_threads", m{"threads": []m{thread, thread, thread}}), true, "full")
	// The denied batch left no reservations.
	batch := call("create_threads", m{"threads": []m{thread, thread}})
	if out, err := routeProcess("claude", batch).Output(); err != nil || !json.Valid(out) || bytes.Contains(out, []byte("deny")) || bytes.Count(out, []byte("Usage -> Limits")) != 1 {
		t.Error("expected one refresh notice for the approved batch")
	}
	checkRoute(t, "claude", leadJob(leadLine), true, "full")

	routeWorld(t, world(plenty))
	const review = "JOB: review; risk=normal; authors=Anthropic"
	checkRoute(t, "claude", solJob(review), false)
	checkRoute(t, "claude", solJob(review), true, "gemini-helium")
	checkRoute(t, "claude", launch(review, "claudeAgent", "claude-sonnet-5-6", "effort", "high"), true, "gemini-helium")
	checkRoute(t, "claude", launch(review, "antigravity", "gemini-helium", "thought_level", "xhigh"), false)
}

func TestRouteSmallPoolAndBlocked(t *testing.T) {
	routeWorld(t, map[string]left{hosted: plenty})
	seat := launch("JOB: council-core; risk=normal; authors=OpenAI; seat=opus", "antigravity", "claude-opus-5-5", "thought_level", "high")
	checkRoute(t, "codex", seat, false)
	checkRoute(t, "codex", seat, true, "full")
	routeWorld(t, map[string]left{"codex": {10, 70, 0}, "claude": {70, 5, 0}})
	checkRoute(t, "claude", leadJob(leadLine), true, "codex", time.Now().Add(3*time.Hour).UTC().Format("2006-01-02T15"))
}

func TestRouteMessagesAndMissingData(t *testing.T) {
	for _, quota := range []map[string]left{nil, {"codex": {80, 80, 61}}, {"codex": {80, 80, -10}}} {
		routeWorld(t, quota)
		runs(t, doneRun)
		checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: finished"), false)
		checkRoute(t, "claude", send("codex-thread", leadLine), true)
		checkRoute(t, "claude", leadJob(leadLine), true)
	}
	routeWorld(t, map[string]left{"codex": {80, 80, 61}, "claude": plenty})
	checkRoute(t, "codex", leadJob(leadLine), true, "claudeAgent")
	checkRoute(t, "claude", send("codex-thread", "new work"), true, "FOLLOW-UP")
	routeWorld(t, world(left{10, 60, 0}))
	runs(t, doneRun)
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: fix"), true)
	checkRoute(t, "claude", send("unknown", "STOP"), false)
}

func TestRouteFormats(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	for _, line := range []string{"", "JOB: lead", "JOB: bad; risk=low", "JOB: lead; risk=wrong",
		"JOB: review; risk=high", "JOB: review; risk=normal; authors=unknown",
		"JOB: lead; risk=normal; risk=low", "JOB: lead; risk=normal; scope=public", "text\n" + leadLine} {
		checkRoute(t, "claude", solJob(line), true, "JOB:", "hard-lead", "authors=", "example")
	}
	for _, tool := range []string{"claude", "codex", "vibe", "muse", "cursor", "grok", "antigravity"} {
		args := launch(leadLine, "codex", "gpt-6.3-astra", "reasoningEffort", "high")["tool_input"]
		input := call("tool_call", m{"name": "delegate_task", "arguments": args})
		switch tool {
		case "grok":
			input = m{"toolName": "use_tool", "toolInput": m{"tool": "delegate_task", "input": args}}
		case "antigravity":
			input = m{"modelName": "Gemini", "toolCall": m{"name": "call_mcp_tool", "args": m{"ToolName": "delegate_task", "Arguments": args}}}
		}
		checkRoute(t, tool, input, true, "gpt-6.3-astra", "reasoningEffort", "medium")
	}
	checkRoute(t, "codex", m{"tool_name": "collaborationspawn_agent", "tool_input": m{"message": leadLine}}, true)
	checkRoute(t, "claude", m{"tool_name": "Agent", "tool_input": m{"prompt": "plain"}}, true, "delegate_task", "JOB:")
}

func TestRouteParallelAndDeadline(t *testing.T) {
	f := routeWorld(t, map[string]left{"codex": plenty})
	results := make(chan bool, 6)
	for range cap(results) {
		go func() {
			answer, err := routeProcess("claude", leadJob(leadLine)).Output()
			results <- err == nil && json.Valid(answer) && !bytes.Contains(answer, []byte("deny"))
		}()
	}
	n := 0
	for range cap(results) {
		if <-results {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("allowed %d concurrent starts", n)
	}
	execSQL(t, filepath.Join(f.t3Home, "userdata", "statev2.sqlite"),
		`ALTER TABLE orchestration_v2_projection_runs RENAME COLUMN requested_at TO unknown`).Close()
	checkRoute(t, "claude", leadJob(leadLine), true, "database")
	checkRoute(t, "claude", send("codex-thread", "STOP"), false)
	routeWorld(t, map[string]left{"codex": plenty, "claude": plenty, gemini: plenty})
	start := time.Now()
	checkRoute(t, "vibe", leadJob(leadLine), false)
	t.Log("three plans including process launch:", time.Since(start))
	if time.Since(start) > 5*time.Second {
		t.Fatal("too close to the hook deadline")
	}
}

func TestRouteExistingAndExplicitTarget(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	checkRoute(t, "claude", send("codex-thread", leadLine), false)
	checkRoute(t, "claude", call("t3_thread_launch", m{"modelSelection": m{"instanceId": "codex",
		"model": "gpt-6.3-astra", "options": m{"reasoningEffort": "medium"}}, "message": leadLine}), false)
	checkRoute(t, "claude", leadJob(leadLine), true, "full")
	routeWorld(t, map[string]left{"codex": plenty})
	for _, args := range []m{
		{"role": "review", "task": leadLine},
		{"task": leadLine, "target": m{"providerInstanceId": "codex", "model": "gpt-6.3-astra"}},
		{"task": leadLine, "target": m{"providerInstanceId": "codex", "model": "gpt-6.3-astra",
			"options": m{"reasoningEffort": "medium", "effort": "low"}}},
		{"task": leadLine, "target": m{"environmentId": "remote"}},
	} {
		checkRoute(t, "claude", call("delegate_task", args), true)
	}
	routeWorld(t, map[string]left{"codex": plenty, "claude": {5, 50, 0}, gemini: {5, 50, 0}})
	const review = "JOB: review; risk=normal; authors=OpenAI"
	for _, fresh := range []bool{false, true} {
		checkRoute(t, "claude", call("t3_thread_send", m{"threadId": "codex-thread", "message": review, "freshContext": fresh}), true, "new thread")
	}
	checkRoute(t, "claude", solJob(review), false, "review and PR")
	checkRoute(t, "claude", solJob("JOB: review; risk=high; authors=Google"), true, "gpt-6.3-astra")
}

func TestRouteLifecycle(t *testing.T) {
	f := routeWorld(t, map[string]left{"codex": plenty, "claude": {80, 80, 61}})
	const review = "JOB: review; risk=normal; authors=Google; base=abcdef1; head=abcdef2"
	fakeCLI(t, f, "git", `[ "$3" != merge-base ]`)
	in := `{"id":1,"method":"tools/call","params":{"name":"choose_route","arguments":{"caller":"claude","job":"` + review + `"}}}`
	var out bytes.Buffer
	if err := serveMCPStdioWithProbe(strings.NewReader(in), &out, false); err != nil || !strings.Contains(out.String(), "gpt-6.2-sol") || !strings.Contains(out.String(), "stated authors") || !strings.Contains(out.String(), policyID) {
		t.Fatalf("preview failed: %v %s", err, out.String())
	}
	checkRoute(t, "claude", solJob(review), true, "ancestor")
	out.Reset()
	if err := serveMCPStdioWithProbe(strings.NewReader(`{"id":2,"method":"tools/call","params":{"name":"check_dispatch_eligibility"}}`), &out, false); err != nil || strings.Contains(out.String(), "route_health") || strings.Contains(out.String(), policyID) {
		t.Fatal("unrelated MCP request ran health")
	}
	fakeCLI(t, f, "git", "exit 1")
	checkRoute(t, "claude", call("t3_thread_launch", m{"message": review, "modelSelection": m{"instanceId": "claudeAgent"}}), true, "instanceId=codex")
	checkRoute(t, "claude", solJob(review+"\nhidden-text"), false)
	runs(t, doneRun, `INSERT INTO orchestration_v2_projection_runs VALUES ('claude-thread',unixepoch(),NULL,'claudeAgent','','running',NULL)`,
		`UPDATE orchestration_v2_projection_threads SET payload_json='{"modelSelection":{"instanceId":"codex","model":"gpt-6.2-sol","options":{"reasoningEffort":"high"}}}' WHERE thread_id='codex-thread'`)
	checkRoute(t, "codex", send("claude-thread", "finished"), false)
	checkRoute(t, "claude", send("codex-thread", review), false)
	checkRoute(t, "claude", send("codex-thread", "STOP"), false)
	data, err := os.ReadFile(routeLog())
	if err != nil || bytes.Count(data, []byte("\n")) != 5 || bytes.Contains(data, []byte("hidden-text")) {
		t.Fatal("preview booked, log missing or leaked text")
	}
}

func TestRouteRefresh(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {80, 80, 61}, "claude": {80, 80, 61}})
	checkRoute(t, "claude", solJob(leadLine), true, `\"`+refreshText+`\"`, "Usage -> Limits", "providerInstanceId=codex", "model=gpt-6.1-terra", "options.reasoningEffort=medium")
	refresh := launch(refreshText, "codex", "gpt-6.1-terra", "reasoningEffort", "medium")
	checkRoute(t, "claude", launch(refreshText, "claudeAgent", "claude-haiku-5-5", "effort", "medium"), true, "Usage -> Limits")
	checkRoute(t, "claude", solJob(refreshText), true)
	refresh["tool_input"].(m)["task"] = refreshText + "\n"
	checkRoute(t, "claude", refresh, false)
	checkRoute(t, "claude", refresh, true, "10 minutes")
	runs(t, `INSERT INTO orchestration_v2_projection_runs (thread_id,requested_at,provider,status) VALUES
		('first',unixepoch(),'codex','running'),('second',unixepoch(),'codex','running')`)
	checkRoute(t, "claude", refresh, true, "full")
}

func TestRouteQueueTarget(t *testing.T) {
	routeWorld(t, world(plenty))
	runs(t, `INSERT INTO orchestration_v2_projection_runs VALUES ('codex-thread',unixepoch()-60,NULL,'','codex','running',NULL)`)
	for _, text := range []string{"new task", "FOLLOW-UP: fix", leadLine, "STOP"} {
		for _, args := range []m{{"action": "edit", "text": text}, {"action": "edit", "text": text, "threadId": "codex-thread"}} {
			checkRoute(t, "claude", call("t3_queue", args), true, "Cancel it and send a new one")
		}
	}
	// The others bring no new text, need no JOB line, and book nothing.
	for _, action := range []string{"list", "read", "cancel", "reorder", "promote_to_steer"} {
		checkRoute(t, "claude", call("t3_queue", m{"action": action, "threadId": "codex-thread"}), false)
	}
	if a, err := loadActivity(time.Now(), "claude", "", ""); err != nil || a.running["codex"] != 1 || a.started["codex"] != 1 {
		t.Errorf("the queue booked a slot: %v %v (%v)", a.running, a.started, err)
	}
}

func TestRouteToolRules(t *testing.T) {
	routeWorld(t, world(plenty))
	runs(t, doneRun, `UPDATE orchestration_v2_projection_threads SET payload_json=NULL WHERE thread_id='codex-thread'`)
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: report"), false)
	if a, err := loadActivity(time.Now(), "claude", "", ""); err != nil || a.running["codex"] != 0 {
		t.Error("FOLLOW-UP booked a slot")
	}
	checkRoute(t, "claude", call("t3_queue", m{"action": "promote_to_steer", "threadId": "codex-thread"}), false)
	runs(t, `UPDATE orchestration_v2_projection_runs SET provider='claude'`,
		`UPDATE orchestration_v2_projection_threads SET payload_json='{"modelSelection":{"instanceId":"codex","model":"gpt-6.3-astra","options":[{"id":"reasoningEffort","value":"medium"}]}}' WHERE thread_id='codex-thread'`)
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: switched"), true)
	checkRoute(t, "claude", send("codex-thread", leadLine), false)
	checkRoute(t, "claude", call("t3_thread_configure", m{"threadId": "claude-thread", "modelSelection": m{"instanceId": "codex", "model": "gpt-6.3-astra", "options": m{"reasoningEffort": "medium"}}}), true, "new job", "JOB line")
	checkRoute(t, "claude", call("t3_thread_configure", m{"threadId": "codex-thread"}), false)
	checkRoute(t, "claude", call("t3_thread_launch", m{"reviewPullRequest": "example"}), true, "message", "JOB")
	for _, tool := range []string{"schedule_task", "run_scheduled_task_now"} {
		checkRoute(t, "claude", call(tool, m{}), true, "Ask the owner")
	}
	checkRoute(t, "codex", m{"tool_name": "send_input", "tool_input": m{"message": leadLine}}, false)
	page := m{"tool_name": "Agent", "tool_input": m{"subagent_type": "web-fetch"}}
	checkRoute(t, "claude", page, false)
	routeWorld(t, map[string]left{"claude": {10, 70, 0}})
	checkRoute(t, "claude", page, true, "Too little quota")
	// Unknown Antigravity pool treats both pools as own plan: 4 points is above band 3 but not above ownLead 5, so codex wins.
	routeWorld(t, map[string]left{"codex": {60, 43, 0}, gemini: {60, 47, 0}})
	checkRoute(t, "antigravity", leadJob(leadLine), false)
}

func TestRouteDamagedFiles(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	path, err := cacheFilePath()
	if err != nil || os.WriteFile(path, []byte("{"), 0o600) != nil {
		t.Fatal("cache setup")
	}
	checkRoute(t, "antigravity", leadJob(leadLine), true, "quota data")
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatal(err)
	}
	lines := "bad\n" + strings.Repeat("x", 70000) + "\n" + `{"time":"2099-01-01T00:00:00Z"}` + "\n"
	if os.WriteFile(routeLog(), []byte(lines), 0o600) != nil {
		t.Fatal("log setup")
	}
	checkRoute(t, "antigravity", leadJob(leadLine), false)
	out, err := exec.Command(testBinary, "doctor").Output()
	if err != nil || !bytes.Contains(out, []byte("Skipped log entries 3")) || run([]string{"--route"}) != 2 {
		t.Fatal("doctor or CLI flag")
	}
}

func TestRouteLegacyText(t *testing.T) {
	// Agent-facing instructions at 42482609, before route mode.
	const oldRefresh = "Any other target in can_start_unknown_quota, or with data_age_seconds above 3600 or null " +
		"(shown with detail), first needs one tiny task that refreshes its data: send a new agent exactly " +
		"\"QUOTA-REFRESH: Reply with OK only. Do nothing else.\" and check again. "
	const oldPace = "weekly_pace is weekly % left minus % of the week left, best first: positive means quota " +
		"would go unused, negative means it runs out before the reset. It never blocks a target."
	const oldDispatch = "Gate for NEW tasks only: never stop or interrupt a running task because of quota. " +
		"Start new tasks only on targets in can_start, or on Mistral Vibe, which never reports quota. " +
		oldRefresh + "Your routing order decides between them. Prefer more headroom (can_start is sorted best first) " +
		"only between otherwise equal options. Do not start tasks on blocked targets before eligible_again_at. " +
		oldPace
	const oldInstructions = "Quota gate for every agent that starts work. Right before each start, " +
		"call check_dispatch_eligibility with detail: true. A NEW task for an existing thread is a start too. " +
		"Only start new tasks on targets listed in can_start, or on Mistral Vibe, which never reports quota. " + oldRefresh +
		"The gate only filters: your project's own routing order still decides among eligible targets. " +
		"Prefer more headroom (can_start is sorted best first) only between otherwise equal options. " +
		"Never start a task on a blocked target " +
		"before its eligible_again_at. Never stop or interrupt a task that is already running because of quota: " +
		"a task started above the threshold is allowed to finish. Antigravity is gated per pool: " +
		"antigravity:gemini (Gemini models) and antigravity:claude-gpt (Claude and GPT models). " + oldPace
	if dispatchRule != oldDispatch {
		t.Error("legacy dispatch text changed")
	}
	// Projects with the JOB line must not also do the old steps by hand (ADR 0013).
	const jobRule = "If your project's rules ask for a JOB line, follow them and use choose_route instead of the rest of this text. "
	if strings.Replace(mcpInstructions, jobRule, "", 1) != oldInstructions || !strings.Contains(mcpInstructions, jobRule) {
		t.Error("legacy MCP instructions changed")
	}
	for _, response := range []obj{rpcResult(1, obj{}), rpcError(1, -32601, "unknown")} {
		data, _ := json.Marshal(response)
		if bytes.Contains(data, []byte(policyID)) || bytes.Contains(data, []byte(runningBuild)) {
			t.Error("fingerprint outside choose_route")
		}
	}
}

func TestRouteBadRunTimes(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	runs(t, doneRun, `INSERT INTO orchestration_v2_projection_runs (thread_id, requested_at, provider) VALUES
		('first',NULL,'codex'),('second','broken','codex'),('third',unixepoch()+30,'codex')`)
	checkRoute(t, "claude", leadJob(leadLine), false)
	if out, err := exec.Command(testBinary, "doctor").Output(); err != nil || !bytes.Contains(out, []byte("Skipped run rows 3")) {
		t.Error("doctor missed invalid run times")
	}
}

func TestRouteBusyCache(t *testing.T) {
	for _, age := range []int{0, 61} {
		routeWorld(t, map[string]left{"codex": {80, 80, age}})
		if _, err := collectQuotas([]string{"codex"}, false, nil); err != nil {
			t.Fatal(err)
		}
		unlock, err := lockFile(filepath.Join(quotaDir(), "snapshots_v1.lock"))
		if err != nil {
			t.Fatal(err)
		}
		timer := time.AfterFunc(2*time.Second, unlock)
		if age == 0 {
			checkRoute(t, "claude", leadJob(leadLine), false)
		} else {
			checkRoute(t, "claude", leadJob(leadLine), true, "try again")
		}
		if timer.Stop() {
			unlock()
		} else {
			t.Error("waited for the lock instead of checking the cache")
		}
	}
}

func TestRouteStaleIndependent(t *testing.T) {
	old := left{80, 80, 61}
	const review = "JOB: review; risk=critical; authors=OpenAI"
	for _, other := range []left{old, {5, 50, 0}} {
		routeWorld(t, map[string]left{"codex": plenty, "claude": old, gemini: other, hosted: other})
		checkRoute(t, "vibe", launch(review, "codex", "gpt-6.3-astra", "reasoningEffort", "high"), true,
			"claude", "owner", "Usage -> Limits")
	}
}

func TestRouteSkippedPlans(t *testing.T) {
	old := left{80, 80, 61}
	routeWorld(t, map[string]left{"codex": plenty, "claude": old, gemini: old})
	hints := []string{"claude", "Usage -> Limits", gemini, refreshText}
	c := previewRoute(m{"caller": "claude", "job": leadLine})
	for _, hint := range hints {
		if c.Plan != "codex" || strings.Count(c.Reason, hint) != 1 {
			t.Errorf("preview missing or repeating %s: %+v", hint, c)
		}
	}
	checkRoute(t, "claude", leadJob(leadLine), false, hints...)
	checkRoute(t, "claude", launch(leadLine, "codex", "gpt-6.3-astra", "reasoningEffort", "high"), true, hints...)
	routeWorld(t, map[string]left{"codex": plenty, "claude": old, gemini: old})
	checkRoute(t, "cursor", leadJob(leadLine), false, hints...)
	// Grok documents no field for a note on an allowed call, so the note is only in the log (.agents/hooks/README.md).
	routeWorld(t, map[string]left{"codex": plenty, "claude": old, gemini: old})
	grok := m{"toolName": "t3-code__delegate_task", "toolInput": leadJob(leadLine)["tool_input"]}
	if out, err := routeProcess("grok", grok).Output(); err != nil || strings.TrimSpace(string(out)) != "{}" {
		t.Errorf("Grok approval must be {}, got %s (%v)", out, err)
	}
	// The same for the two other notes: the same-maker exception and the guide.
	routeWorld(t, map[string]left{"codex": plenty, "claude": {5, 50, 0}, gemini: {5, 50, 0}})
	for _, line := range []string{"JOB: review; risk=normal; authors=OpenAI", "JOB: security-verify; risk=security; authors=xAI"} {
		grok["toolInput"] = solJob(line)["tool_input"]
		if out, err := routeProcess("grok", grok).Output(); err != nil || strings.TrimSpace(string(out)) != "{}" {
			t.Errorf("Grok approval must be {}, got %s (%v)", out, err)
		}
	}
	if c := previewRoute(m{"caller": "wrong", "job": leadLine}); !strings.Contains(c.Reason, "codex") || !strings.Contains(c.Reason, hosted) {
		t.Errorf("missing valid callers: %s", c.Reason)
	}
}

func TestRouteCancelledQueue(t *testing.T) {
	routeWorld(t, nil)
	runs(t, `INSERT INTO orchestration_v2_projection_runs (thread_id,requested_at,completed_at,provider,status) VALUES
		('codex-thread',unixepoch()-120,NULL,'codex','running'),
		('codex-thread',unixepoch()-90,unixepoch(),'codex','cancelled'),
		('codex-thread',unixepoch()-80,NULL,'codex','interrupted'),
		('codex-thread',unixepoch()-70,unixepoch(),'codex','superseded'),
		('other',unixepoch()-60,NULL,'codex','superseded')`)
	for _, want := range []int{1, 0} {
		if want == 0 {
			runs(t, doneRun)
		}
		a, err := loadActivity(time.Now(), "claude", "codex-thread", "")
		if err != nil || a.running["codex"] != want || (a.working == "codex") != (want == 1) {
			t.Errorf("want %d running, got %d, working %q: %v", want, a.running["codex"], a.working, err)
		}
	}
}

func TestRouteBrokenRuns(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	runs(t, doneRun, `INSERT INTO orchestration_v2_projection_runs (thread_id,requested_at,provider,payload_json) VALUES
		(NULL,unixepoch(),'codex',NULL),('',unixepoch(),'codex',NULL),('broken',unixepoch(),'codex','{')`)
	checkRoute(t, "claude", leadJob(leadLine), false)
	if out, err := exec.Command(testBinary, "doctor").Output(); err != nil || !bytes.Contains(out, []byte("Skipped run rows 3")) {
		t.Error("doctor missed broken run rows")
	}
}

// ADR 0016: routes.log records the effort used when a start names one, and old lines without it still load.
func TestRouteLogRecordsEffortAndLoadsOldLines(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty, "claude": {60, 40, 0}})
	if _, err := cacheFilePath(); err != nil {
		t.Fatal(err)
	}
	// Pre-populate routes.log with an old-format line (no effort field) within the 3-minute reservation window.
	oldTime := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	oldLine := `{"time":"` + oldTime + `","agent_tool":"claude","kind":"lead","risk":"normal","chosen":"codex","used":"codex","model":"gpt-6.2-sol","allowed":true,"reason":"old line","ticket":1,"thread":"codex","build":"old","policy":"old"}` + "\n"
	if err := os.WriteFile(routeLog(), []byte(oldLine), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := loadActivity(time.Now().UTC(), "claude", "", "")
	if err != nil || a.skipped != 0 || len(a.events) != 1 || a.events[0].Effort != "" || a.running["codex"] != 1 || a.started["codex"] != 1 {
		t.Fatalf("old log line failed to load cleanly: %+v (%v)", a, err)
	}
	// Allowed JOB start records model and effort.
	checkRoute(t, "claude", leadJob(leadLine), false)
	// Start without a named effort (web-fetch) omits effort.
	checkRoute(t, "claude", m{"tool_name": "Agent", "tool_input": m{"subagent_type": "web-fetch"}}, false)
	raw, err := os.ReadFile(routeLog())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 log lines, got %d: %s", len(lines), raw)
	}
	if !strings.Contains(lines[1], `"model":"gpt-6.3-astra"`) || !strings.Contains(lines[1], `"effort":"medium"`) {
		t.Errorf("JOB start missing model or effort: %s", lines[1])
	}
	if strings.Contains(lines[2], `"effort"`) {
		t.Errorf("web-fetch should omit effort: %s", lines[2])
	}
	a, err = loadActivity(time.Now().UTC(), "claude", "", "")
	if err != nil || a.skipped != 0 || len(a.events) != 3 || a.events[1].Effort != "medium" || a.events[2].Effort != "" {
		t.Fatalf("reloaded events wrong: skipped=%d events=%+v (%v)", a.skipped, a.events, err)
	}
	// Allowed refresh start records model and effort.
	routeWorld(t, map[string]left{"codex": {80, 80, 61}})
	checkRoute(t, "claude", launch(refreshText, "codex", "gpt-6.1-terra", "reasoningEffort", "medium"), false)
	aRefresh, err := loadActivity(time.Now().UTC(), "claude", "", "")
	if err != nil || aRefresh.skipped != 0 || len(aRefresh.events) != 1 ||
		aRefresh.events[0].Kind != "refresh" || aRefresh.events[0].Model != "gpt-6.1-terra" || aRefresh.events[0].Effort != "medium" {
		t.Fatalf("refresh effort not logged: %+v (%v)", aRefresh.events, err)
	}
}

// ADR 0017: a waiting coordinator takes no slot on its own plan, while a lead or unclear caller still counts.
func TestRouteWaitingCoordinatorSlot(t *testing.T) {
	setup := func(t *testing.T, callerID, payload string, callerRunning bool) {
		t.Helper()
		routeWorld(t, map[string]left{"codex": plenty})
		runs(t,
			`INSERT INTO orchestration_v2_projection_threads VALUES ('`+callerID+`','codex','codex','`+payload+`')`,
			`INSERT INTO orchestration_v2_projection_runs VALUES ('child-1',unixepoch()-30,NULL,'','codex','running',NULL)`,
		)
		if callerRunning {
			runs(t, `INSERT INTO orchestration_v2_projection_runs VALUES ('`+callerID+`',unixepoch()-10,NULL,'','codex','running',NULL)`)
		}
		t.Setenv("T3CODE_THREAD_ID", callerID)
	}

	// Coordinator (owner-started main thread without parent) with 1 running child can start a 2nd, but not a 3rd.
	for _, running := range []bool{false, true} {
		setup(t, "coord-1", `{"createdBy":"user","lineage":{"parentThreadId":null}}`, running)
		checkRoute(t, "codex", leadJob(leadLine), false)
		checkRoute(t, "codex", leadJob(leadLine), true, "full")
	}

	// A lead (child thread) or missing/unclear mark still counts as a slot, so with 1 running child it cannot start a 2nd.
	for name, payload := range map[string]string{
		"agent child":      `{"createdBy":"agent","lineage":{"parentThreadId":"coord-1"}}`,
		"user with parent": `{"createdBy":"user","lineage":{"parentThreadId":"coord-1"}}`,
		"delegated":        `{"createdBy":"user","delegatedFrom":{"threadId":"coord-1"}}`,
		"missing mark":     `{"modelSelection":{"instanceId":"codex"}}`,
		"unclear lineage":  `{"createdBy":"user","lineage":"bad"}`,
		"broken json":      `{`,
	} {
		for _, running := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				setup(t, "lead-1", payload, running)
				checkRoute(t, "codex", leadJob(leadLine), true, "full")
			})
		}
	}

	// choose_route does not know the calling thread: stays on the safe side and notes the difference.
	setup(t, "coord-1", `{"createdBy":"user","lineage":{"parentThreadId":null}}`, true)
	c := previewRoute(m{"caller": "codex", "job": leadLine})
	if c.Plan != "" || !strings.Contains(c.Reason, "full") || !strings.Contains(c.Reason, "waiting coordinator") {
		t.Errorf("preview should stay safe and note waiting coordinator difference: %+v", c)
	}
}

// ADR 0017: starts after the quota reading lower compared pace (never for Mistral or unknown reading times).
func TestRouteRecentStartPenaltyEndToEnd(t *testing.T) {
	// Both readings are 10 minutes old with equal pace (+37.1). Two starts on codex 5 minutes ago (-4)
	// push codex outside band 3, so claude wins even though claude had 5 earlier starts before its reading.
	routeWorld(t, map[string]left{"codex": {80, 80, 10}, "claude": {80, 80, 10}})
	runs(t,
		`INSERT INTO orchestration_v2_projection_runs VALUES
			('cx-1',unixepoch()-300,unixepoch()-200,'','codex','completed',NULL),
			('cx-2',unixepoch()-240,unixepoch()-180,'','codex','completed',NULL),
			('cl-1',unixepoch()-1200,unixepoch()-1100,'claudeAgent','','completed',NULL),
			('cl-2',unixepoch()-1150,unixepoch()-1050,'claudeAgent','','completed',NULL),
			('cl-3',unixepoch()-1100,unixepoch()-1000,'claudeAgent','','completed',NULL)`,
	)
	checkRoute(t, "vibe", launch(leadLine, "claudeAgent", "claude-sonnet-5-6", "effort", "high"), false)

	// Mistral's hand-entered reading is days old and must not get the recent-start penalty.
	// Gemini has pace ~+5.1 (0 threads); Mistral has pace ~+10 (3 threads since reading).
	// Without a penalty Mistral wins (+10 vs +5.1, gap > 3); a -6 penalty would drop Mistral to +4 and lose.
	routeWorld(t, map[string]left{gemini: {80, 48, 10}})
	resetDay := time.Now().AddDate(0, 0, 15).Format(time.DateOnly)
	entry, _ := json.Marshal(mistralEntry{Used: 38, Reset: resetDay, Entered: time.Now().UTC().Add(-48 * time.Hour)})
	if _, err := cacheFilePath(); err != nil || os.WriteFile(mistralFile(), entry, 0o600) != nil {
		t.Fatal("mistral fixture")
	}
	runs(t, `INSERT INTO orchestration_v2_projection_runs VALUES
		('mv-1',unixepoch()-300,unixepoch()-200,'acpRegistry_mistral_vibe','','completed',NULL),
		('mv-2',unixepoch()-250,unixepoch()-190,'acpRegistry_mistral_vibe','','completed',NULL),
		('mv-3',unixepoch()-200,unixepoch()-180,'acpRegistry_mistral_vibe','','completed',NULL)`)
	c := previewRoute(m{"caller": "claude", "job": "JOB: build; risk=normal"})
	if c.Plan != "mistral-vibe" {
		t.Errorf("Mistral should not be penalized for starts since hand-entered reading: %+v", c)
	}
}

// ADR 0017: lead=<maker> requires a new thread when offered and is blocked when git evidence raises risk to high/critical.
func TestRouteLeadMakerHook(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {5, 50, 0}, gemini: {5, 50, 0}, "claude": plenty})
	const review = "JOB: review; risk=normal; authors=Mistral; lead=Anthropic"
	// Must refuse sending to an existing thread (even with freshContext), and allow a new thread.
	for _, fresh := range []bool{false, true} {
		checkRoute(t, "vibe", call("t3_thread_send", m{"threadId": "claude-thread", "message": review, "freshContext": fresh}), true, "new thread")
	}
	checkRoute(t, "vibe", launch(review, "claudeAgent", "claude-sonnet-5-6", "effort", "high"), false, "Lead's maker review")

	// When git evidence raises risk to high (AGENTS.md), lead's maker is refused even though other makers are low.
	f := routeWorld(t, map[string]left{"codex": {5, 50, 0}, gemini: {5, 50, 0}, "claude": plenty})
	fakeCLI(t, f, "git", `case "$3" in log) ;; diff) printf 'AGENTS.md\0' ;; esac`)
	const withRange = "JOB: review; risk=normal; authors=Mistral; lead=Anthropic; base=abcdef1; head=abcdef2"
	checkRoute(t, "vibe", launch(withRange, "claudeAgent", "claude-opus-5-6", "effort", "high"), true, "No eligible route")
}
