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

func ownerCLI(t *testing.T, ok bool, line string, contains ...string) string {
	t.Helper()
	data, err := exec.Command(testBinary, strings.Fields(line)...).CombinedOutput()
	if (err == nil) != ok {
		t.Fatalf("%s: %v %s", line, err, data)
	}
	for _, want := range contains {
		if !bytes.Contains(data, []byte(want)) {
			t.Fatalf("%s: missing %q in %s", line, want, data)
		}
	}
	return string(data)
}

func configured(t *testing.T) settings {
	t.Helper()
	cfg, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// ADR 0022. Exercise the real CLI and both hooks on the same made-up T3 data.
func TestWeeklyOwnerControl(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {55, 4, 0}})
	input := leadJob(leadLine)
	plain := func(deny bool) {
		t.Helper()
		if got, answer := ask(t, "claude", input); got != deny {
			t.Fatalf("want deny=%v: %s", deny, answer)
		}
	}
	plain(true)
	checkRoute(t, "claude", input, true)
	ownerCLI(t, true, "override weekly codex")
	cfg := configured(t)
	end := cfg.Expires["codex"]
	if !end.After(time.Now()) || end.After(time.Now().Add(73*time.Hour)) {
		t.Fatal(end)
	}
	for _, line := range []string{"doctor", "starts", "status", "--dispatch --provider codex --no-live-probe"} {
		ownerCLI(t, true, line, end.Format(time.RFC3339))
	}
	ownerCLI(t, true, "doctor", cfg.hash())
	plain(false)
	if c := previewRoute(m{"caller": "claude", "job": leadLine}); c.Plan != "codex" {
		t.Fatal(c)
	}
	checkRoute(t, "claude", input, false)
	if value, from := cfg.weekly("codex", end); value != defaultWeeklyMin || from != "default" {
		t.Fatal("override survived reset")
	}
	ownerCLI(t, true, "override codex")
	ownerCLI(t, true, "override weekly codex clear")
	plain(true)
	checkRoute(t, "claude", input, true)
	a, err := loadActivity(time.Now(), "", "", "")
	if err != nil || a.override != "codex" {
		t.Fatal("weekly command consumed the one-start preference", err)
	}
}

func TestWeeklyPoolAgeAndResetStatus(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {80, 5, 30}})
	ownerCLI(t, true, "override weekly codex")

	now := time.Now().UTC().Truncate(time.Second)
	expiry := now.Add(time.Hour)
	future, past := expiry.Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339)
	fresh, old := int64(60), int64(7200)
	left := pyFloat(5)
	pm := newProviderMap()
	pm.Set("antigravity", Snapshot{Stale: true, Windows: []Window{
		{ID: "gemini-weekly", RemainingPercent: &left, ResetsAt: &future, age: &fresh},
		{ID: "gemini-5h", RemainingPercent: &left, ResetsAt: &past, age: &fresh},
		{ID: "3p-weekly", RemainingPercent: &left, ResetsAt: &future, age: &old},
	}})
	d := buildDispatchReport(&Report{GeneratedAt: now.Format(time.RFC3339), Providers: pm}, 0, 0, true)
	g := target(t, d, gemini)
	if end, err := weeklyResetFor(g, now); err != nil || !end.Equal(expiry) {
		t.Fatal("old sibling blocked a fresh pool", end, err)
	}
	if _, err := weeklyResetFor(target(t, d, hosted), now); err == nil {
		t.Fatal("accepted old pool")
	}
	if got := reading(g, "session", g.SessionPercent); got != "100% / Unknown" {
		t.Fatal("reset session displayed as", got)
	}
}

func TestWeeklyOwnerLimits(t *testing.T) {
	for name, q := range map[string]left{"empty": {80, 0, 0}, "session": {15, 5, 0}, "lockout": {80, 4, 0}} {
		t.Run(name, func(t *testing.T) {
			routeWorld(t, map[string]left{"codex": q})
			ownerCLI(t, true, "override weekly codex")
			if name == "lockout" {
				runs(t, `UPDATE orchestration_v2_projection_threads SET payload_json='{"lastErrorClass":"usage_limit","usageLimitResetAt":"2099-01-01T00:00:00Z"}' WHERE thread_id='codex-thread'`)
			}
			if deny, _ := ask(t, "claude", leadJob(leadLine)); !deny {
				t.Fatal("weekly override bypassed", name)
			}
			checkRoute(t, "claude", leadJob(leadLine), true)
		})
	}
	routeWorld(t, map[string]left{"codex": {80, 5, 61}})
	for _, plan := range []string{"codex", "claude", "missing", "global", "mistral-vibe"} {
		ownerCLI(t, false, "override weekly "+plan)
	}
}

func TestOwnerSettings(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {45, 50, 0}})
	ownerCLI(t, true, "status", "15% default", "10% default", "<=40% -> 1 default", "Unknown", "N/A", settingsPath())
	ownerCLI(t, true, "floor codex 5h 46")
	ownerCLI(t, true, "floor codex weekly 5")
	ownerCLI(t, true, "floor global weekly 20", "Cleared plan values: [codex]")
	ownerCLI(t, true, "status", "46% plan", "20% global")
	info, err := os.Stat(settingsPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("expected 0600", err)
	}
	ownerCLI(t, true, "floor codex 5h reset")
	ownerCLI(t, true, "cap codex 50 1")
	runs(t, strings.Replace(doneRun, "completed", "running", 1))
	checkRoute(t, "claude", leadJob(leadLine), true, "50%", "1 slot")
	ownerCLI(t, true, "cap global off", "Cleared plan values: [codex]")
	ownerCLI(t, true, "status", "off global")
	ownerCLI(t, true, "cap codex 50 2")
	checkRoute(t, "claude", leadJob(leadLine), false)
	ownerCLI(t, true, "cap codex reset")
	ownerCLI(t, true, "cap global reset")
	for _, plan := range []string{"cursor", "mistral-vibe"} {
		ownerCLI(t, false, "floor "+plan+" 5h 5", "no 5-hour")
		ownerCLI(t, false, "cap "+plan+" off", "no 5-hour")
	}
	for _, line := range []string{"floor global weekly 100", "floor global weekly -1", "floor codex 5h NaN", "cap codex 50 0", "cap global 101 2", "cap missing off"} {
		ownerCLI(t, false, line)
	}
	log, err := os.ReadFile(routeLog())
	if err != nil || !bytes.Contains(log, []byte("weekly floor 20%")) || !bytes.Contains(log, []byte("cap off")) {
		t.Fatal("missing audit events", err)
	}
}

func TestOwnerMistral(t *testing.T) {
	routeWorld(t, nil)
	enterMistral(t, "75", 5)
	ownerCLI(t, true, "floor mistral-vibe weekly 25")
	cmd := "--dispatch --no-live-probe --provider mistral-vibe --compact"
	ownerCLI(t, true, cmd, `"blocked":[{"target":"mistral-vibe"`)
	ownerCLI(t, true, "override weekly mistral-vibe")
	ownerCLI(t, true, cmd, `"can_start":["mistral-vibe"]`)
	enterMistral(t, "100", 5)
	ownerCLI(t, true, cmd, `"blocked":[{"target":"mistral-vibe"`)
}

func TestOwnerGuardAndDamagedSettings(t *testing.T) {
	f := routeWorld(t, map[string]left{"codex": plenty})
	t.Setenv("XDG_CONFIG_HOME", "")
	if settingsPath() != filepath.Join(f.home, ".config", "t3-quota-mcp", "settings.json") {
		t.Fatal("wrong fallback")
	}
	t.Setenv("T3CODE_THREAD_ID", "test")
	for _, line := range []string{"floor global weekly 0", "cap global off", "override weekly codex", "override codex", "mistral clear"} {
		ownerCLI(t, false, line, "Owner only")
	}
	t.Setenv("T3CODE_THREAD_ID", "")
	ownerCLI(t, true, "floor codex weekly 30")
	for _, data := range []string{"{", `{"version":2}`, `{"version":1,"5h":{},"weekly":{"codex":null},"caps":{},"weekly_overrides":{}}`} {
		if err := os.WriteFile(settingsPath(), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		ownerCLI(t, false, "status", "WARNING")
		ownerCLI(t, false, "doctor", "WARNING")
		ownerCLI(t, false, "cap global off")
		if deny, msg := ask(t, "claude", leadJob(leadLine)); !deny || !strings.Contains(msg, "doctor") {
			t.Fatal("plain hook should explain corrupt settings", msg)
		}
		if c := previewRoute(m{"caller": "claude", "job": leadLine}); c.Plan != "" || !strings.Contains(c.Reason, "doctor") {
			t.Fatal("preview should explain corrupt settings", c)
		}
		checkRoute(t, "claude", leadJob(leadLine), true, "settings")
	}
}

func TestOwnerConcurrentUpdatesAndExpiry(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {80, 5, 0}})
	cmds := []*exec.Cmd{
		exec.Command(testBinary, "floor", "claude", "weekly", "8"),
		exec.Command(testBinary, "cap", "codex", "off"),
		exec.Command(testBinary, "override", "weekly", "codex"),
	}
	for _, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	cfg := configured(t)
	if _, ok := cfg.Caps["codex"]; !ok || cfg.Weekly["claude"] != 8 || cfg.Expires["codex"].IsZero() {
		t.Fatal("lost concurrent update")
	}
	cfg.Expires["codex"] = time.Now().Add(-time.Second)
	data, err := json.Marshal(cfg)
	if err != nil || writeFileAtomic(settingsPath(), data) != nil {
		t.Fatal("cannot simulate reset")
	}
	checkRoute(t, "claude", leadJob(leadLine), true)
	if deny, _ := ask(t, "claude", leadJob(leadLine)); !deny {
		t.Fatal("expired override still active")
	}
	if err := os.Chmod(settingsPath(), 0o644); err != nil {
		t.Fatal(err)
	}
	ownerCLI(t, false, "doctor", "0600")
	checkRoute(t, "claude", leadJob(leadLine), true, "settings")
}

func TestDispatchCallerCanOnlyTighten(t *testing.T) {
	routeWorld(t, map[string]left{"codex": {25, 20, 0}})
	const request = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"check_dispatch_eligibility","arguments":{"providers":["codex"],"session_min_remaining_percent":0,"weekly_min_remaining_percent":0}}}`
	for _, line := range []string{"floor codex 5h 25", "floor codex weekly 20", "floor codex 5h 0", "floor codex weekly 0"} {
		ownerCLI(t, true, line)
		var out bytes.Buffer
		if err := serveMCPStdioWithProbe(strings.NewReader(request+"\n"), &out, false); err != nil {
			t.Fatal(err)
		}
		var response struct {
			Result struct{ Content []struct{ Text string } }
		}
		var d DispatchReport
		if json.Unmarshal(out.Bytes(), &response) != nil || len(response.Result.Content) != 1 ||
			json.Unmarshal([]byte(response.Result.Content[0].Text), &d) != nil {
			t.Fatal(out.String())
		}
		if (len(d.Blocked) == 1) != (line != "floor codex weekly 0") {
			t.Fatal(line, out.String())
		}
	}
}
