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
			thread_id TEXT, requested_at TEXT, completed_at TEXT, provider_instance_id TEXT, provider TEXT)`,
		`UPDATE orchestration_v2_projection_threads SET payload_json =
			json_set(payload_json, '$.modelSelection.options.reasoningEffort', 'high')`).Close()
	return f
}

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
		checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: finished"), false)
		checkRoute(t, "claude", send("codex-thread", leadLine), true)
		checkRoute(t, "claude", solJob(leadLine), true)
	}
	routeWorld(t, map[string]left{"codex": {80, 80, 61}, "claude": plenty})
	checkRoute(t, "codex", solJob(leadLine), true, "claudeAgent")
	checkRoute(t, "claude", send("codex-thread", "new work"), true, "FOLLOW-UP")
	routeWorld(t, world(left{10, 60, 0}))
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
	checkRoute(t, "claude", m{"tool_name": "Agent", "tool_input": m{"prompt": leadLine}}, true)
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

func TestRouteMCPAndAudit(t *testing.T) {
	f := routeWorld(t, map[string]left{"codex": plenty})
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"choose_route","arguments":{"caller":"claude","job":"JOB: lead; risk=normal"}}}`
	for range 3 {
		var out bytes.Buffer
		if err := serveMCPStdioWithProbe(strings.NewReader(in), &out, false); err != nil || !strings.Contains(out.String(), "gpt-6.2-sol") {
			t.Fatalf("preview failed: %v %s", err, out.String())
		}
	}
	checkRoute(t, "claude", solJob(leadLine+"\nhidden-text"), false)
	checkRoute(t, "claude", solJob("hidden-text"), true)
	data, err := os.ReadFile(filepath.Join(f.xdgCache, "t3-quota-mcp", "routes.log"))
	if err != nil || bytes.Count(data, []byte("\n")) != 2 || bytes.Contains(data, []byte("hidden-text")) {
		t.Fatal("preview booked, log missing or leaked text")
	}
}
