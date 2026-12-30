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

// left is the made-up quota of one subscription: % left in 5 hours and in the week.
// age is how old the reading is, in minutes.
type left struct {
	session, week float64
	age           int
}

const gemini, hosted = "antigravity:gemini", "antigravity:claude-gpt"

// startWorld writes a made-up T3 Code folder with these subscriptions, threads, and one
// scheduled task. Every test runs the real program against it.
func startWorld(t *testing.T, quota map[string]left) *fixture {
	t.Helper()
	f := newFixture(t)
	now := float64(time.Now().Unix())
	windows := map[string][]any{}
	checked := map[string]string{}
	for name, q := range quota {
		provider, pool, pooled := strings.Cut(name, ":")
		ids := [2]string{"primary", "secondary"}
		if pooled {
			ids = [2]string{pool + "-5h", pool + "-weekly"}
		}
		windows[provider] = append(windows[provider],
			map[string]any{"id": ids[0], "remainingPercent": q.session, "usedPercent": 100 - q.session, "resetsAt": epochToISO(now + 3*3600), "windowDurationMins": 300},
			map[string]any{"id": ids[1], "remainingPercent": q.week, "usedPercent": 100 - q.week, "resetsAt": epochToISO(now + 3*86400), "windowDurationMins": 10080})
		checked[provider] = epochToISO(now - float64(q.age)*60)
	}
	instances := map[string]string{"claude": "claudeAgent"}
	for provider, w := range windows {
		id := provider
		if instances[provider] != "" {
			id = instances[provider]
		}
		data, _ := json.Marshal(map[string]any{"instanceId": id, "installed": true, "enabled": true,
			"usageLimits": map[string]any{"checkedAt": checked[provider], "windows": w}})
		if err := os.WriteFile(filepath.Join(f.t3Home, "caches", id+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db := execSQL(t, filepath.Join(f.t3Home, "userdata", "statev2.sqlite"),
		`CREATE TABLE orchestration_v2_projection_threads (
			thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`,
		`CREATE TABLE scheduled_tasks (task_id TEXT PRIMARY KEY, thread_id TEXT, model_selection_json TEXT)`,
		`INSERT INTO orchestration_v2_projection_threads VALUES
			('codex-thread', 'codex', 'codex', '{"modelSelection":{"instanceId":"codex","model":"gpt-6.2-sol"}}'),
			('claude-thread', 'claudeAgent', 'claudeAgent', '{"modelSelection":{"instanceId":"claudeAgent","model":"claude-opus-5-6"}}'),
			('gemini-thread', 'antigravity', 'antigravity', '{"modelSelection":{"instanceId":"antigravity","model":"gemini-4-neon"}}'),
			('switched-thread', 'claudeAgent', 'claudeAgent', '{"modelSelection":{"instanceId":"codex","model":"gpt-6.2-sol"}}'),
			('lost-thread', 'claudeAgent', 'claudeAgent', '{"modelSelection":{"instanceId":"brand-new","model":"x"}}'),
			('odd-thread', 'somebody-else', 'somebody-else', '{}')`,
		`INSERT INTO scheduled_tasks VALUES
			('lost', NULL, '{"instanceId":"brand-new","model":"x"}'),
			('in-thread', 'codex-thread', '{"instanceId":"claudeAgent","model":"claude-opus-5-6"}'),
			('on-its-own', NULL, '{"instanceId":"codex","model":"gpt-6.2-sol"}')`)
	db.Close()
	return f
}

// ask runs the program as the hook of an agent tool and returns its answer.
func ask(t *testing.T, harness string, input any) (refused bool, answer string) {
	t.Helper()
	if testBinary == "" {
		t.Fatal("test binary failed to build (see TestMain output)")
	}
	var raw []byte
	if s, ok := input.(string); ok {
		raw = []byte(s)
	} else {
		raw, _ = json.Marshal(input)
	}
	cmd := exec.Command(testBinary, "--start-check", harness, "--no-live-probe")
	cmd.Stdin = bytes.NewReader(raw)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the hook must always exit 0: %v %s", err, stderr.String())
	}
	if !json.Valid(out) {
		t.Fatalf("the answer is not JSON: %s", out)
	}
	answer = string(out)
	return strings.Contains(answer, `"deny"`), answer
}

type m = map[string]any

func call(tool string, args m) m {
	return m{"hook_event_name": "PreToolUse", "tool_name": "mcp__t3-code__" + tool, "tool_input": args}
}

func send(thread, text string) m {
	return call("t3_thread_send", m{"threadId": thread, "message": text})
}

func expect(t *testing.T, wantRefused bool, input any, contains ...string) {
	t.Helper()
	refused, answer := ask(t, "claude", input)
	if refused != wantRefused {
		t.Fatalf("refused = %v, want %v: %s", refused, wantRefused, answer)
	}
	for _, c := range contains {
		if !strings.Contains(answer, c) {
			t.Errorf("answer lacks %q: %s", c, answer)
		}
	}
}

var plenty = left{session: 80, week: 80}

func world(codex left) map[string]left {
	return map[string]left{"codex": codex, "claude": plenty, gemini: plenty, hosted: plenty}
}

// The mistake of 2026-12-23: a coordinator saw 13% left on Codex and still sent a new PR
// task to an existing Codex thread, because it did not count that as a launch.
func TestStartCheckRefusesNewTaskToExistingCodexThreadAt13Percent(t *testing.T) {
	startWorld(t, world(left{session: 13, week: 60}))
	expect(t, true, send("codex-thread", "New task: build the settings page and open a new PR."),
		"codex", "13%", "15%", "free again at", "claude", gemini)
}

func TestStartCheckLimits(t *testing.T) {
	for _, c := range []struct {
		name    string
		quota   left
		refused bool
	}{
		{"20 percent starts", left{session: 20, week: 60}, false},
		{"exactly 15 percent is refused", left{session: 15, week: 60}, true},
		{"just above 15 percent starts", left{session: 15.1, week: 60}, false},
		{"exactly 10 percent of the week is refused", left{session: 90, week: 10}, true},
		{"just above 10 percent of the week starts", left{session: 90, week: 10.1}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			startWorld(t, world(c.quota))
			expect(t, c.refused, send("codex-thread", "New task"))
			expect(t, c.refused, call("delegate_task", m{"task": "x", "target": m{"providerInstanceId": "codex", "model": "gpt-6.2-sol"}}))
		})
	}
}

// A task started at 20% goes on at 12%. The check only sees tool calls that start work,
// so reading, waiting, and all other tools of the running task pass.
func TestStartCheckNeverInterruptsRunningWork(t *testing.T) {
	startWorld(t, world(left{session: 12, week: 60}))
	for _, tool := range []string{"t3_thread_read", "t3_thread_wait", "task_status", "task_cancel", "t3_thread_interrupt",
		"t3_pending_request", "pull_request_update", "t3_thread_list"} {
		if refused, answer := ask(t, "codex", call(tool, m{"threadId": "codex-thread"})); refused {
			t.Errorf("%s was refused: %s", tool, answer)
		}
	}
	for _, tool := range []string{"Bash", "apply_patch", "Read"} {
		if refused, answer := ask(t, "codex", m{"tool_name": tool, "tool_input": m{"command": "delegate_task"}}); refused {
			t.Errorf("%s was refused: %s", tool, answer)
		}
	}
	for _, text := range []string{"STOP", "stop", "Stop.", " STOP!\n"} {
		expect(t, false, send("codex-thread", text))
	}
}

func TestStartCheckStopIsNoLoophole(t *testing.T) {
	startWorld(t, world(left{session: 12, week: 60}))
	for _, text := range []string{"Please stop and build X", "STOPPED, now build X", "STOP working on PR 1. Start a new PR 2.", "STOP\nBuild X"} {
		expect(t, true, send("codex-thread", text))
	}
	expect(t, true, send("codex-thread", "STOP. The owner changed the plan."), "send only the word STOP")
	for _, extra := range []m{{"attachments": []any{m{"id": "task"}}}, {"outputSchema": m{"description": "Build X"}}} {
		extra["threadId"], extra["message"] = "codex-thread", "STOP"
		expect(t, true, call("t3_thread_send_attachments", extra))
	}
	// Attachments of a queued message stay when its text is replaced.
	expect(t, true, call("t3_queue", m{"action": "edit", "threadId": "codex-thread", "text": "STOP"}))
	expect(t, true, call("delegate_task", m{"task": "STOP", "target": m{"providerInstanceId": "codex"}}))
}

// Owner, 2026-12-23: work for a subscription that is too low goes to another one. Only if
// none is free, a follow-up of the running task may go through, and never quietly.
func TestStartCheckFollowUp(t *testing.T) {
	low := left{session: 13, week: 60}
	followUp := "FOLLOW-UP: settings page, PR 12\nFix the two findings."

	startWorld(t, world(low))
	expect(t, true, send("codex-thread", followUp), "can start now")

	f := startWorld(t, map[string]left{"codex": low, "claude": low, gemini: low, hosted: low})
	expect(t, true, send("codex-thread", "Fix the two findings."), "FOLLOW-UP: <that task>")
	expect(t, true, send("codex-thread", "FOLLOW-UP:\nBuild X"))
	expect(t, true, call("delegate_task", m{"task": followUp, "target": m{"providerInstanceId": "codex"}}))
	expect(t, true, call("t3_thread_send", m{"threadId": "codex-thread", "message": followUp, "freshContext": true}))
	expect(t, false, send("codex-thread", followUp), "systemMessage", "settings page, PR 12")

	expect(t, false, send("codex-thread", "STOP"))
	t.Run("the caller's other pool is free", func(t *testing.T) {
		startWorld(t, map[string]left{"codex": low, "claude": low, gemini: low, hosted: plenty})
		if refused, answer := ask(t, "antigravity", m{"modelName": "Gemini 4 Neon", "toolCall": m{"name": "send_message",
			"args": m{"Recipient": "a", "Message": followUp}}}); !refused || !strings.Contains(answer, hosted) {
			t.Error(answer)
		}
	})

	log, err := os.ReadFile(filepath.Join(f.xdgCache, "t3-quota-mcp", "starts.log"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(log), "\n"); lines != 6 || !strings.Contains(string(log), `"kind":"follow-up"`) || !strings.Contains(string(log), `"kind":"stop"`) {
		t.Errorf("want 4 refusals, 1 follow-up, and 1 stop in the log: %s", log)
	}
	for _, text := range []string{"Build X", "two findings", "settings page"} {
		if strings.Contains(string(log), text) {
			t.Errorf("the log must not hold task texts: %s", log)
		}
	}
}

func TestStartCheckMissingOrOldData(t *testing.T) {
	refresh := func(text string) m {
		return call("delegate_task", m{"task": text, "target": m{"providerInstanceId": "codex"}})
	}
	old := world(left{session: 80, week: 80, age: 61})
	missing := world(plenty)
	delete(missing, "codex")
	for name, quota := range map[string]map[string]left{"old": old, "missing": missing} {
		t.Run(name, func(t *testing.T) {
			startWorld(t, quota)
			expect(t, true, refresh("New task"), "QUOTA-REFRESH")
			expect(t, true, refresh(refreshText+" Then build X."))
			expect(t, true, send("codex-thread", refreshText)) // An old thread would read all its context again.
			expect(t, true, call("t3_thread_launch", m{"message": refreshText, "attachments": []any{m{"id": "task"}},
				"modelSelection": m{"instanceId": "codex", "model": "gpt-6.2-sol"}}))
			two := []any{m{"prompt": refreshText, "target": m{"providerInstanceId": "codex"}}, m{"prompt": refreshText, "target": m{"providerInstanceId": "codex"}}}
			expect(t, true, call("create_threads", m{"threads": two}), "a call of its own")
			expect(t, false, refresh(refreshText), "systemMessage")
			expect(t, true, refresh(refreshText), "already got a refresh task")
			expect(t, false, send("codex-thread", "STOP"))
		})
	}
	t.Run("59 minutes is fresh enough", func(t *testing.T) {
		startWorld(t, world(left{session: 80, week: 80, age: 59}))
		expect(t, false, refresh("New task"))
	})
	// Quota does not grow back before the reset, so an old low number is still low.
	t.Run("old and low gets no refresh", func(t *testing.T) {
		startWorld(t, world(left{session: 13, week: 80, age: 90}))
		expect(t, true, refresh(refreshText), "13%")
	})
	// Mistral never reports quota, so missing data says nothing there.
	t.Run("Mistral is allowed", func(t *testing.T) {
		startWorld(t, world(plenty))
		expect(t, false, call("delegate_task", m{"task": "x", "target": m{"providerInstanceId": "acpRegistry_mistral_vibe", "model": "zai-glm-5-3"}}))
	})
}

// Several agents may ask at the same moment. Only one refresh task may start.
func TestStartCheckBooksOneRefreshAtATime(t *testing.T) {
	startWorld(t, world(left{session: 80, week: 80, age: 61}))
	results := make(chan bool, 8)
	for i := range cap(results) {
		go func() {
			// Each agent reads the clock before the others have finished, and not in order.
			_, ok, _ := bookRefresh("codex", func() float64 { return 1000 - float64(i)/10 })
			results <- ok
		}()
	}
	booked := 0
	for range cap(results) {
		if <-results {
			booked++
		}
	}
	if booked != 1 {
		t.Errorf("%d refresh tasks were booked, want 1", booked)
	}
	if _, ok, _ := bookRefresh("claude", func() float64 { return 1000 }); !ok {
		t.Error("another target has its own refresh")
	}
	if _, ok, _ := bookRefresh("codex", func() float64 { return 1000 + refreshPauseSec }); !ok {
		t.Error("after the pause a new refresh may start")
	}
}

// A storage or lock failure is not a recent refresh: it must not say "0 minutes ago".
func TestBookRefreshStorageFailureIsNotARecentRefresh(t *testing.T) {
	startWorld(t, world(left{session: 80, week: 80, age: 61}))
	// A directory where the lock file should be makes every booking fail.
	if _, err := cacheFilePath(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(quotaDir(), "refreshes.json.lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	minutes, ok, err := bookRefresh("codex", func() float64 { return 1000 })
	if err == nil || ok || minutes != 0 {
		t.Errorf("storage failure: minutes=%d ok=%v err=%v, want 0, false, and an error", minutes, ok, err)
	}
	refresh := call("delegate_task", m{"task": refreshText, "target": m{"providerInstanceId": "codex"}})
	refused, answer := ask(t, "claude", refresh)
	if !refused || !strings.Contains(answer, "Cannot record the refresh task") {
		t.Errorf("storage failure not reported clearly: %s", answer)
	}
	if strings.Contains(answer, "already got a refresh task 0 minutes ago") {
		t.Errorf("storage failure looks like a recent refresh: %s", answer)
	}
}

// An unreadable ledger is an error, not an empty one: booking must not overwrite saved bookings.
func TestBookRefreshUnreadableLedgerIsAnError(t *testing.T) {
	startWorld(t, world(left{session: 80, week: 80, age: 61}))
	if _, err := cacheFilePath(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(quotaDir(), "refreshes.json")
	// A ledger that cannot be read but can be written: treated as empty, the old code booked
	// over the saved bookings and destroyed them.
	saved := []byte(`{"claude":900}`)
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		// Root reads a 0o200 file anyway, so the permission check only runs as a normal user.
		if err := os.Chmod(path, 0o200); err != nil {
			t.Fatal(err)
		}
		minutes, ok, err := bookRefresh("codex", func() float64 { return 1000 })
		if err == nil || ok || minutes != 0 {
			t.Errorf("unreadable ledger: minutes=%d ok=%v err=%v, want 0, false, and an error", minutes, ok, err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		if data, rerr := os.ReadFile(path); rerr != nil || !bytes.Equal(data, saved) {
			t.Errorf("the saved bookings were changed: %q (%v)", data, rerr)
		}
	}
	// A directory at that path is unreadable too and must give an error, not an empty ledger.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if minutes, ok, err := bookRefresh("codex", func() float64 { return 1000 }); err == nil || ok || minutes != 0 {
		t.Errorf("ledger is a directory: minutes=%d ok=%v err=%v, want 0, false, and an error", minutes, ok, err)
	}
}

// The quota can drop within the 60 seconds for which the quota tool reuses its last result.
func TestStartCheckReadsTheQuotaAgainEveryTime(t *testing.T) {
	f := startWorld(t, world(plenty))
	expect(t, false, send("codex-thread", "New task"))
	low := startWorld(t, world(left{session: 13, week: 60}))
	data, err := os.ReadFile(filepath.Join(low.t3Home, "caches", "codex.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.t3Home, "caches", "codex.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("T3_HOME", f.t3Home)
	t.Setenv("XDG_CACHE_HOME", f.xdgCache)
	expect(t, true, send("codex-thread", "New task"), "13%")
}

// Each pool of one subscription has its own quota, so also its own age.
func TestStartCheckAgeOfEachPool(t *testing.T) {
	window := func(id string, percent, age, reset float64) Window {
		seconds, resets, p := int64(age*60), epochToISO(1e6+reset*60), pyFloat(percent)
		return Window{ID: id, RemainingPercent: &p, ResetsAt: &resets, age: &seconds}
	}
	stateOf := func(windows ...Window) map[string]targetState {
		snaps := newProviderMap()
		snaps.Set("antigravity", Snapshot{Provider: "antigravity", Windows: windows})
		c := &startChecker{collect: func([]string) (*Report, error) {
			return &Report{GeneratedAt: epochToISO(1e6), Providers: snaps}, nil
		}}
		states, err := c.states([]string{"antigravity"})
		if err != nil {
			t.Fatal(err)
		}
		return states
	}
	for _, c := range []struct {
		name           string
		windows        []Window
		gemini, hosted string
	}{
		{"old data of one pool leaves the other alone", []Window{window("gemini-5h", 80, 1, 60), window("3p-5h", 80, 120, 60)}, "ok", "unknown"},
		{"a pool without any data is not full", []Window{window("gemini-5h", 80, 1, 60)}, "ok", "unknown"},
		{"a window that reset and is gone from newer data is unused", []Window{window("gemini-weekly", 80, 1, 600), window("gemini-5h", 5, 400, -100), window("3p-5h", 80, 1, 60)}, "ok", "ok"},
		{"only old data, although it has reset", []Window{window("gemini-5h", 5, 400, -100), window("3p-5h", 80, 1, 60)}, "unknown", "ok"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := stateOf(c.windows...)
			if s[gemini].state != c.gemini || s[hosted].state != c.hosted {
				t.Errorf("gemini %q, want %q; hosted %q, want %q", s[gemini].state, c.gemini, s[hosted].state, c.hosted)
			}
		})
	}
}

func TestStartCheckCoversEveryWayToStart(t *testing.T) {
	startWorld(t, world(left{session: 13, week: 60}))
	codex := m{"providerInstanceId": "codex", "model": "gpt-6.2-sol"}
	picked := m{"instanceId": "codex", "model": "gpt-6.2-sol"}
	once := func(hours int) m {
		return m{"type": "once", "runAt": time.Now().Add(time.Duration(hours) * time.Hour).UTC().Format(time.RFC3339)}
	}
	for _, c := range []struct {
		name    string
		input   m
		refused bool
	}{
		{"new threads, one on codex", call("create_threads", m{"threads": []any{m{"prompt": "a", "target": m{"providerInstanceId": "claudeAgent"}}, m{"prompt": "b", "target": codex}}}), true},
		{"new threads on claude", call("create_threads", m{"threads": []any{m{"prompt": "a"}}}), false},
		{"unreadable list of threads", call("create_threads", m{}), true},
		{"launch", call("t3_thread_launch", m{"title": "a", "message": "b", "modelSelection": picked}), true},
		{"launch of an idle thread", call("t3_thread_launch", m{"title": "a", "modelSelection": picked}), false},
		{"attachments", call("t3_thread_send_attachments", m{"threadId": "codex-thread", "attachments": []any{m{}}}), true},
		{"thread that was switched to codex", send("switched-thread", "New task"), true},
		{"thread on claude", send("claude-thread", "New task"), false},
		{"switch a thread to codex", call("t3_thread_configure", m{"threadId": "claude-thread", "modelSelection": picked}), true},
		{"read a thread's settings", call("t3_thread_configure", m{"threadId": "codex-thread"}), false},
		{"replace a queued message", call("t3_queue", m{"action": "edit", "threadId": "codex-thread", "text": "New task"}), true},
		{"deliver a queued message now", call("t3_queue", m{"action": "promote_to_steer", "threadId": "codex-thread"}), true},
		{"task on another machine", call("delegate_task", m{"task": "x", "target": m{"providerInstanceId": "claudeAgent", "environmentId": "far"}}), true},
		{"thread on another machine", call("t3_thread_launch", m{"message": "x", "environmentId": "far", "modelSelection": m{"instanceId": "claudeAgent", "model": "x"}}), true},
		{"message to another machine", call("t3_thread_send", m{"threadId": "claude-thread", "environmentId": "far", "message": "New task"}), true},
		{"stop on another machine", call("t3_thread_send", m{"threadId": "x", "environmentId": "far", "message": "STOP"}), false},
		{"list the queue", call("t3_queue", m{"action": "list", "threadId": "codex-thread"}), false},
		{"unknown thread", send("no-such-thread", "New task"), true},
		{"thread with an unknown provider", send("odd-thread", "New task"), true},
		{"thread that was switched to an unknown provider", send("lost-thread", "New task"), true},
		{"schedule on an unknown provider", call("run_scheduled_task_now", m{"taskId": "lost"}), true},
		{"unreadable provider", call("delegate_task", m{"task": "x", "target": "codex"}), true},
		{"unreadable provider name", call("delegate_task", m{"task": "x", "target": m{"providerInstanceId": []any{"codex"}}}), true},
		{"unreadable new thread", call("create_threads", m{"threads": []any{"codex"}}), true},
		{"launch with an unreadable message", call("t3_thread_launch", m{"message": []any{"x"}, "modelSelection": picked}), true},
		{"unreadable thread", call("t3_thread_send", m{"threadId": m{}, "message": "New task"}), true},
		{"unreadable arguments", m{"tool_name": "mcp__t3-code__t3_thread_send", "tool_input": "{broken"}, true},
		{"unreadable arguments in the wrapper", call("tool_call", m{"name": "t3_thread_send", "arguments": "{broken"}), true},
		{"wrapper in a wrapper", call("tool_call", m{"name": "tool_call", "arguments": send("codex-thread", "New task")}), true},
		{"unknown provider", call("delegate_task", m{"task": "x", "target": m{"providerInstanceId": "brand-new"}}), true},
		{"run a schedule of a codex thread", call("run_scheduled_task_now", m{"taskId": "in-thread"}), true},
		{"run a schedule on codex", call("run_scheduled_task_now", m{"taskId": "on-its-own"}), true},
		{"schedule before the reset", call("schedule_task", m{"scheduledTaskId": "on-its-own", "schedule": once(1)}), true},
		{"schedule after the reset", call("schedule_task", m{"scheduledTaskId": "on-its-own", "schedule": once(5)}), false},
		{"pause a schedule", call("schedule_task", m{"scheduledTaskId": "on-its-own", "enabled": false}), false},
	} {
		t.Run(c.name, func(t *testing.T) { expect(t, c.refused, c.input) })
	}
}

// Every agent tool writes tool names and answers in its own way.
func TestStartCheckFormatOfEachAgentTool(t *testing.T) {
	low := left{session: 13, week: 60}
	startWorld(t, map[string]left{"codex": low, "claude": low, gemini: low, hosted: plenty, "cursor": low, "muse": low})
	args := m{"threadId": "codex-thread", "message": "New task"}
	text, _ := json.Marshal(args)
	for _, c := range []struct {
		name, harness string
		input         m
		answer        string
	}{
		{"Claude", "claude", m{"tool_name": "mcp__t3-code__t3_thread_send", "tool_input": args}, `"permissionDecision":"deny"`},
		{"Claude sub-agent", "claude", m{"tool_name": "Agent", "tool_input": m{"prompt": "x"}}, `"permissionDecision":"deny"`},
		{"Claude message", "claude", m{"tool_name": "SendMessage", "tool_input": m{"to": "a", "message": "x"}}, `"permissionDecision":"deny"`},
		{"Codex", "codex", m{"tool_name": "mcp__t3_code__t3_thread_send", "tool_input": args}, `"permissionDecision":"deny"`},
		{"Codex sub-agent", "codex", m{"tool_name": "spawn_agent", "tool_input": m{"message": "x"}}, `"permissionDecision":"deny"`},
		{"Codex sub-agent in a namespace", "codex", m{"tool_name": "collaborationspawn_agent", "tool_input": m{"message": "x"}}, `"permissionDecision":"deny"`},
		{"Codex task for a sub-agent", "codex", m{"tool_name": "collaborationfollowup_task", "tool_input": m{"target": "a", "message": "x"}}, `"permissionDecision":"deny"`},
		{"Codex, direct tool", "codex", m{"tool_name": "mcp__t3_code_direct__delegate_task", "tool_input": m{"task": "x"}}, `"permissionDecision":"deny"`},
		{"Antigravity", "antigravity", m{"toolCall": m{"name": "call_mcp_tool", "args": m{"ServerName": "t3-code", "ToolName": "t3_thread_send", "Arguments": args}}}, `"decision":"deny"`},
		{"Antigravity, arguments as text", "antigravity", m{"toolCall": m{"name": "call_mcp_tool", "args": m{"ServerName": "t3-code", "ToolName": "t3_thread_send", "Arguments": string(text)}}}, `"decision":"deny"`},
		{"Antigravity, direct tool", "antigravity", m{"toolCall": m{"name": "mcp_t3-code_t3_thread_send", "args": args}}, `"decision":"deny"`},
		{"Antigravity sub-agent on Gemini", "antigravity", m{"modelName": "Gemini 4 Neon", "toolCall": m{"name": "invoke_subagent", "args": m{"Subagents": []any{m{"Prompt": "x"}}}}}, `"decision":"deny"`},
		{"Antigravity sub-agent, unknown model", "antigravity", m{"toolCall": m{"name": "invoke_subagent", "args": m{}}}, `"decision":"deny"`},
		{"T3 wrapper in Antigravity", "antigravity", m{"toolCall": m{"name": "mcp_t3-code_tool_call", "args": m{"name": "t3_thread_send", "arguments": args}}}, `"decision":"deny"`},
		{"T3 wrapper inside call_mcp_tool", "antigravity", m{"toolCall": m{"name": "call_mcp_tool", "args": m{"ToolName": "tool_call", "Arguments": m{"name": "t3_thread_send", "arguments": args}}}}, `"decision":"deny"`},
		{"T3 wrapper in Vibe", "vibe", m{"tool_name": "mcp_t3_code.tool_call", "tool_input": m{"name": "t3_thread_send", "arguments": string(text)}}, `"decision":"deny"`},
		{"T3 wrapper without a readable tool", "vibe", m{"tool_name": "mcp_t3_code.tool_call", "tool_input": m{}}, `"decision":"deny"`},
		{"Vibe", "vibe", m{"tool_name": "mcp_t3-code.t3_thread_send", "tool_input": args}, `"decision":"deny"`},
		{"Cursor", "cursor", m{"tool_name": "MCP:t3_thread_send", "tool_input": string(text)}, `"permission":"deny"`},
		{"Cursor sub-agent", "cursor", m{"tool_name": "Task", "tool_input": m{"prompt": "x"}}, `"permission":"deny"`},
		{"Grok, T3 tool", "grok", m{"toolName": "t3-code__t3_thread_send", "toolInput": args}, `"decision":"deny"`},
		{"Grok, T3 tool in a wrapper", "grok", m{"toolName": "use_tool", "toolInput": m{"tool_name": "t3-code__t3_thread_send", "tool_input": args}}, `"decision":"deny"`},
		{"Grok, wrapper with its own field names", "grok", m{"toolName": "use_tool", "toolInput": m{"toolName": "t3-code__t3_thread_launch",
			"toolInput": m{"message": "x", "modelSelection": m{"instanceId": "codex"}}}}, `"decision":"deny"`},
		{"Grok, wrapper for its own tool", "grok", m{"toolName": "use_tool", "toolInput": m{"tool": "Task", "input": m{"prompt": "x"}}}, `"decision":"deny"`},
		{"Grok, wrapper with a second name", "grok", m{"toolName": "use_tool", "toolInput": m{"name": "worker", "tool": "Task", "input": m{"prompt": "x"}}}, `"decision":"deny"`},
		{"Grok, wrapper with parameters", "grok", m{"toolName": "use_tool", "toolInput": m{"tool": "t3-code__t3_thread_send", "parameters": args}}, "codex"},
		{"Grok, wrapper with an unknown field", "grok", m{"toolName": "use_tool", "toolInput": m{"tool": "t3-code__t3_thread_launch", "payload": args}}, "cannot be read"},
		{"Grok, wrapper without a field for the arguments", "grok", m{"toolName": "use_tool", "toolInput": m{"tool": "t3-code__t3_thread_send", "threadId": "x", "message": "x"}}, "cannot be read"},
		{"Grok, STOP with an attachment", "grok", m{"toolName": "send_message", "toolInput": m{"message": "STOP", "attachments": []m{{"id": "x"}}}}, `"decision":"deny"`},
		{"Grok, wrapper of T3 Code", "grok", m{"toolName": "t3-code__tool_call", "toolInput": m{"name": "t3_thread_send", "arguments": args}}, `"decision":"deny"`},
		{"Grok, wrapper with the name of an agent", "grok", m{"toolName": "use_tool", "toolInput": m{"name": "review-agent", "tool": "t3-code__t3_thread_send", "input": args}}, "codex"},
		{"Grok, two wrappers and a second name", "grok", m{"toolName": "use_tool", "toolInput": m{"name": "review-agent", "tool": "t3-code__tool_call",
			"input": m{"name": "t3_thread_send", "arguments": args}}}, `"decision":"deny"`},
		{"Grok, short name", "grok", m{"toolName": "spawn", "toolInput": m{"prompt": "x"}}, `"decision":"deny"`},
		{"Grok, STOP with a second text", "grok", m{"toolName": "send_message", "toolInput": m{"message": "STOP", "text": "New task"}}, `"decision":"deny"`},
		{"Grok, message in camel case", "grok", m{"toolName": "SendInput", "toolInput": m{"input": "x"}}, `"decision":"deny"`},
		{"Grok, message under another name", "grok", m{"toolName": "subagent_send_message", "toolInput": m{"message": "x"}}, `"decision":"deny"`},
		{"Grok, name of a Claude tool", "grok", m{"toolName": "SendMessage", "toolInput": m{"message": "x"}}, `"decision":"deny"`},
		{"Grok, schedule", "grok", m{"toolName": "RemoteTrigger", "toolInput": m{"action": "create"}}, `"decision":"deny"`},
		{"Grok sub-agent", "grok", m{"toolName": "spawn_subagent", "toolInput": m{"prompt": "x"}}, `"decision":"deny"`},
		{"Grok sub-agent, other name", "grok", m{"toolName": "Task", "toolInput": m{"prompt": "x"}}, `"decision":"deny"`},
		{"Grok message", "grok", m{"toolName": "send_subagent_message", "toolInput": m{"message": "x"}}, `"decision":"deny"`},
		{"Muse", "muse", m{"tool_name": "mcp__t3-code__t3_thread_send", "tool_input": args}, `"permissionDecision":"deny"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, answer := ask(t, c.harness, c.input); !strings.Contains(answer, c.answer) {
				t.Errorf("want %s, got %s", c.answer, answer)
			}
		})
	}
	// The other pool of the same subscription has its own quota.
	if refused, answer := ask(t, "antigravity", m{"modelName": "Claude Opus 5.5", "toolCall": m{"name": "invoke_subagent", "args": m{}}}); refused {
		t.Errorf("the Claude pool has enough left: %s", answer)
	}
	if refused, answer := ask(t, "vibe", m{"tool_name": "mcp_t3_code.tool_call", "tool_input": m{"name": "t3_thread_read", "arguments": args}}); refused {
		t.Errorf("reading through the wrapper is no start: %s", answer)
	}
	for _, input := range []m{
		{"toolName": "send_subagent_message", "toolInput": m{"message": "STOP"}},
		{"toolName": "get_command_or_subagent_output", "toolInput": m{"id": "x"}},
		{"toolName": "TaskStop", "toolInput": m{"id": "x"}},
		{"toolName": "getTask", "toolInput": m{"id": "x"}},
		{"toolName": "chat__send_message", "toolInput": m{"message": "x"}},
		{"toolName": "kill_task", "toolInput": m{"id": "x"}},
		{"toolName": "tracker__create_task", "toolInput": m{"title": "x"}},
		{"toolName": "t3-code__t3_thread_read", "toolInput": args},
	} {
		if refused, answer := ask(t, "grok", input); refused {
			t.Errorf("%s is no start: %s", input["toolName"], answer)
		}
	}
	for harness, input := range map[string]m{
		"codex":       {"tool_name": "mcp__chat__send_message", "tool_input": m{"message": "x"}},
		"antigravity": {"toolCall": m{"name": "call_mcp_tool", "args": m{"ServerName": "chat", "ToolName": "send_message", "Arguments": m{"message": "x"}}}},
	} {
		if refused, answer := ask(t, harness, input); refused {
			t.Errorf("another server's tool with the same name is no start: %s", answer)
		}
	}
	if refused, answer := ask(t, "claude", m{"tool_name": "SendMessage", "tool_input": m{"to": "main", "message": "Done."}}); refused {
		t.Errorf("a report to the main conversation is no start: %s", answer)
	}
	if refused, answer := ask(t, "vibe", m{"tool_name": "agents.spawn", "tool_input": m{"task": "x"}}); refused {
		t.Errorf("Mistral never reports quota and is allowed: %s", answer)
	}
}

// Antigravity can start agents on another model, and so on its other pool.
func TestStartCheckAntigravityOwnTools(t *testing.T) {
	startWorld(t, map[string]left{"codex": plenty, "claude": plenty, gemini: {session: 13, week: 60}, hosted: plenty})
	const onHosted, onGemini = "Claude Opus 5.5", "Gemini 4 Neon"
	for _, c := range []struct {
		name, caller, tool string
		args               m
		refused            bool
	}{
		{"sub-agent on the caller's model", onHosted, "invoke_subagent", m{"Prompt": "x"}, false},
		{"inherited model", onHosted, "invoke_subagent", m{"Prompt": "x", "Model": "inherit"}, false},
		{"sub-agent on the low pool", onHosted, "invoke_subagent", m{"Prompt": "x", "Model": "Gemini Neon (High)"}, true},
		{"sub-agent on a tier of the low pool", onHosted, "invoke_subagent", m{"Prompt": "x", "Model": "flash_lite"}, true},
		{"sub-agent on an unknown model", onHosted, "invoke_subagent", m{"Prompt": "x", "Model": "Brand New"}, true},
		{"list with one sub-agent on the low pool", onHosted, "invoke_subagent", m{"Subagents": []any{m{"Prompt": "x"}, m{"Prompt": "x", "Model": "pro"}}}, true},
		{"workflow, its models are unknown", onHosted, "run_workflow", m{"Script": "x"}, true},
		{"new worker", onGemini, "swarm", m{"action": "add", "name": "w", "brief": "x"}, true},
		{"new worker on the other pool", onGemini, "swarm", m{"action": "add", "name": "w", "model": "Claude Opus 5.5"}, false},
		{"move workers to the low pool", onHosted, "swarm", m{"action": "model", "name": "all", "model": "Gemini Helium (High)"}, true},
		{"unknown swarm action", onGemini, "swarm", m{"action": m{}}, true},
		{"stop a worker", onGemini, "swarm", m{"action": "kill", "name": "w"}, false},
		{"message to an agent on an unknown model", onHosted, "send_message", m{"Recipient": "a", "Message": "x"}, true},
		{"stop message", onGemini, "send_message", m{"Recipient": "a", "Message": "STOP"}, false},
		{"list sub-agents", onGemini, "manage_subagents", m{"Action": "list"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			refused, answer := ask(t, "antigravity", m{"modelName": c.caller, "toolCall": m{"name": c.tool, "args": c.args}})
			if refused != c.refused {
				t.Errorf("refused = %v, want %v: %s", refused, c.refused, answer)
			}
		})
	}
	t.Run("refresh", func(t *testing.T) {
		startWorld(t, map[string]left{gemini: {session: 80, week: 80, age: 90}})
		if refused, answer := ask(t, "antigravity", m{"modelName": onGemini, "toolCall": m{"name": "invoke_subagent", "args": m{"Prompt": refreshText}}}); refused {
			t.Error(answer)
		}
	})
}

// If the pool is unknown, planned work must wait for the last pool, and for missing data.
func TestStartCheckLaterStartOnAnUnknownPool(t *testing.T) {
	at := func(minutes float64) *string { s := epochToISO(1e6 + minutes*60); return &s }
	pool := func(id string, percent float64, reset *string) Window {
		age, p := int64(60), pyFloat(percent)
		return Window{ID: id, RemainingPercent: &p, ResetsAt: reset, age: &age}
	}
	later := 1e6 + 180*60.0
	for _, c := range []struct {
		name    string
		windows []Window
		allow   bool
	}{
		{"after both resets", []Window{pool("gemini-5h", 13, at(120)), pool("3p-5h", 13, at(150))}, true},
		{"before the first pool resets", []Window{pool("gemini-5h", 13, at(240)), pool("3p-5h", 13, at(120))}, false},
		{"before the second pool resets", []Window{pool("gemini-5h", 13, at(120)), pool("3p-5h", 13, at(240))}, false},
		{"a reset is unknown", []Window{pool("gemini-5h", 13, nil), pool("3p-5h", 13, at(120))}, false},
		{"a pool has no data", []Window{pool("gemini-5h", 13, at(120))}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			snaps := newProviderMap()
			snaps.Set("antigravity", Snapshot{Provider: "antigravity", Windows: c.windows})
			checker := &startChecker{collect: func([]string) (*Report, error) {
				return &Report{GeneratedAt: epochToISO(1e6), Providers: snaps}, nil
			}}
			if d := checker.decide(workStart{Provider: "antigravity", Later: &later}); d.Allow != c.allow {
				t.Errorf("allow = %v, want %v: %s", d.Allow, c.allow, d.Reason)
			}
		})
	}
}

func TestStartCheckRefusesWhatItCannotRead(t *testing.T) {
	startWorld(t, world(plenty))
	for _, raw := range []string{"", "not json", "[]", "{}", `{"tool_name":""}`} {
		if refused, answer := ask(t, "codex", raw); !refused {
			t.Errorf("%q was allowed: %s", raw, answer)
		}
	}
	if refused, answer := ask(t, "brand-new-tool", send("claude-thread", "x")); !refused {
		t.Errorf("an unknown agent tool was allowed: %s", answer)
	}
	// Without T3 Code's data nobody knows which subscription a thread uses.
	newFixture(t)
	expect(t, true, send("codex-thread", "New task"))
}
