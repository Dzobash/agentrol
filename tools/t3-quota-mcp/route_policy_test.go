package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRouteGroupsAndBoundaryTies(t *testing.T) {
	plan := func(pace, session pyFloat) targetState {
		q := targetState{state: "ok", target: DispatchTarget{WeeklyPace: &pace}}
		if session != 0 {
			q.target.SessionPercent = &session
		}
		return q
	}
	for _, tc := range []struct {
		own, session, other, third pyFloat
		want                       string
	}{
		{20, 51, -15, -20, "claude"},
		{21, 50, -15, -20, "claude"},
		{21, 51, -15, -20, "codex"},
		{21, 0, -15, -20, "codex"},
		{-15, 50, -16, -16, "codex"},
		{-40, 50, -25, -16, "claude"}, // both inside the band, row order
		{-40, 50, -27, -16, gemini},
		{0, 60, 6.1, 16.1, "claude"}, // the edge of the band counts
	} {
		s := routeState{own: "codex", quota: map[string]targetState{
			"codex": plan(tc.own, tc.session), "claude": plan(tc.other, 80), gemini: plan(tc.third, 80),
		}}
		c := chooseRoute(job{kind: "lead"}, s)
		if c.Plan != tc.want || c.Plan == "claude" && len(c.Routes) != 2 {
			t.Errorf("%+v got %+v", tc, c)
		}
	}
}

func TestRouteDataOverflowAndMaker(t *testing.T) {
	ok := targetState{state: "ok"}
	s := routeState{own: "codex", quota: map[string]targetState{"claude": ok, "mistral-vibe": ok, "cursor": ok}}
	for line, count := range map[string]int{
		"JOB: build; risk=normal":                            3,
		"JOB: build; risk=normal; scope=public":              4,
		"JOB: build; risk=normal; scope=approved:m5-flash":   4,
		"JOB: build; risk=normal; scope=approved:m5-nano":    3,
		"JOB: build; risk=critical":                          0,
		"JOB: review; risk=normal; authors=Anthropic":        0,
		"JOB: second; risk=critical; authors=Mistral":        2,
		"JOB: opinion; risk=normal; seat=grok":               0,
		"JOB: opinion; risk=normal; seat=grok; scope=public": 1,
	} {
		j, err := parseJob(line)
		if err != nil {
			t.Fatal(err)
		}
		if c := chooseRoute(j, s); len(c.Routes) != count {
			t.Errorf("%s got %+v", line, c)
		}
	}
	j, _ := parseJob("JOB: council-core; risk=high; authors=Anthropic; seat=opus")
	if chooseRoute(j, s).Plan != "claude" {
		t.Fatal("council advice refused")
	}
	old := policy.Overflow
	defer func() { policy.Overflow = old }()
	policy.Overflow = []string{"haiku", "glm", "deepseek", "large4"}
	if c := chooseRoute(job{kind: "build"}, s); len(c.Routes) != 3 {
		t.Errorf("all overflow routes: %+v", c)
	}
	delete(s.quota, "mistral-vibe")
	if c := chooseRoute(job{kind: "build"}, s); c.Plan != "claude" {
		t.Errorf("missing overflow: %+v", c)
	}
}

func TestRouteReviewEvidence(t *testing.T) {
	for path, risk := range map[string]string{
		"AGENTS.md": "high", ".agents/routing.md": "high", ".github/workflows/test.yml": "high",
		".grok/a": "high", ".cursor/b": "high", "permissions.go": "high", ".agents/hooks/quota-start.sh": "critical", "tools/check.py": "critical",
		"tools/t3-quota-mcp/main.go": "critical", "docs/file.md": "low",
	} {
		j := job{kind: "review", risk: "low", authors: []string{"Google"}}
		evidence := applyEvidence(&j, policy.Models["astra"].Trailer+"\n"+policy.Models["hosted-opus"].Trailer, path+"\x00")
		if j.risk != risk || evidence == "stated only" || strings.Join(j.authors, ",") != "Google,OpenAI,Anthropic" {
			t.Errorf("%s got %+v", path, j)
		}
	}
	j := job{kind: "review", risk: "security", base: "aaaaaaa", head: "bbbbbbb"}
	t.Chdir(t.TempDir())
	applyEvidence(&j, "", "hooks/a")
	if source, err := reviewEvidence(&j); err != nil || source != "stated only" || j.risk != "security" {
		t.Errorf("unknown commits: %s %v", source, err)
	}
}

func TestRouteBooking(t *testing.T) {
	routeWorld(t, map[string]left{"codex": plenty})
	checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: new"), true, "JOB")
	checkRoute(t, "claude", send("codex-thread", leadLine), false)
	runs(t, doneRun, `INSERT INTO orchestration_v2_projection_runs VALUES
		('codex-thread',unixepoch()-90,NULL,'','codex','running',NULL),
		('claude-thread',datetime('now','-8 days'),NULL,'claudeAgent','','running',NULL),
		('codex-thread',unixepoch()*1000,NULL,'','codex','running',NULL)`)
	now := time.Now().UTC()
	for _, at := range []time.Time{now, now.Add(reservation)} {
		a, err := loadActivity(at, "vibe", "codex-thread")
		if err != nil || !a.active || a.running["codex"] != 1 || a.started["codex"] != 1 || a.running["claude"] != 0 || a.started["claude"] != 0 {
			t.Fatalf("run count %+v %v", a, err)
		}
	}
	checkRoute(t, "claude", send("codex-thread", "finished"), false)
	checkRoute(t, "claude", call("t3_thread_send", m{"threadId": "codex-thread", "mode": "queue", "message": "new"}), true)
}

func TestRouteOverrideIsSingleUseAndExpires(t *testing.T) {
	routeWorld(t, world(plenty))
	// Simulate an existing owner grant. Never invoke the owner command.
	now := time.Now().UTC()
	grant := routeEvent{Time: now, Kind: "override", Used: "claude"}
	if _, err := cacheFilePath(); err != nil || writeEvents([]routeEvent{grant}) != nil {
		t.Fatal("fixture grant failed")
	}
	for _, offset := range []time.Duration{-time.Second, keyLife} {
		if a, err := loadActivity(now.Add(offset), "codex", ""); err != nil || a.override != "" {
			t.Error("expired or future grant was accepted")
		}
	}
	job := launch(leadLine, "claudeAgent", "claude-sonnet-5-6", "effort", "high")
	checkRoute(t, "vibe", launch(leadLine, "claudeAgent", "claude-haiku-5-5", "effort", "high"), true)
	checkRoute(t, "vibe", job, false)
	checkRoute(t, "vibe", job, true, "gpt-6.2-sol")
}

func TestRouteVersionsAndTimeout(t *testing.T) {
	f := newFixture(t)
	replacement := filepath.Join(f.home, "replacement")
	if err := os.WriteFile(replacement, []byte("other build"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][2]string{{programPath, replacement}, {replacement, programPath}} {
		message, _ := json.Marshal(versions(paths[0], paths[1]))
		for _, want := range []string{"restart T3 Code", policyID, runningBuild} {
			if !bytes.Contains(message, []byte(want)) {
				t.Errorf("missing %s", want)
			}
		}
	}
	var out bytes.Buffer
	if _, err := cacheFilePath(); err != nil {
		t.Fatal(err)
	}
	if routeAnswer("claude", &out, time.Millisecond, nil) != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "timed out") || strings.Contains(out.String(), "allow") {
		t.Fatal("hook must deny cleanly on timeout")
	}
	if _, err := os.Stat(routeLog()); !os.IsNotExist(err) {
		t.Fatal("timeout wrote without lock")
	}
}
