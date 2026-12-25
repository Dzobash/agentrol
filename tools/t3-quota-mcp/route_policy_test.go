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
		{20, 51, 10, -20, "claude"},
		{21, 50, 11, -20, "claude"},
		{21, 51, 11, -20, "codex"},
		{21, 0, 11, -20, "codex"},
		// The own plan also joins when it is more than 10 points above the best other one (ADR 0013).
		{-1, 51, -14.9, -20, "codex"},
		{-1, 0, -14.9, -20, "codex"},
		{-1, 50, -14.9, -20, "claude"},
		{-8, 51, -14, -20, "claude"},
		{-5, 51, -15, -20, "claude"}, // exactly 10 is not enough
		{-4.9, 51, -15, -20, "codex"},
		{-1, 51, -20, -9, gemini},     // the best other plan counts
		{-1, 50, -15.1, -20, "codex"}, // no other plan is at -15 or higher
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
		"JOB: build; risk=normal":                     4,
		"JOB: build; risk=critical":                   0,
		"JOB: review; risk=normal; authors=Anthropic": 0,
		"JOB: review; risk=normal; authors=none":      1,
		"JOB: second; risk=critical; authors=Mistral": 2,
		"JOB: second; risk=critical; authors=none":    4,
		"JOB: opinion; risk=normal; seat=grok":        1,
		"JOB: opinion; risk=normal; seat=m5-flash":    1,
		// m5-flash and m5-nano get no hole that is not fixed yet (ADR 0012).
		"JOB: second; risk=security; authors=none":   3,
		"JOB: docs; risk=security":                   1,
		"JOB: bulk; risk=security":                   1,
		"JOB: opinion; risk=security; seat=m5-flash": 0,
		"JOB: security-search; risk=security":        1,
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
	policy.Overflow = []string{"haiku", "glm", "deepseek", "m5-flash", "large4"}
	if c := chooseRoute(job{kind: "build"}, s); len(c.Routes) != 4 {
		t.Errorf("all overflow routes: %+v", c)
	}
	delete(s.quota, "mistral-vibe")
	if c := chooseRoute(job{kind: "build"}, s); c.Plan != "claude" {
		t.Errorf("missing overflow: %+v", c)
	}
}

// Every route on Mistral Vibe shares one plan, so the order of the row decides which one is recommended first.
func TestRouteBuildOnVibe(t *testing.T) {
	s := routeState{own: "claude", quota: map[string]targetState{"mistral-vibe": {state: "ok"}}}
	c := chooseRoute(job{kind: "build", risk: "normal"}, s)
	if len(c.Routes) == 0 || c.Routes[0].Model != "mistral-5-0-flash" || c.Routes[0].Effort != "max" {
		t.Errorf("got %+v", c)
	}
}

func TestRouteReviewEvidence(t *testing.T) {
	for path, risk := range map[string]string{
		"AGENTS.md": "high", ".agents/routing.md": "high", ".github/workflows/test.yml": "high",
		".grok/a": "high", ".cursor/b": "high", "permissions.go": "high", ".agents/hooks/quota-start.sh": "critical", "tools/check.py": "critical",
		"tools/t3-quota-mcp/main.go": "critical", "docs/file.md": "low",
		".githooks/pre-commit": "critical", ".claude/settings.json": "critical", ".codex/hooks.json": "critical",
		".agents/hooks.json": "critical", ".vibe/hooks.toml": "critical", ".cursor/hooks.json": "critical",
		".grok/hooks/quota-start.json": "critical", "docs/webhook.md": "low", "quota.txt": "low",
		"docs/privacy.md": "low", "scanner_test.go": "low",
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
		('codex-thread',unixepoch()-1,NULL,'','codex','running',NULL),
		('codex-thread',unixepoch()*1000,NULL,'','codex','queued',NULL)`)
	now := time.Now().UTC()
	for _, at := range []time.Time{now, now.Add(reservation)} {
		a, err := loadActivity(at, "vibe", "codex-thread")
		if err != nil || a.working != "codex" || a.running["codex"] != 1 || a.started["codex"] != 1 || a.running["claude"] != 0 || a.started["claude"] != 0 {
			t.Fatalf("run count %+v %v", a, err)
		}
	}
	checkRoute(t, "claude", send("codex-thread", "finished"), false)
	checkRoute(t, "claude", call("t3_thread_send", m{"threadId": "codex-thread", "mode": "queue", "message": "new"}), true)
}

// A queued run holds a slot, but no turn is running that could receive a plain message.
func TestRouteOnlyAWorkingThreadTakesAPlainMessage(t *testing.T) {
	for status, refused := range map[string]bool{"running": false, "queued": true, "": true, "something-new": true} {
		routeWorld(t, map[string]left{"codex": plenty})
		runs(t, `INSERT INTO orchestration_v2_projection_runs VALUES ('codex-thread',unixepoch()-5,NULL,'','codex','`+status+`',NULL)`)
		for _, tool := range []string{"t3_thread_send", "t3_thread_send_attachments"} {
			for _, mode := range []string{"", "auto", "steer"} {
				args := m{"threadId": "codex-thread", "message": "Start a new PR"}
				if mode != "" {
					args["mode"] = mode
				}
				checkRoute(t, "claude", call(tool, args), refused)
			}
		}
		checkRoute(t, "claude", send("codex-thread", "FOLLOW-UP: fix"), false)
		if a, err := loadActivity(time.Now(), "claude", "codex-thread"); err != nil || a.running["codex"] != 1 {
			t.Errorf("%q holds %d slots (%v)", status, a.running["codex"], err)
		}
	}
}

// Two slots: another thread has one, and codex-thread the other. Its own slot never stands in its way.
func TestRouteThreadIsCountedOnce(t *testing.T) {
	booked := func(want int) {
		t.Helper()
		a, err := loadActivity(time.Now(), "claude", "")
		if err != nil || a.running["codex"] != want {
			t.Fatalf("want %d slots, got %d (%v)", want, a.running["codex"], err)
		}
	}
	const other = `INSERT INTO orchestration_v2_projection_runs VALUES ('other',unixepoch()-50,NULL,'','codex','running',NULL)`
	const queued = `INSERT INTO orchestration_v2_projection_runs VALUES ('codex-thread',unixepoch(),NULL,'','codex','queued',NULL)`
	job := call("t3_thread_send", m{"threadId": "codex-thread", "mode": "queue", "message": leadLine})
	for _, cancel := range []string{ // T3 keeps a cancelled run, or removes it.
		`UPDATE orchestration_v2_projection_runs SET status='cancelled', completed_at=unixepoch() WHERE status='queued'`,
		`DELETE FROM orchestration_v2_projection_runs WHERE status='queued'`,
	} {
		for _, first := range []string{doneRun, strings.Replace(doneRun, "completed", "running", 1)} {
			routeWorld(t, map[string]left{"codex": plenty})
			runs(t, other, first)
			checkRoute(t, "claude", job, false)
			booked(2)
			runs(t, queued)
			booked(2)
			checkRoute(t, "claude", call("t3_queue", m{"action": "cancel", "threadId": "codex-thread"}), false)
			runs(t, cancel)
			checkRoute(t, "claude", job, false)
			booked(2)
			runs(t, queued)
			booked(2)
			checkRoute(t, "claude", solJob(leadLine), true, "full")
		}
	}
	// Two other threads hold both slots, so a job here would be a third one.
	routeWorld(t, map[string]left{"codex": plenty})
	runs(t, other, strings.Replace(other, "'other'", "'another'", 1), doneRun)
	checkRoute(t, "claude", job, true, "full")
	// The caller keeps its own slot.
	routeWorld(t, map[string]left{"codex": plenty})
	runs(t, queued)
	a, err := loadActivity(time.Now(), "codex", "codex-thread")
	if s := a.forThread(threadKey("codex-thread", "codex"), "codex"); err != nil || s.running["codex"] != 1 || a.running["codex"] != 1 {
		t.Errorf("caller lost its slot: %v (%v)", s.running, err)
	}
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

func TestRouteRiskAndOpinion(t *testing.T) {
	s := routeState{own: "cursor", quota: map[string]targetState{}, running: map[string]int{}}
	for plan := range policy.Limits {
		s.quota[plan] = targetState{state: "ok"}
	}
	for _, risk := range []string{"high", "critical", "security"} {
		for _, kind := range []string{"docs", "explore", "browser", "visual", "translate", "news", "bulk", "coordinator", "research"} {
			if c := chooseRoute(job{kind: kind, risk: risk}, s); c.Plan == "" {
				t.Errorf("%s %s refused: %s", risk, kind, c.Reason)
			}
		}
		if c := chooseRoute(job{kind: "build", risk: risk}, s); c.Plan != "" || !strings.Contains(c.Reason, "hard-lead") {
			t.Errorf("unsafe build: %+v", c)
		}
	}
	for _, seat := range []string{"opus", "astra", "neon"} {
		c := chooseRoute(job{kind: "opinion", risk: "normal", seat: seat}, s)
		if len(c.Routes) != 2 || c.Routes[0].Effort != "medium" || c.Routes[1].Effort != "high" {
			t.Errorf("%s efforts: %+v", seat, c)
		}
	}
	s.running["mistral-vibe"] = 2
	j := job{kind: "opinion", seat: "glm"}
	if chooseRoute(j, s).Plan != "mistral-vibe" || chooseRoute(job{kind: "council-extra", seat: "glm"}, s).Plan != "" {
		t.Error("third slot is for opinions only")
	}
	s.running["mistral-vibe"]++
	if chooseRoute(j, s).Plan != "" {
		t.Error("fourth seat")
	}
}

func TestRouteMakerException(t *testing.T) {
	ok := targetState{state: "ok"}
	s := routeState{own: "claude", quota: map[string]targetState{"codex": ok, "claude": ok, "mistral-vibe": ok, "cursor": ok}}
	for _, kind := range []string{"review", "hard-review"} {
		j := job{kind: kind, authors: []string{"OpenAI", "Anthropic"}}
		for _, state := range []string{"", "unknown", "busy"} {
			s.quota[gemini] = targetState{state: state}
			if c := chooseRoute(j, s); c.Plan != "" || !strings.Contains(c.Reason, gemini) {
				t.Errorf("%s waived independence on %q: %+v", kind, state, c)
			}
		}
		s.quota[gemini] = targetState{state: "low"}
		if c := chooseRoute(j, s); c.Plan != "codex" || !strings.Contains(c.Reason, "review and PR") {
			t.Errorf("%s fallback: %+v", kind, c)
		}
		j.authors = j.authors[:1]
		s.running = map[string]int{"claude": 2}
		reset := "2099-01-01T00:00:00Z"
		s.quota[gemini] = targetState{state: "low", target: DispatchTarget{EligibleAgainAt: &reset}}
		if c := chooseRoute(j, s); c.Plan != "" || !strings.Contains(c.Reason, "Wait for a slot") {
			t.Errorf("full independent plan: %+v", c)
		}
		s.running = nil
	}
	j := job{kind: "second", authors: []string{"Z.ai", "DeepSeek", "Mistral", "xAI"}}
	if c := chooseRoute(j, s); c.Plan != "mistral-vibe" || !strings.Contains(c.Reason, "new thread") {
		t.Errorf("second opinion: %+v", c)
	}
}

// ADR 0012. Nobody checks their own finding, so there is no same-maker exception here.
func TestRouteSecurityJobs(t *testing.T) {
	ok := targetState{state: "ok"}
	s := routeState{own: "claude", quota: map[string]targetState{"codex": ok, "mistral-vibe": ok, "cursor": ok}}
	for line, want := range map[string]string{
		"JOB: security-search; risk=security":                       "mistral-vibe",
		"JOB: security-verify; risk=security; authors=DeepSeek,xAI": "codex",
		"JOB: security-verify; risk=security; authors=OpenAI":       "",
	} {
		j, err := parseJob(line)
		if err != nil {
			t.Fatal(line, err)
		}
		if c := chooseRoute(j, s); c.Plan != want || !strings.Contains(c.Reason, "security-check/SKILL.md") || strings.Contains(c.Reason, "Wait for a slot") {
			t.Errorf("%s got %+v", line, c)
		}
	}
	for _, line := range []string{"JOB: security-verify; risk=security", "JOB: security-search; risk=security; authors=xAI",
		"JOB: security-verify; risk=security; authors=xAI; base=abcdef1; head=abcdef2", "JOB: review; risk=low; authors=none,OpenAI"} {
		if _, err := parseJob(line); err == nil {
			t.Error("accepted", line)
		}
	}
}

func TestRouteNoFittingRoute(t *testing.T) {
	s := routeState{own: "claude", quota: map[string]targetState{"codex": {state: "ok"}}}
	c := chooseRoute(job{kind: "security-verify", risk: "security", authors: []string{"OpenAI"}}, s)
	if c.Plan != "" || !strings.Contains(c.Reason, "Ask the owner") || strings.Contains(c.Reason, "council") {
		t.Errorf("security check: %+v", c)
	}
	c = chooseRoute(job{kind: "opinion", risk: "security", seat: "m5-flash"}, s)
	if !strings.Contains(c.Reason, "Leave out this council seat") {
		t.Errorf("council seat: %+v", c)
	}
}

func TestRouteOverflowNoticeAndLowReset(t *testing.T) {
	ok, reset := targetState{state: "ok"}, "2099-01-01T00:00:00Z"
	s := routeState{own: "codex", quota: map[string]targetState{"mistral-vibe": ok, gemini: ok, "claude": {state: "unknown"}}}
	if c := chooseRoute(job{kind: "build", risk: "normal"}, s); c.Plan == "" || strings.Contains(c.Reason, "claude") {
		t.Errorf("unused overflow plan named: %+v", c)
	}
	low := targetState{state: "low", target: DispatchTarget{EligibleAgainAt: &reset}}
	s.quota["mistral-vibe"], s.quota[gemini] = low, low
	s.running = map[string]int{"mistral-vibe": 2, gemini: 2}
	if c := chooseRoute(job{kind: "build", risk: "normal"}, s); !strings.Contains(c.Reason, "claude") || c.Free == "" {
		t.Errorf("want the overflow hint, and the reset of a plan that is low and full: %+v", c)
	}
}
