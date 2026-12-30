package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// ADR 0021: a full plan is still independent, even when its one slot is a review.
func TestLowSessionReviewSlots(t *testing.T) {
	session := pyFloat(40)
	reset := "2030-01-01T10:00:00Z"
	q := targetState{state: "ok", target: DispatchTarget{SessionPercent: &session, Windows: []DispatchWindow{
		{Kind: "weekly", ResetsAt: new(string)},
		{Kind: "session", RemainingPercent: 40, ResetsAt: &reset},
	}}}
	s := routeState{own: "codex", running: map[string]int{"codex": 1}, quota: map[string]targetState{
		"codex": q, "claude": q, gemini: {state: "low"},
	}}
	j, err := parseJob("JOB: review; risk=normal; authors=OpenAI; lead=OpenAI")
	if err != nil {
		t.Fatal(err)
	}
	if c := chooseRoute(j, s); c.Plan != "claude" {
		t.Fatalf("lead needs an independent reviewer: %+v", c)
	}
	s.running["claude"] = 1
	if c := chooseRoute(j, s); c.Plan != "" || !strings.Contains(c.Reason, "1 slot") ||
		!strings.Contains(c.Reason, "40%") || !strings.Contains(c.Reason, reset) {
		t.Fatalf("second review should wait: %+v", c)
	}
	session = 40.1
	if c := chooseRoute(j, s); c.Plan != "claude" {
		t.Errorf("above cap threshold: %+v", c)
	}
	for _, plan := range []string{"cursor", "mistral-vibe"} {
		s.running[plan] = 2
		if s.full(plan) {
			t.Errorf("%s lost its third slot without a session reading", plan)
		}
	}
}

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
		{20, 51, 15, -20, "claude"}, // ownPace is > 20 and ownLead is > 5
		{21, 50, 16, -20, "claude"},
		{21, 51, 16, -20, "codex"},
		{21, 0, 16, -20, "codex"},
		// The own plan also joins when it is more than 5 points above the best other one (ADR 0013, ADR 0016).
		{-1, 51, -14.9, -20, "codex"},
		{-1, 0, -14.9, -20, "codex"},
		{-1, 50, -14.9, -20, "claude"},
		{-10, 51, -15, -20, "claude"}, // exactly 5 is not enough
		{-9.9, 51, -15, -20, "codex"}, // more than 5 wins
		{-9, 51, -14, -20, "claude"},  // exactly 5 is not enough
		{-8.9, 51, -14, -20, "codex"}, // more than 5 wins
		{-8, 51, -14, -20, "codex"},   // 6 points ahead now wins with ownLead=5
		{-1, 51, -20, -6, gemini},     // the best other plan counts (lead is 5, not > 5)
		{-1, 50, -15.1, -20, "codex"}, // no other plan is at -15 or higher
		{-15, 50, -16, -16, "codex"},
		{-40, 50, -19, -16, "claude"}, // both inside band 3, row order
		{-40, 50, -20, -16, gemini},   // 4 points apart, outside band 3
		{-40, 50, -25, -16, gemini},   // 9 points apart, outside band 3
		{0, 60, 13.1, 16.1, "claude"}, // the edge of band 3 counts
		{0, 60, 13.0, 16.1, gemini},   // 3.1 apart is outside band 3
	} {
		s := routeState{own: "codex", quota: map[string]targetState{
			"codex": plan(tc.own, tc.session), "claude": plan(tc.other, 80), gemini: plan(tc.third, 80),
		}}
		c := chooseRoute(job{kind: "lead"}, s)
		wantRoutes := 1
		if tc.want == "codex" {
			wantRoutes = 2 // astra@medium and sol@high (ADR 0020)
		}
		if c.Plan != tc.want || len(c.Routes) != wantRoutes {
			t.Errorf("%+v got %+v", tc, c)
		}
	}
}

// ADR 0016: band is 3 points. Two plans 4 to 9 points apart pick the better pace even when it has more threads.
func TestRouteBandThreeBeatsThreadCount(t *testing.T) {
	plan := func(pace pyFloat) targetState {
		return targetState{state: "ok", target: DispatchTarget{WeeklyPace: &pace}}
	}
	for _, gap := range []pyFloat{3.1, 4, 6, 9} {
		s := routeState{
			own:     "codex",
			quota:   map[string]targetState{"claude": plan(20 - gap), gemini: plan(20)},
			started: map[string]int{"claude": 0, gemini: 10},
		}
		if c := chooseRoute(job{kind: "lead"}, s); c.Plan != gemini {
			t.Errorf("gap %.1f: better pace should win even with more threads, got %+v", gap, c)
		}
	}
	// Exactly 3 points apart stays inside the band, so fewer threads wins.
	s := routeState{
		own:     "codex",
		quota:   map[string]targetState{"claude": plan(17), gemini: plan(20)},
		started: map[string]int{"claude": 0, gemini: 10},
	}
	if c := chooseRoute(job{kind: "lead"}, s); c.Plan != "claude" {
		t.Errorf("gap 3.0: fewer threads should win inside band 3, got %+v", c)
	}
}

// ADR 0016: verify updated routing rows and no sol@max anywhere.
func TestRoutePolicyRowsAndNoSolMax(t *testing.T) {
	if slices.Contains(policy.Models["sol"].Efforts, "max") {
		t.Fatal("sol@max must be removed from sol efforts")
	}
	for kind, row := range policy.Rows {
		for _, r := range row.Routes {
			if r == "sol@max" {
				t.Errorf("row %s still lists sol@max", kind)
			}
		}
	}
	if m, eff := selection(map[string]any{
		"providerInstanceId": "codex",
		"model":              "gpt-6.2-sol",
		"options":            map[string]any{"reasoningEffort": "max"},
	}); m.Model != "" || eff != "" {
		t.Errorf("selection accepted sol@max: %+v %q", m, eff)
	}
	wantRows := map[string][]string{
		"coordinator":     {"opus@medium", "neon@medium"},
		"lead":            {"astra@medium", "sol@high", "sonnet@high", "helium@xhigh", "m5-flash@max"},
		"hard-lead":       {"opus@medium", "astra@medium", "neon@high"},
		"build":           {"m5-flash@max", "glm@high", "deepseek@high", "grok@medium", "helium@medium", "haiku@high"},
		"explore":         {"m5-flash@high", "deepseek@high", "grok@medium", "helium@medium"},
		"docs":            {"m5-flash@high", "large4@medium", "terra@medium", "sonnet@medium"},
		"research":        {"m5-flash@high", "helium@xhigh", "deepseek@high", "grok@medium", "sonnet@medium", "sol@high"},
		"visual":          {"terra@high", "opus@low", "glm-flash@high"},
		"browser":         {"terra@high", "opus@low"},
		"review":          {"sol@high", "helium@xhigh", "sonnet@high"},
		"hard-review":     {"astra@high", "neon@high", "opus@high"},
		"second":          {"m5-flash@max", "glm@high", "deepseek@high", "grok@medium"},
		"security-verify": {"sol@high", "opus@high"},
		"opinion":         {"opus@low", "sol@high", "neon@medium", "m5-flash@high", "glm@high", "deepseek@high", "grok@medium"},
	}
	for kind, want := range wantRows {
		if !slices.Equal(policy.Rows[kind].Routes, want) {
			t.Errorf("row %s = %v, want %v", kind, policy.Rows[kind].Routes, want)
		}
	}
	// ADR 0019: chooseRoute never offers Sol (or any OpenAI route) for coordinator, even when
	// Claude and Gemini are low and Codex is healthy.
	p50, p10 := pyFloat(50), pyFloat(10)
	s := routeState{
		own: "antigravity:gemini",
		quota: map[string]targetState{
			"codex":              {state: "ok", target: DispatchTarget{WeeklyPace: &p50}},
			"claude":             {state: "low", why: "weekly 4% <= 10%"},
			"antigravity:gemini": {state: "low", why: "session 10% <= 15%"},
		},
		running: map[string]int{},
	}
	if c := chooseRoute(job{kind: "coordinator", risk: "normal"}, s); c.Plan != "" {
		t.Errorf("coordinator must not fall back to Sol/Codex when Opus and Neon are low, got %+v", c)
	}
	s.quota["claude"] = targetState{state: "ok", target: DispatchTarget{WeeklyPace: &p10}}
	if c := chooseRoute(job{kind: "coordinator", risk: "normal"}, s); c.Plan != "claude" || len(c.Routes) != 1 || c.Routes[0].Model != "claude-opus-5-6" || c.Routes[0].Effort != "medium" {
		t.Errorf("coordinator should keep opus@medium, got %+v", c)
	}
}

// An empty review or lead row does not reject a high-risk review or a critical/security
// lead whose hard row is populated: the risk selects the row (hard-review, hard-lead; ADR 0020).
func TestRouteEmptyRowFallsBackToTheHardRow(t *testing.T) {
	full := policy
	defer func() { policy = full }()
	rows := maps.Clone(policy.Rows)
	rows["review"] = struct{ Routes []string }{}
	rows["lead"] = struct{ Routes []string }{}
	policy.Rows = rows
	if _, err := parseJob("JOB: review; risk=high; authors=Anthropic"); err != nil {
		t.Errorf("high-risk review refused because the review row is empty: %v", err)
	}
	for _, risk := range []string{"critical", "security"} {
		if _, err := parseJob("JOB: lead; risk=" + risk); err != nil {
			t.Errorf("%s lead refused because the lead row is empty: %v", risk, err)
		}
	}
	// A high-risk lead uses the lead row, so an empty lead row reports no route for lead.
	if _, err := parseJob("JOB: lead; risk=high"); err == nil || !strings.Contains(err.Error(), "no route for lead") {
		t.Errorf("high-risk lead with an empty lead row: %v", err)
	}
	// A job whose own row is empty still names that row.
	if _, err := parseJob("JOB: review; risk=normal; authors=Anthropic"); err == nil || !strings.Contains(err.Error(), "no route for review") {
		t.Errorf("normal-risk review with an empty review row: %v", err)
	}
	// An empty council row still says so instead of rejecting the JOB line.
	rows["council-core"] = struct{ Routes []string }{}
	if _, err := parseJob("JOB: council-core; risk=normal; authors=none; seat=opus"); err == nil || !strings.Contains(err.Error(), "no route for council-core") {
		t.Errorf("empty council row: %v", err)
	}
}

func TestRouteDataOverflowAndMaker(t *testing.T) {
	ok := targetState{state: "ok"}
	s := routeState{own: "codex", quota: map[string]targetState{"claude": ok, "mistral-vibe": ok, "cursor": ok}}
	for line, count := range map[string]int{
		"JOB: build; risk=normal":                     3,
		"JOB: build; risk=critical":                   0,
		"JOB: review; risk=normal; authors=Anthropic": 0,
		"JOB: review; risk=normal; authors=none":      1,
		"JOB: second; risk=critical; authors=Mistral": 2,
		"JOB: second; risk=critical; authors=none":    3,
		"JOB: opinion; risk=normal; seat=grok":        1,
		"JOB: opinion; risk=normal; seat=m5-flash":    1,
		// m5-flash and m5-nano get no hole that is not fixed yet (ADR 0012).
		"JOB: second; risk=security; authors=none":   2,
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
	policy.Overflow = []string{"haiku", "glm", "deepseek", "m5-flash"}
	if c := chooseRoute(job{kind: "build"}, s); len(c.Routes) != 3 {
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

func TestRouteReviewDocumentation(t *testing.T) {
	const tool = "tools/t3-quota-mcp/"
	const hookChanges = ".githooks/README.md\x00.githooks/pre-push"
	for paths, want := range map[string]string{
		tool + "README.md":                         "normal",
		tool + "README.MD":                         "normal",
		tool + "README.md.sh":                      "critical",
		tool + "TESTDATA/routing.MD":               "critical",
		tool + "sub/AGENTS.md":                     "high",
		tool + "docs/usage.txt":                    "normal",
		tool + "AGENTS.md":                         "high",
		tool + "route.go":                          "critical",
		tool + "routes.json":                       "critical",
		tool + "go.mod":                            "critical",
		tool + "go.sum":                            "critical",
		tool + "Makefile":                          "critical",
		tool + "start.sh":                          "critical",
		tool + "unknown":                           "critical",
		tool + "testdata/routing.md":               "critical",
		tool + "testdata/two-plans/input.txt":      "critical",
		tool + "README.md\x00" + tool + "route.go": "critical",
		"AGENTS.md":                                "high",
		".agents/routing.md":                       "high",
		".agents/publishing.md":                    "high",
		".agents/dependencies.md":                  "high",
		".agents/skills/council/SKILL.md":          "high",
		".agents/hooks/README.md":                  "high",
		".githooks/README.md":                      "normal",
		hookChanges:                                "critical",
		".agents/hooks/quota-start.sh":             "critical",
		".githooks/pre-push":                       "critical",
		".githooks/unknown.txt":                    "critical",
		".claude/settings.json":                    "critical",
		".github/README.md":                        "normal",
		".github/pull_request_template.md":         "high",
		".github/workflows/ci.yml":                 "high",
	} {
		j := job{kind: "review", risk: "normal"}
		applyEvidence(&j, "", paths+"\x00")
		if j.risk != want {
			t.Errorf("%q got %s, want %s", paths, j.risk, want)
		}
	}

	j := job{kind: "council-core", seat: "opus", risk: "normal", authors: []string{"OpenAI"}}
	applyEvidence(&j, "", tool+"README.md\x00")
	s := routeState{own: "codex", quota: map[string]targetState{"claude": {state: "low"}, hosted: {state: "ok"}}}
	if c := chooseRoute(j, s); c.Plan != hosted {
		t.Errorf("expected hosted Opus for a normal documentation review, got %+v", c)
	}
	applyEvidence(&j, "", tool+"README.md\x00"+tool+"route.go\x00")
	if c := chooseRoute(j, s); c.Plan != "" || len(c.Routes) != 0 {
		t.Errorf("expected no Opus stand-in for a mixed code and documentation review, got %+v", c)
	}
}

func TestRouteReviewEvidence(t *testing.T) {
	for path, risk := range map[string]string{
		"AGENTS.md": "high", ".agents/routing.md": "high", ".github/workflows/test.yml": "high",
		"gemini.md": "high", "GEMINI.md": "high",
		".grok/a": "high", ".cursor/b": "high", "permissions.go": "high", ".agents/hooks/quota-start.sh": "critical", "tools/check.py": "critical",
		"tools/copy_shared.py": "critical", "tools/test_copy_shared.py": "low",
		"tools/install_betterleaks.py": "critical", "tools/betterleaks.json": "critical",
		"tools/t3-quota-mcp/main.go": "critical", "docs/file.md": "low",
		".githooks/pre-commit": "critical", ".claude/settings.json": "critical", ".codex/hooks.json": "critical",
		".agents/hooks.json": "critical", ".vibe/hooks.toml": "critical", ".cursor/hooks.json": "critical",
		".grok/hooks/quota-start.json": "critical", "docs/webhook.md": "low", "quota.txt": "low",
		"docs/privacy.md": "low", "scanner_test.go": "low",
		".agents/skills/wizard/template.sh": "critical",
	} {
		j := job{kind: "review", risk: "low", authors: []string{"Google"}}
		evidence := applyEvidence(&j, policy.Models["astra"].Trailer+"\n"+policy.Models["hosted-opus"].Trailer+"\n"+policy.Models["grok"].Trailer, path+"\x00")
		if j.risk != risk || evidence == "stated only" || strings.Join(j.authors, ",") != "Google,OpenAI,Anthropic,xAI" {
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

// A customized catalog could capitalize the trailer address; the match ignores case.
// DeepSeek's address is the only one of its domain, so nothing else can match the line.
func TestRouteReviewTrailerAddressCaseInsensitive(t *testing.T) {
	full := policy
	defer func() { policy = full }()
	models := maps.Clone(policy.Models)
	model := models["deepseek"]
	model.Trailer = "DeepSeek V4.1 Flash <noreply@DeepSeek.com>"
	models["deepseek"] = model
	policy.Models = models
	j := job{kind: "review", risk: "low", authors: []string{"Google"}}
	source := applyEvidence(&j, "DeepSeek V4.1 Flash <noreply@deepseek.com>\n", "")
	if source == "stated only" || !slices.Contains(j.authors, "DeepSeek") {
		t.Errorf("mixed-case trailer address not matched: %+v %q", j, source)
	}
}

func TestRouteReviewOfNothing(t *testing.T) {
	t.Chdir(t.TempDir())
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=x", "GIT_AUTHOR_EMAIL=x@example.com", "GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=x@example.com"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "one")
	one := git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "two")
	two := git("rev-parse", "HEAD")
	if _, err := reviewEvidence(&job{kind: "review", base: one, head: two[:12]}); err != nil {
		t.Error(err)
	}
	if _, err := reviewEvidence(&job{kind: "review", base: two, head: two[:12]}); err == nil || !strings.Contains(err.Error(), "same commit") {
		t.Errorf("a review of nothing: %v", err)
	}
	// Identical strings are refused before git runs, even when git cannot resolve them.
	if _, err := reviewEvidence(&job{kind: "review", base: "aaaaaaa", head: "aaaaaaa"}); err == nil || !strings.Contains(err.Error(), "same commit") {
		t.Errorf("identical base and head strings: %v", err)
	}
}

// Each owner edits routes.json, so this checks only what the program itself needs from it.
func TestEmbeddedPolicyIsUsable(t *testing.T) {
	var p routingPolicy
	if err := json.Unmarshal(policyJSON, &p); err != nil || len(p.Models) == 0 || len(p.Rows) == 0 {
		t.Fatal("routes.json is empty or damaged", err)
	}
	for kind, row := range p.Rows {
		for _, r := range row.Routes {
			name, effort, _ := strings.Cut(r, "@")
			if model := p.Models[name]; !slices.Contains(model.Efforts, effort) || p.Limits[model.Plan] == 0 {
				t.Errorf("%s: %s has no known model, effort or plan", kind, r)
			}
		}
	}
}

// Somebody with only Claude and Codex, set up as the README says.
func TestRouteWithTwoPlans(t *testing.T) {
	full := policy
	defer func() { policy = full }()
	policy = readPolicy("testdata/two-plans/routes.json")
	ok, low := targetState{state: "ok"}, targetState{state: "low"}
	s := routeState{own: "claude", quota: map[string]targetState{"claude": ok, "codex": ok}}
	for line, want := range map[string]string{
		"JOB: lead; risk=normal":                                    "codex",
		"JOB: build; risk=normal":                                   "claude",
		"JOB: review; risk=high; authors=Anthropic":                 "codex",
		"JOB: review; risk=normal; authors=OpenAI":                  "claude",
		"JOB: council-core; risk=normal; authors=OpenAI; seat=opus": "claude",
		"JOB: opinion; risk=low; seat=sol":                          "codex",
	} {
		j, err := parseJob(line)
		if err != nil {
			t.Fatal(line, err)
		}
		if c := chooseRoute(j, s); c.Plan != want || strings.Contains(c.Reason, "Skipped") {
			t.Errorf("%s got %+v", line, c)
		}
	}
	// A row without any route says so, instead of explaining the JOB line.
	for line, next := range map[string]string{
		"JOB: second; risk=critical; authors=Anthropic":        "Ask the owner",
		"JOB: security-search; risk=security":                  "Ask the owner",
		"JOB: explore; risk=normal":                            "Ask the owner",
		"JOB: council-extra; risk=low; authors=none; seat=glm": "Leave out these council seats",
	} {
		if _, err := parseJob(line); err == nil || !strings.Contains(err.Error(), "This setup has no route for ") || !strings.Contains(err.Error(), next) {
			t.Errorf("%s got %v", line, err)
		}
	}
	routeWorld(t, map[string]left{"claude": plenty, "codex": plenty})
	review := solJob("JOB: second; risk=critical; authors=Anthropic")
	review["tool_input"].(m)["role"] = "review"
	raw, _ := json.Marshal(review)
	if d := checkRoutes("claude", raw); d.Allow || !strings.Contains(d.Reason, "This setup has no route for second") {
		t.Errorf("the hook hides the reason: %+v", d)
	}
	// Another maker can have written the change, although this setup has no model of it.
	for _, author := range []string{"Google", "mistral", "Z.ai", "DeepSeek", "xAI"} {
		j, err := parseJob("JOB: review; risk=high; authors=Anthropic," + author)
		if err != nil || len(j.authors) != 2 || !strings.EqualFold(j.authors[1], author) || chooseRoute(j, s).Plan != "codex" {
			t.Errorf("author %s got %+v %v", author, j, err)
		}
	}
	if _, err := parseJob("JOB: review; risk=high; authors=Gogle"); err == nil {
		t.Error("accepted a maker that does not exist")
	}
	// Old data of a plan that this setup no longer has keeps no follow-up from the low-quota exception.
	low5 := left{5, 50, 0}
	routeWorld(t, map[string]left{"claude": low5, "codex": low5, gemini: plenty})
	runs(t, doneRun)
	raw, _ = json.Marshal(send("codex-thread", "FOLLOW-UP: fix the finding"))
	if d := checkRoutes("claude", raw); !d.Allow {
		t.Errorf("a removed plan refuses the follow-up: %+v", d)
	}
	policy.Rows["hard-lead"] = struct{ Routes []string }{}
	if c := chooseRoute(job{kind: "lead", risk: "high"}, s); c.Plan != "codex" {
		t.Errorf("high-risk lead should stay on lead row when hard-lead is empty: %+v", c)
	}
	if c := chooseRoute(job{kind: "lead", risk: "critical"}, s); !strings.Contains(c.Reason, "no route for hard-lead") {
		t.Errorf("critical lead should select hard-lead: %+v", c)
	}
	// The stand-in for a low Opus seat is on a plan that this setup does not have.
	s.quota["claude"] = low
	c := chooseRoute(job{kind: "council-core", risk: "normal", seat: "opus"}, s)
	if c.Plan != "" || !strings.Contains(c.Reason, "claude low") || strings.Contains(c.Reason, "Skipped") {
		t.Errorf("missing stand-in: %+v", c)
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
		a, err := loadActivity(at, "vibe", "codex-thread", "")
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
		if a, err := loadActivity(time.Now(), "claude", "codex-thread", ""); err != nil || a.running["codex"] != 1 {
			t.Errorf("%q holds %d slots (%v)", status, a.running["codex"], err)
		}
	}
}

// Two slots: another thread has one, and codex-thread the other. Its own slot never stands in its way.
func TestRouteThreadIsCountedOnce(t *testing.T) {
	booked := func(want int) {
		t.Helper()
		a, err := loadActivity(time.Now(), "claude", "", "")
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
			checkRoute(t, "claude", leadJob(leadLine), true, "full")
		}
	}
	// Two other threads hold both slots, so a job here would be a third one.
	routeWorld(t, map[string]left{"codex": plenty})
	runs(t, other, strings.Replace(other, "'other'", "'another'", 1), doneRun)
	checkRoute(t, "claude", job, true, "full")
	// The caller keeps its own slot.
	routeWorld(t, map[string]left{"codex": plenty})
	runs(t, queued)
	a, err := loadActivity(time.Now(), "codex", "codex-thread", "")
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
		if a, err := loadActivity(now.Add(offset), "codex", "", ""); err != nil || a.override != "" {
			t.Error("expired or future grant was accepted")
		}
	}
	job := launch(leadLine, "claudeAgent", "claude-sonnet-5-6", "effort", "high")
	checkRoute(t, "vibe", launch(leadLine, "claudeAgent", "claude-haiku-5-5", "effort", "high"), true)
	checkRoute(t, "vibe", job, false)
	checkRoute(t, "vibe", job, true, "gpt-6.3-astra")
}

// The only Claude route of these jobs is an overflow route.
func TestRouteOverrideFindsAnOverflowRoute(t *testing.T) {
	ok, low := targetState{state: "ok"}, targetState{state: "low"}
	for _, kind := range []string{"build", "bulk"} {
		for _, c := range []struct {
			override string
			claude   targetState
			want     string
		}{{"claude", ok, "claude"}, {"", ok, "mistral-vibe"}, {"codex", ok, "mistral-vibe"}, {"claude", low, "mistral-vibe"}} {
			s := routeState{own: "codex", override: c.override, quota: map[string]targetState{"claude": c.claude, "mistral-vibe": ok}}
			got := chooseRoute(job{kind: kind, risk: "normal"}, s)
			if got.Plan != c.want || got.UsedKey != (c.want == "claude") {
				t.Errorf("%s with override %q got %+v", kind, c.override, got)
			}
		}
	}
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
	for seat, baseEffort := range map[string]string{"opus": "low", "neon": "medium"} {
		c := chooseRoute(job{kind: "opinion", risk: "normal", seat: seat}, s)
		if len(c.Routes) != 2 || c.Routes[0].Effort != baseEffort || c.Routes[1].Effort != "high" {
			t.Errorf("%s efforts: %+v", seat, c)
		}
	}
	// ADR 0016: OpenAI opinion seat is sol@high; council-core keeps astra@high.
	if j, err := parseJob("JOB: opinion; risk=normal; seat=sol"); err != nil {
		t.Fatalf("opinion seat=sol rejected: %v", err)
	} else if c := chooseRoute(j, s); c.Plan != "codex" || len(c.Routes) != 1 || c.Routes[0].Model != "gpt-6.2-sol" || c.Routes[0].Effort != "high" {
		t.Errorf("opinion seat=sol got %+v", c)
	}
	if _, err := parseJob("JOB: opinion; risk=normal; seat=astra"); err == nil {
		t.Error("opinion seat=astra should be rejected")
	}
	if j, err := parseJob("JOB: council-core; risk=high; authors=Google; seat=astra"); err != nil {
		t.Fatalf("council-core seat=astra rejected: %v", err)
	} else if c := chooseRoute(j, s); c.Plan != "codex" || len(c.Routes) != 1 || c.Routes[0].Model != "gpt-6.3-astra" || c.Routes[0].Effort != "high" {
		t.Errorf("council-core seat=astra got %+v", c)
	}
	// ADR 0016: Mistral Vibe and Grok (cursor) allow three slots for every job.
	s.running["mistral-vibe"] = 2
	for _, j := range []job{
		{kind: "opinion", seat: "glm"},
		{kind: "council-extra", seat: "glm"},
		{kind: "build", risk: "normal"},
	} {
		if c := chooseRoute(j, s); c.Plan != "mistral-vibe" {
			t.Errorf("third mistral-vibe slot refused for %+v: %+v", j, c)
		}
	}
	s.running["mistral-vibe"] = 3
	for _, j := range []job{
		{kind: "opinion", seat: "glm"},
		{kind: "council-extra", seat: "glm"},
	} {
		if c := chooseRoute(j, s); c.Plan != "" {
			t.Errorf("fourth mistral-vibe slot allowed for %+v: %+v", j, c)
		}
	}
	s.own = "claude"
	s.running["cursor"] = 2
	for _, j := range []job{
		{kind: "opinion", seat: "grok"},
		{kind: "council-extra", seat: "grok"},
		{kind: "news", risk: "low"},
	} {
		if c := chooseRoute(j, s); c.Plan != "cursor" {
			t.Errorf("third cursor slot refused for %+v: %+v", j, c)
		}
	}
	s.running["cursor"] = 3
	for _, j := range []job{
		{kind: "opinion", seat: "grok"},
		{kind: "council-extra", seat: "grok"},
	} {
		if c := chooseRoute(j, s); c.Plan != "" {
			t.Errorf("fourth cursor slot allowed for %+v: %+v", j, c)
		}
	}
}

func TestRouteMakerException(t *testing.T) {
	ok := targetState{state: "ok"}
	s := routeState{own: "claude", quota: map[string]targetState{"codex": ok, "claude": ok, "mistral-vibe": ok, "cursor": ok}}
	// Low and normal risk still allow the same-maker exception when every independent maker is confirmed low.
	for _, risk := range []string{"low", "normal"} {
		j := job{kind: "review", risk: risk, authors: []string{"OpenAI", "Anthropic"}}
		for _, state := range []string{"", "unknown", "busy"} {
			s.quota[gemini] = targetState{state: state}
			if c := chooseRoute(j, s); c.Plan != "" || !strings.Contains(c.Reason, gemini) {
				t.Errorf("%s waived independence on %q: %+v", risk, state, c)
			}
		}
		s.quota[gemini] = targetState{state: "low"}
		if c := chooseRoute(j, s); c.Plan != "codex" || !c.newThread || !strings.Contains(c.Reason, "review and PR") {
			t.Errorf("%s fallback: %+v", risk, c)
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
	// ADR 0017: high, critical, security, and hard-review never use the same-maker exception; they wait.
	reset := "2099-01-01T00:00:00Z"
	s.quota[gemini] = targetState{state: "low", target: DispatchTarget{EligibleAgainAt: &reset}}
	for _, j := range []job{
		{kind: "review", risk: "high", authors: []string{"OpenAI", "Anthropic"}},
		{kind: "review", risk: "critical", authors: []string{"OpenAI", "Anthropic"}},
		{kind: "review", risk: "security", authors: []string{"OpenAI", "Anthropic"}},
		{kind: "hard-review", risk: "high", authors: []string{"OpenAI", "Anthropic"}},
		{kind: "second", risk: "critical", authors: []string{"Z.ai", "DeepSeek", "Mistral", "xAI"}},
	} {
		if c := chooseRoute(j, s); c.Plan != "" || strings.Contains(c.Reason, "Same-maker") {
			t.Errorf("strict review used same-maker exception for %+v: %+v", j, c)
		}
	}
	j := job{kind: "second", risk: "normal", authors: []string{"Z.ai", "DeepSeek", "Mistral", "xAI"}}
	if c := chooseRoute(j, s); c.Plan != "mistral-vibe" || !c.newThread || !strings.Contains(c.Reason, "new thread") {
		t.Errorf("second opinion: %+v", c)
	}
}

// ADR 0012, ADR 0016. Nobody checks their own finding, so there is no same-maker exception here.
func TestRouteSecurityJobs(t *testing.T) {
	ok := targetState{state: "ok"}
	s := routeState{own: "claude", quota: map[string]targetState{"codex": ok, "claude": ok, "mistral-vibe": ok, "cursor": ok}}
	for line, want := range map[string]string{
		"JOB: security-search; risk=security":                           "mistral-vibe",
		"JOB: security-verify; risk=security; authors=DeepSeek,xAI":     "codex",
		"JOB: security-verify; risk=security; authors=OpenAI":           "claude",
		"JOB: security-verify; risk=security; authors=OpenAI,Anthropic": "",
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
	s := routeState{own: "claude", quota: map[string]targetState{"codex": {state: "ok"}, "claude": {state: "ok"}}}
	c := chooseRoute(job{kind: "security-verify", risk: "security", authors: []string{"OpenAI", "Anthropic"}}, s)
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
	s.running = map[string]int{"mistral-vibe": 3, gemini: 2}
	if c := chooseRoute(job{kind: "build", risk: "normal"}, s); !strings.Contains(c.Reason, "claude") || c.Free == "" {
		t.Errorf("want the overflow hint, and the reset of a plan that is low and full: %+v", c)
	}
}

// ADR 0017: recent starts lower compared pace by 2 per start, at most 6, without changing groups,
// blocking a plan, altering displayed pace, or penalizing Mistral.
func TestRouteRecentStartPenalty(t *testing.T) {
	plan := func(pace, session pyFloat) targetState {
		q := targetState{state: "ok", target: DispatchTarget{WeeklyPace: &pace}}
		if session != 0 {
			q.target.SessionPercent = &session
		}
		return q
	}
	// 1 start (-2): 20 -> 18 vs 20 -> within band 3, fewer 7d threads (codex=0 vs claude=5) wins.
	// 2 starts (-4): 20 -> 16 vs 20 -> gap 4 > band 3, claude wins despite more 7d threads.
	s := routeState{
		own:          gemini,
		quota:        map[string]targetState{"codex": plan(20, 80), "claude": plan(20, 80)},
		started:      map[string]int{"codex": 0, "claude": 5},
		recentStarts: map[string]int{"codex": 1},
	}
	if c := chooseRoute(job{kind: "lead", risk: "normal"}, s); c.Plan != "codex" || !strings.Contains(c.Reason, "+20.0") {
		t.Errorf("1 start should stay in band and display real pace: %+v", c)
	}
	s.recentStarts["codex"] = 2
	if c := chooseRoute(job{kind: "lead", risk: "normal"}, s); c.Plan != "claude" {
		t.Errorf("2 starts (-4) should lose to equal real pace: %+v", c)
	}

	// Penalty caps at 6 (3 starts): 10 starts still subtracts only 6, so real pace +26 (rank +20)
	// still beats +16 (gap 4 > band 3), and displayed pace stays +26.0.
	s = routeState{
		own:          gemini,
		quota:        map[string]targetState{"codex": plan(26, 80), "claude": plan(16, 80)},
		started:      map[string]int{"codex": 10, "claude": 0},
		recentStarts: map[string]int{"codex": 10},
	}
	if c := chooseRoute(job{kind: "lead", risk: "normal"}, s); c.Plan != "codex" || !strings.Contains(c.Reason, "+26.0") {
		t.Errorf("penalty exceeded cap of 6 or changed displayed pace: %+v", c)
	}

	// Never moves a plan across minPace (-15) into group 3: -14 with 3 starts (rank -20) still beats -16 (group 3).
	s = routeState{
		own:          gemini,
		quota:        map[string]targetState{"codex": plan(-14, 80), "claude": plan(-16, 80)},
		recentStarts: map[string]int{"codex": 3},
	}
	if c := chooseRoute(job{kind: "lead", risk: "normal"}, s); c.Plan != "codex" || !strings.Contains(c.Reason, "group 1") {
		t.Errorf("penalty moved plan across minPace into group 3: %+v", c)
	}

	// Never changes own-plan group (group 1 vs group 2): own plan at real pace +21 stays in group 1
	// and beats +10 (rank +15 vs +10, gap 5 > band 3).
	s = routeState{
		own:          "codex",
		quota:        map[string]targetState{"codex": plan(21, 80), "claude": plan(10, 80)},
		recentStarts: map[string]int{"codex": 3},
	}
	if c := chooseRoute(job{kind: "lead", risk: "normal"}, s); c.Plan != "codex" || !strings.Contains(c.Reason, "group 1") {
		t.Errorf("penalty demoted own plan from group 1: %+v", c)
	}

	// Never blocks the only eligible plan, even with many recent starts.
	s = routeState{
		own:          gemini,
		quota:        map[string]targetState{"codex": plan(-20, 80)},
		recentStarts: map[string]int{"codex": 5},
	}
	if c := chooseRoute(job{kind: "lead", risk: "normal"}, s); c.Plan != "codex" {
		t.Errorf("penalty blocked sole eligible plan: %+v", c)
	}

	// Skips Mistral (hand-entered numbers): even with recentStarts set, Mistral keeps its full pace.
	s = routeState{
		own:          "claude",
		quota:        map[string]targetState{"mistral-vibe": plan(10, 0), gemini: plan(10, 80)},
		started:      map[string]int{"mistral-vibe": 0, gemini: 5},
		recentStarts: map[string]int{"mistral-vibe": 5},
	}
	if c := chooseRoute(job{kind: "build", risk: "normal"}, s); c.Plan != "mistral-vibe" {
		t.Errorf("Mistral should not get recent-start penalty: %+v", c)
	}
}

// ADR 0017: trial routes appear only for risk=low, and Grok has a valid xAI trailer.
func TestRouteLowRiskTrialsAndGrokTrailer(t *testing.T) {
	if policy.Models["grok"].Trailer != "Grok 4.7 <noreply@x.ai>" || policy.Models["grok"].Maker != "xAI" {
		t.Fatalf("unexpected grok catalog entry: %+v", policy.Models["grok"])
	}
	vibeOnly := routeState{own: "claude", quota: map[string]targetState{"mistral-vibe": {state: "ok"}}}
	if c := chooseRoute(job{kind: "lead", risk: "low"}, vibeOnly); c.Plan != "mistral-vibe" || len(c.Routes) != 1 || c.Routes[0].Model != "mistral-5-0-flash" || c.Routes[0].Effort != "max" {
		t.Errorf("lead risk=low should allow m5-flash@max: %+v", c)
	}
	for _, risk := range []string{"normal", "high", "critical", "security"} {
		if c := chooseRoute(job{kind: "lead", risk: risk}, vibeOnly); c.Plan != "" {
			t.Errorf("lead risk=%s must not allow m5-flash@max: %+v", risk, c)
		}
	}
	cursorOnly := routeState{own: "claude", quota: map[string]targetState{"cursor": {state: "ok"}}}
	if c := chooseRoute(job{kind: "build", risk: "low"}, cursorOnly); c.Plan != "cursor" || len(c.Routes) != 1 || c.Routes[0].Model != "grok-4.7" || c.Routes[0].Effort != "medium" {
		t.Errorf("build risk=low should allow grok@medium: %+v", c)
	}
	for _, risk := range []string{"normal", "high", "critical", "security"} {
		if c := chooseRoute(job{kind: "build", risk: risk}, cursorOnly); c.Plan != "" {
			t.Errorf("build risk=%s must not allow grok@medium: %+v", risk, c)
		}
	}
}

// ADR 0017: lead=<maker> reviews (low/normal fallback, high/critical/security refusal, full vs low, and old briefs).
func TestRouteLeadMakerReviews(t *testing.T) {
	plan := func(pace pyFloat) targetState {
		return targetState{state: "ok", target: DispatchTarget{WeeklyPace: &pace}}
	}
	reset := "2099-01-01T00:00:00Z"
	low := targetState{state: "low", target: DispatchTarget{EligibleAgainAt: &reset}}

	// parseJob validation for lead=.
	for _, valid := range []string{
		"JOB: review; risk=normal; authors=Mistral; lead=Anthropic",
		"JOB: review; risk=low; authors=none; lead=openai",
		"JOB: review; risk=high; authors=OpenAI; lead=OpenAI",
		"JOB: second; risk=low; authors=Mistral; lead=Z.ai",
		"JOB: council-core; risk=high; authors=Mistral; lead=Google; seat=opus",
	} {
		if _, err := parseJob(valid); err != nil {
			t.Errorf("rejected valid JOB %q: %v", valid, err)
		}
	}
	for _, bad := range []string{
		"JOB: lead; risk=normal; lead=OpenAI",
		"JOB: build; risk=low; lead=Anthropic",
		"JOB: security-verify; risk=security; authors=xAI; lead=OpenAI",
		"JOB: review; risk=normal; authors=Mistral; lead=none",
		"JOB: review; risk=normal; authors=Mistral; lead=Unknown",
		"JOB: review; risk=normal; authors=Mistral; lead=OpenAI,Google",
	} {
		if _, err := parseJob(bad); err == nil {
			t.Errorf("accepted invalid JOB %q", bad)
		}
	}

	// Low and normal risk: other makers come first even if the lead's maker has much better pace.
	for _, risk := range []string{"low", "normal"} {
		j, _ := parseJob("JOB: review; risk=" + risk + "; authors=Mistral; lead=Anthropic")
		s := routeState{
			own:   "mistral-vibe",
			quota: map[string]targetState{"codex": plan(0), gemini: low, "claude": plan(50)},
		}
		if c := chooseRoute(j, s); c.Plan != "codex" || c.newThread {
			t.Errorf("%s: other maker should beat lead's maker: %+v", risk, c)
		}

		// A plan that is only full (pace >= -15) does not unlock the lead's maker: must wait.
		s = routeState{
			own:     "mistral-vibe",
			quota:   map[string]targetState{"codex": plan(10), gemini: low, "claude": plan(50)},
			running: map[string]int{"codex": 2},
		}
		if c := chooseRoute(j, s); c.Plan != "" || !strings.Contains(c.Reason, "Wait for a slot") {
			t.Errorf("%s: full independent plan must wait, not use lead's maker: %+v", risk, c)
		}

		// Stale/unknown independent plan does not unlock the lead's maker either.
		s = routeState{
			own:   "mistral-vibe",
			quota: map[string]targetState{"codex": {state: "unknown"}, gemini: low, "claude": plan(50)},
		}
		if c := chooseRoute(j, s); c.Plan != "" || !strings.Contains(c.Reason, "Check independent plans first") {
			t.Errorf("%s: unknown independent plan must not unlock lead's maker: %+v", risk, c)
		}

		// Every other maker low -> lead's maker is offered in a new thread.
		s = routeState{
			own:   "mistral-vibe",
			quota: map[string]targetState{"codex": low, gemini: low, "claude": plan(10)},
		}
		if c := chooseRoute(j, s); c.Plan != "claude" || !c.newThread || !strings.Contains(c.Reason, "new thread") {
			t.Errorf("%s: all other makers low should offer lead's maker: %+v", risk, c)
		}

		// Other makers are low or below -15 pace -> lead's maker is offered and beats group 3.
		s = routeState{
			own:   "mistral-vibe",
			quota: map[string]targetState{"codex": plan(-20), gemini: low, "claude": plan(10)},
		}
		if c := chooseRoute(j, s); c.Plan != "claude" || !c.newThread {
			t.Errorf("%s: other maker below -15 should unlock lead's maker: %+v", risk, c)
		}

		// Other maker is full AND below -15 pace -> counts as below -15, unlocks lead's maker.
		s = routeState{
			own:     "mistral-vibe",
			quota:   map[string]targetState{"codex": plan(-20), gemini: low, "claude": plan(10)},
			running: map[string]int{"codex": 2},
		}
		if c := chooseRoute(j, s); c.Plan != "claude" || !c.newThread {
			t.Errorf("%s: full plan below -15 should unlock lead's maker: %+v", risk, c)
		}

		// Recent-start penalty never pushes a -14 other maker across -15 to unlock the lead's maker.
		s = routeState{
			own:          "mistral-vibe",
			quota:        map[string]targetState{"codex": plan(-14), gemini: low, "claude": plan(50)},
			recentStarts: map[string]int{"codex": 3},
		}
		if c := chooseRoute(j, s); c.Plan != "codex" || c.newThread {
			t.Errorf("%s: penalty must not unlock lead's maker across minPace: %+v", risk, c)
		}
	}

	// Lead's maker full when other makers are low must wait for lead's maker, not fall back to the author.
	jAuth, _ := parseJob("JOB: review; risk=normal; authors=OpenAI; lead=Anthropic")
	s := routeState{
		own:     "mistral-vibe",
		quota:   map[string]targetState{"codex": plan(50), gemini: low, "claude": plan(10)},
		running: map[string]int{"claude": 2},
	}
	if c := chooseRoute(jAuth, s); c.Plan != "" || !strings.Contains(c.Reason, "Wait for a slot") {
		t.Errorf("full lead's maker should wait rather than fall back to author: %+v", c)
	}

	// High, critical, and security risk: lead's maker is never offered even when all other makers are low or below -15.
	for _, risk := range []string{"high", "critical", "security"} {
		j, _ := parseJob("JOB: review; risk=" + risk + "; authors=Mistral; lead=Anthropic")
		s := routeState{
			own:   "mistral-vibe",
			quota: map[string]targetState{"codex": low, gemini: low, "claude": plan(50)},
		}
		if c := chooseRoute(j, s); c.Plan != "" {
			t.Errorf("%s: lead's maker must never be offered: %+v", risk, c)
		}
		s.quota["codex"] = plan(-20)
		if c := chooseRoute(j, s); c.Plan != "codex" || c.newThread {
			t.Errorf("%s: must pick independent maker even below -15, not lead's maker: %+v", risk, c)
		}
	}

	// Old briefs without lead= behave as in PR 1.
	jOld, _ := parseJob("JOB: review; risk=normal; authors=Mistral")
	s = routeState{
		own:   "mistral-vibe",
		quota: map[string]targetState{"codex": plan(0), gemini: low, "claude": plan(50)},
	}
	if c := chooseRoute(jOld, s); c.Plan != "claude" || c.newThread {
		t.Errorf("brief without lead= should rank normally: %+v", c)
	}
}

// A customized catalog capitalization must not bypass the author or lead exclusion.
func TestRouteMakerCaseInsensitive(t *testing.T) {
	full := policy
	defer func() { policy = full }()
	models := maps.Clone(policy.Models)
	sol := models["sol"]
	sol.Maker = "openai" // as a customized routes.json could spell it
	models["sol"] = sol
	policy.Models = models

	pace := func(p pyFloat) targetState {
		return targetState{state: "ok", target: DispatchTarget{WeeklyPace: &p}}
	}
	s := routeState{own: "mistral-vibe", quota: map[string]targetState{
		"codex": pace(50), "claude": pace(10), gemini: pace(5),
	}}
	// The author's maker is excluded although the catalog spells it in lower case:
	// sol (codex, best pace) must not win over sonnet (claude).
	j, err := parseJob("JOB: review; risk=normal; authors=OpenAI")
	if err != nil {
		t.Fatal(err)
	}
	if c := chooseRoute(j, s); c.Plan != "claude" {
		t.Errorf("author exclusion bypassed by catalog capitalization: %+v", c)
	}
	// The lead's maker is held back although the catalog spells it in lower case.
	j, err = parseJob("JOB: review; risk=normal; authors=Mistral; lead=OpenAI")
	if err != nil {
		t.Fatal(err)
	}
	if c := chooseRoute(j, s); c.Plan != "claude" || c.newThread {
		t.Errorf("lead exclusion bypassed by catalog capitalization: %+v", c)
	}
}

// ADR 0020: a high-risk lead stays on the lead row, where sol@high is a provisional route
// beside astra@medium; critical and security leads and explicit hard-lead jobs use the
// hard-lead row, a high-risk review uses hard-review, and a hard build is refused.
func TestRouteADR0020HighRiskLeadAndProvisionalSol(t *testing.T) {
	ok := targetState{state: "ok"}
	codexOnly := routeState{own: "claude", quota: map[string]targetState{"codex": ok}}
	claudeOnly := routeState{own: "codex", quota: map[string]targetState{"claude": ok}}
	geminiOnly := routeState{own: "claude", quota: map[string]targetState{gemini: ok}}
	vibeOnly := routeState{own: "claude", quota: map[string]targetState{"mistral-vibe": ok}}

	modelEfforts := func(c choice) []string {
		var got []string
		for _, r := range c.Routes {
			got = append(got, r.Model+"@"+r.Effort)
		}
		slices.Sort(got)
		return got
	}
	want := func(line string, s routeState, plan string, routes ...string) {
		t.Helper()
		j, err := parseJob(line)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		c := chooseRoute(j, s)
		slices.Sort(routes)
		if c.Plan != plan || !slices.Equal(modelEfforts(c), routes) {
			t.Errorf("%s got plan %q routes %v, want plan %q routes %v (%s)", line, c.Plan, modelEfforts(c), plan, routes, c.Reason)
		}
	}

	// High risk keeps the lead row: both codex routes, sonnet on claude, helium on gemini.
	want("JOB: lead; risk=high", codexOnly, "codex", "gpt-6.3-astra@medium", "gpt-6.2-sol@high")
	want("JOB: lead; risk=high", claudeOnly, "claude", "claude-sonnet-5-6@high")
	want("JOB: lead; risk=high", geminiOnly, gemini, "gemini-helium@xhigh")
	// On Mistral Vibe alone the low-risk trial m5-flash@max stays excluded at high risk.
	if j, err := parseJob("JOB: lead; risk=high"); err != nil {
		t.Fatal(err)
	} else if c := chooseRoute(j, vibeOnly); c.Plan != "" || len(c.Routes) != 0 {
		t.Errorf("high-risk lead on mistral-vibe only must exclude m5-flash@max: %+v", c)
	}

	// Critical and security leads promote to hard-lead, which has no sol route on codex.
	for _, risk := range []string{"critical", "security"} {
		want("JOB: lead; risk="+risk, codexOnly, "codex", "gpt-6.3-astra@medium")
		want("JOB: lead; risk="+risk, claudeOnly, "claude", "claude-opus-5-6@medium")
		want("JOB: lead; risk="+risk, geminiOnly, gemini, "gemini-4-neon@high")
	}
	// An explicit hard-lead job uses the same row, also at high risk.
	want("JOB: hard-lead; risk=high", codexOnly, "codex", "gpt-6.3-astra@medium")
	want("JOB: hard-lead; risk=high", claudeOnly, "claude", "claude-opus-5-6@medium")
	want("JOB: hard-lead; risk=high", geminiOnly, gemini, "gemini-4-neon@high")

	// A high-risk review uses hard-review, not review, even when author and lead share a maker.
	want("JOB: review; risk=high; authors=Google; lead=Google", codexOnly, "codex", "gpt-6.3-astra@high")
	want("JOB: review; risk=high; authors=Google; lead=Google", claudeOnly, "claude", "claude-opus-5-6@high")

	// A hard build is refused: high risk may still name lead, critical and security only hard-lead.
	for risk, wantLead := range map[string]bool{"high": true, "critical": false, "security": false} {
		j, err := parseJob("JOB: build; risk=" + risk)
		if err != nil {
			t.Fatal(err)
		}
		c := chooseRoute(j, codexOnly)
		plainLead := strings.Contains(strings.ReplaceAll(c.Reason, "hard-lead", ""), "lead")
		if c.Plan != "" || len(c.Routes) != 0 || !strings.Contains(c.Reason, "hard-lead") || plainLead != wantLead {
			t.Errorf("build risk=%s got %+v, want a refusal naming hard-lead, plain lead suggested: %v", risk, c, wantLead)
		}
	}
}
