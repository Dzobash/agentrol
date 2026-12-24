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
	batch := call("create_threads", m{"threads": []m{thread, thread}})
	if out, err := routeProcess("claude", batch).Output(); err != nil || !json.Valid(out) || bytes.Contains(out, []byte("deny")) || bytes.Count(out, []byte("Usage -> Limits")) != 1 {
		t.Error("expected one refresh notice for the approved batch")
	}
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
		"JOB: lead; risk=normal; risk=low", "JOB: lead; risk=normal; scope=public", "text\n" + leadLine} {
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
	runs(t, doneRun, `INSERT INTO orchestration_v2_projection_runs VALUES ('claude-thread',unixepoch(),NULL,'claudeAgent','','running',NULL)`)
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
	checkRoute(t, "claude", call("t3_queue", m{"action": "edit", "text": leadLine}), true, "threadId")
}

func TestRouteToolRules(t *testing.T) {
	routeWorld(t, world(plenty))
	runs(t, doneRun, `UPDATE orchestration_v2_projection_threads SET payload_json=NULL WHERE thread_id='codex-thread'`)
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: report"), false)
	if a, err := loadActivity(time.Now(), "claude", ""); err != nil || a.running["codex"] != 0 {
		t.Error("FOLLOW-UP booked a slot")
	}
	checkRoute(t, "claude", call("t3_queue", m{"action": "edit", "threadId": "codex-thread", "text": "FOLLOW-UP: fix"}), false)
	checkRoute(t, "claude", call("t3_queue", m{"action": "promote_to_steer", "threadId": "codex-thread"}), false)
	runs(t, `UPDATE orchestration_v2_projection_runs SET provider='claude'`,
		`UPDATE orchestration_v2_projection_threads SET payload_json='{"modelSelection":{"instanceId":"codex","model":"gpt-6.2-sol","options":[{"id":"reasoningEffort","value":"high"}]}}' WHERE thread_id='codex-thread'`)
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: switched"), true)
	checkRoute(t, "claude", call("t3_queue", m{"action": "edit", "threadId": "codex-thread", "text": leadLine}), false)
	checkRoute(t, "claude", call("t3_thread_configure", m{"threadId": "claude-thread", "modelSelection": m{"instanceId": "codex", "model": "gpt-6.2-sol", "options": m{"reasoningEffort": "high"}}}), true, "new job", "JOB line")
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
	if mcpInstructions != oldInstructions {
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
	checkRoute(t, "claude", solJob(leadLine), false)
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
			checkRoute(t, "claude", solJob(leadLine), false)
		} else {
			checkRoute(t, "claude", solJob(leadLine), true, "try again")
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
	checkRoute(t, "claude", solJob(leadLine), false, hints...)
	checkRoute(t, "claude", launch(leadLine, "codex", "gpt-6.2-sol", "reasoningEffort", "medium"), true, hints...)
	routeWorld(t, map[string]left{"codex": plenty, "claude": old, gemini: old})
	checkRoute(t, "cursor", solJob(leadLine), false, hints...)
	// Grok documents no field for a note on an allowed call, so the note is only in the log (.agents/hooks/README.md).
	routeWorld(t, map[string]left{"codex": plenty, "claude": old, gemini: old})
	grok := m{"toolName": "t3-code__delegate_task", "toolInput": solJob(leadLine)["tool_input"]}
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
		a, err := loadActivity(time.Now(), "claude", "codex-thread")
		if err != nil || a.running["codex"] != want || a.active != (want == 1) {
			t.Errorf("want %d running, got %d, active %v: %v", want, a.running["codex"], a.active, err)
		}
	}
}

func TestRouteBrokenRuns(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	runs(t, doneRun, `INSERT INTO orchestration_v2_projection_runs (thread_id,requested_at,provider,payload_json) VALUES
		(NULL,unixepoch(),'codex',NULL),('',unixepoch(),'codex',NULL),('broken',unixepoch(),'codex','{')`)
	checkRoute(t, "claude", solJob(leadLine), false)
	if out, err := exec.Command(testBinary, "doctor").Output(); err != nil || !bytes.Contains(out, []byte("Skipped run rows 3")) {
		t.Error("doctor missed broken run rows")
	}
}
