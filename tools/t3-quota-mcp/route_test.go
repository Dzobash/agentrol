package main

import (
	"bytes"
	"encoding/json"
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
			json_set(payload_json, '$.modelSelection.options.reasoningEffort', 'high')`).Close()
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

// ADR 0011. Each case replays a start that prose alone failed to prevent.
func TestRouteOwnLeadAndCriticalHosted(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {60, 44, 0}, "claude": {60, 40, 0}})
	checkRoute(t, "codex", solJob(leadLine), true, "claudeAgent", "claude-sonnet-5-6", "effort", "high")
	checkRoute(t, "codex", launch("JOB: hard-lead; risk=critical", "antigravity", "claude-opus-5-5", "thought_level", "high"), true, "claude-opus-5-6")
	routeWorld(t, map[string]left{"codex": {60, 64, 0}, "claude": {60, 40, 0}})
	checkRoute(t, "codex", solJob(leadLine), false)
}

func TestRouteBatchAndReviewRounds(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	thread := m{"target": solJob(leadLine)["tool_input"].(m)["target"], "prompt": leadLine}
	checkRoute(t, "claude", call("create_threads", m{"threads": []m{thread, thread, thread}}), true, "full")
	// The denied batch left no reservations.
	checkRoute(t, "claude", call("create_threads", m{"threads": []m{thread, thread}}), false)
	checkRoute(t, "claude", solJob(leadLine), true, "full")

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
	checkRoute(t, "claude", solJob(leadLine), true, "codex", time.Now().Add(3*time.Hour).UTC().Format("2006-01-02T15"))
}

func TestRouteMessagesAndMissingData(t *testing.T) {
	for _, quota := range []map[string]left{nil, {"codex": {80, 80, 61}}, {"codex": {80, 80, -10}}} {
		routeWorld(t, quota)
		runs(t, doneRun)
		checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: finished"), false)
		checkRoute(t, "claude", send("codex-thread", leadLine), true)
		checkRoute(t, "claude", solJob(leadLine), true)
	}
	routeWorld(t, map[string]left{"codex": {80, 80, 61}, "claude": plenty})
	checkRoute(t, "codex", solJob(leadLine), true, "claudeAgent")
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
		"JOB: lead; risk=normal; risk=low", "JOB: lead; risk=normal; scope=all", "text\n" + leadLine} {
		checkRoute(t, "claude", solJob(line), true, "JOB:", "hard-lead", "authors=", "example")
	}
	for _, tool := range []string{"claude", "codex", "vibe", "muse", "cursor", "grok", "antigravity"} {
		args := launch(leadLine, "codex", "gpt-6.2-sol", "reasoningEffort", "medium")["tool_input"]
		input := call("tool_call", m{"name": "delegate_task", "arguments": args})
		switch tool {
		case "grok":
			input = m{"toolName": "use_tool", "toolInput": m{"tool": "delegate_task", "input": args}}
		case "antigravity":
			input = m{"modelName": "Gemini", "toolCall": m{"name": "call_mcp_tool", "args": m{"ToolName": "delegate_task", "Arguments": args}}}
		}
		checkRoute(t, tool, input, true, "gpt-6.2-sol", "reasoningEffort", "high")
	}
	checkRoute(t, "codex", m{"tool_name": "collaborationspawn_agent", "tool_input": m{"message": leadLine}}, true)
	checkRoute(t, "claude", m{"tool_name": "Agent", "tool_input": m{"prompt": "plain"}}, true, "delegate_task", "JOB:")
}

func TestRouteParallelAndDeadline(t *testing.T) {
	f := routeWorld(t, map[string]left{"codex": plenty})
	results := make(chan bool, 6)
	for range cap(results) {
		go func() {
			answer, err := routeProcess("claude", solJob(leadLine)).Output()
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
	checkRoute(t, "claude", solJob(leadLine), true, "database")
	checkRoute(t, "claude", send("codex-thread", "STOP"), false)
	routeWorld(t, map[string]left{"codex": plenty, "claude": plenty, gemini: plenty})
	start := time.Now()
	checkRoute(t, "vibe", solJob(leadLine), false)
	t.Log("three plans including process launch:", time.Since(start))
	if time.Since(start) > 5*time.Second {
		t.Fatal("too close to the hook deadline")
	}
}

func TestRouteExistingAndExplicitTarget(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	checkRoute(t, "claude", send("codex-thread", leadLine), false)
	checkRoute(t, "claude", call("t3_thread_launch", m{"modelSelection": m{"instanceId": "codex",
		"model": "gpt-6.2-sol", "options": m{"reasoningEffort": "high"}}, "message": leadLine}), false)
	checkRoute(t, "claude", solJob(leadLine), true, "full")
	routeWorld(t, map[string]left{"codex": plenty})
	for _, args := range []m{
		{"role": "review", "task": leadLine},
		{"task": leadLine, "target": m{"providerInstanceId": "codex", "model": "gpt-6.2-sol"}},
		{"task": leadLine, "target": m{"providerInstanceId": "codex", "model": "gpt-6.2-sol",
			"options": m{"reasoningEffort": "high", "effort": "low"}}},
		{"task": leadLine, "target": m{"environmentId": "remote"}},
	} {
		checkRoute(t, "claude", call("delegate_task", args), true)
	}
	checkRoute(t, "claude", solJob("JOB: review; risk=normal; authors=OpenAI"), true)
	checkRoute(t, "claude", solJob("JOB: review; risk=high; authors=Google"), true, "gpt-6.3-astra")
}

func TestRouteLifecycle(t *testing.T) {
	f := routeWorld(t, map[string]left{"codex": plenty, "claude": {80, 80, 61}})
	const review = "JOB: review; risk=normal; authors=Google; base=abcdef1; head=abcdef2"
	fakeCLI(t, f, "git", `[ "$3" != merge-base ]`)
	in := `{"id":1,"method":"tools/call","params":{"name":"choose_route","arguments":{"caller":"claude","job":"` + review + `"}}}`
	var out bytes.Buffer
	if err := serveMCPStdioWithProbe(strings.NewReader(in), &out, false); err != nil || !strings.Contains(out.String(), "gpt-6.2-sol") || !strings.Contains(out.String(), "stated authors") {
		t.Fatalf("preview failed: %v %s", err, out.String())
	}
	checkRoute(t, "claude", solJob(review), true, "ancestor")
	out.Reset()
	if err := serveMCPStdioWithProbe(strings.NewReader(`{"id":2,"method":"tools/call","params":{"name":"check_dispatch_eligibility"}}`), &out, false); err != nil || strings.Contains(out.String(), "route_health") {
		t.Fatal("unrelated MCP request ran health")
	}
	fakeCLI(t, f, "git", "exit 1")
	checkRoute(t, "claude", call("t3_thread_launch", m{"message": review, "modelSelection": m{"instanceId": "claudeAgent"}}), true, "instanceId=codex")
	checkRoute(t, "claude", solJob(review+"\nhidden-text"), false)
	runs(t, doneRun, `INSERT INTO orchestration_v2_projection_runs VALUES ('claude-thread',unixepoch(),NULL,'claudeAgent','','running',NULL)`)
	checkRoute(t, "codex", send("claude-thread", "finished"), false)
	checkRoute(t, "claude", send("codex-thread", review), false)
	checkRoute(t, "claude", send("codex-thread", "STOP"), false)
	data, err := os.ReadFile(routeLog())
	if err != nil || bytes.Count(data, []byte("\n")) != 5 || bytes.Contains(data, []byte("hidden-text")) {
		t.Fatal("preview booked, log missing or leaked text")
	}
	routeWorld(t, map[string]left{"codex": {80, 80, 61}, "claude": {80, 80, 61}})
	checkRoute(t, "claude", solJob(leadLine), true, refreshText, "Usage -> Limits", "terra")
	refresh := launch(refreshText, "codex", "gpt-6.1-terra", "reasoningEffort", "medium")
	checkRoute(t, "claude", solJob(refreshText), true)
	checkRoute(t, "claude", refresh, false)
	checkRoute(t, "claude", refresh, true, "10 minutes")
}

func TestRouteToolRules(t *testing.T) {
	routeWorld(t, world(plenty))
	runs(t, doneRun, `UPDATE orchestration_v2_projection_threads SET payload_json=NULL WHERE thread_id='codex-thread'`)
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: report"), false)
	checkRoute(t, "claude", call("t3_queue", m{"action": "edit", "threadId": "codex-thread", "text": "FOLLOW-UP: fix"}), false)
	checkRoute(t, "claude", call("t3_queue", m{"action": "promote_to_steer", "threadId": "codex-thread"}), false)
	runs(t, `UPDATE orchestration_v2_projection_runs SET provider='claude'`,
		`UPDATE orchestration_v2_projection_threads SET payload_json='{"modelSelection":{"instanceId":"codex","model":"gpt-6.2-sol","options":[{"id":"reasoningEffort","value":"high"}]}}' WHERE thread_id='codex-thread'`)
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: switched"), true)
	checkRoute(t, "claude", call("t3_queue", m{"action": "edit", "threadId": "codex-thread", "text": leadLine}), false)
	checkRoute(t, "claude", call("t3_thread_configure", m{"modelSelection": m{"instanceId": "codex", "model": "gpt-6.2-sol", "options": m{"reasoningEffort": "high"}}}), false)
	checkRoute(t, "claude", call("t3_thread_launch", m{"reviewPullRequest": "example"}), true, "message", "JOB")
	for _, tool := range []string{"schedule_task", "run_scheduled_task_now"} {
		checkRoute(t, "claude", call(tool, m{}), true, "Ask the owner")
	}
	checkRoute(t, "codex", m{"tool_name": "send_input", "tool_input": m{"message": leadLine}}, false)
	page := m{"tool_name": "Agent", "tool_input": m{"subagent_type": "web-fetch"}}
	checkRoute(t, "claude", page, false)
	routeWorld(t, map[string]left{"claude": {10, 70, 0}})
	checkRoute(t, "claude", page, true)
	routeWorld(t, map[string]left{"codex": {60, 38, 0}, gemini: {60, 57, 0}})
	checkRoute(t, "antigravity", solJob(leadLine), false)
}

func TestRouteDamagedFiles(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	path, err := cacheFilePath()
	if err != nil || os.WriteFile(path, []byte("{"), 0o600) != nil {
		t.Fatal("cache setup")
	}
	checkRoute(t, "antigravity", solJob(leadLine), true, "quota data")
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatal(err)
	}
	lines := "bad\n" + strings.Repeat("x", 70000) + "\n" + `{"time":"2099-01-01T00:00:00Z"}` + "\n"
	if os.WriteFile(routeLog(), []byte(lines), 0o600) != nil {
		t.Fatal("log setup")
	}
	checkRoute(t, "antigravity", solJob(leadLine), false)
	out, err := exec.Command(testBinary, "doctor").Output()
	if err != nil || !bytes.Contains(out, []byte("Skipped log entries 3")) || run([]string{"--route"}) != 2 {
		t.Fatal("doctor or CLI flag")
	}
}
