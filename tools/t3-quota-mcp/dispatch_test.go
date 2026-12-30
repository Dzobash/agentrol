package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const dispatchNowISO = "2027-01-15T08:00:00Z"

func win(id, label string, rem float64, mins int64, resetsAt string) Window {
	r := pyFloat(rem)
	w := Window{ID: id, Label: label, RemainingPercent: &r, WindowDurationMins: &mins}
	if resetsAt != "" {
		w.ResetsAt = &resetsAt
	}
	return w
}

func dispatchFor(t *testing.T, snaps map[string]Snapshot, order ...string) DispatchReport {
	t.Helper()
	pm := newProviderMap()
	for _, p := range order {
		s := snaps[p]
		if s.Status == "" {
			s.Status = deriveStatus(s.Windows, nil)
		}
		pm.Set(p, s)
	}
	return buildDispatchReport(&Report{GeneratedAt: dispatchNowISO, Providers: pm}, defaultSessionMin, defaultWeeklyMin, true)
}

func target(t *testing.T, r DispatchReport, name string) DispatchTarget {
	t.Helper()
	for _, x := range r.Targets {
		if x.Target == name {
			return x
		}
	}
	t.Fatalf("target %q not found in %+v", name, r.Targets)
	return DispatchTarget{}
}

const (
	future  = "2027-01-15T10:00:00Z"
	future2 = "2027-01-20T10:00:00Z"
	past    = "2027-01-14T10:00:00Z"
)

func TestDispatchThresholdBoundaries(t *testing.T) {
	r := dispatchFor(t, map[string]Snapshot{
		"claude": {Windows: []Window{win("five_hour", "Session", 15.0, 300, future), win("seven_day", "Weekly", 80, 10080, future2)}},
		"codex":  {Windows: []Window{win("primary", "Session", 15.1, 300, future), win("secondary", "Weekly", 10.1, 10080, future2)}},
		"cursor": {Windows: []Window{win("totalPercentUsed", "Overall", 10.0, 10080, future2)}},
	}, "claude", "codex", "cursor")

	if c := target(t, r, "claude"); c.CanStart || c.EligibleAgainAt == nil || *c.EligibleAgainAt != future {
		t.Errorf("claude at exactly 15%% session must be blocked until session reset: %+v", c)
	}
	if c := target(t, r, "codex"); !c.CanStart {
		t.Errorf("codex 15.1/10.1 must be allowed: %+v", c)
	}
	if c := target(t, r, "cursor"); c.CanStart || !strings.Contains(c.BlockedBy[0], "weekly 10% <= 10%") {
		t.Errorf("cursor at exactly 10%% weekly must be blocked: %+v", c)
	}
	if len(r.CanStart) != 1 || r.CanStart[0] != "codex" || len(r.Blocked) != 2 {
		t.Errorf("summary can_start=%v blocked=%+v", r.CanStart, r.Blocked)
	}
}

func TestDispatchWeeklyOnlyProvider(t *testing.T) {
	// Grok has no session window: 12% weekly is fine (rule is >10%), even
	// though 12% would fail the session rule.
	r := dispatchFor(t, map[string]Snapshot{
		"grok": {Windows: []Window{win("subscription", "Weekly", 12, 10080, future2)}},
	}, "grok")
	if g := target(t, r, "grok"); !g.CanStart || g.SessionPercent != nil {
		t.Errorf("grok weekly-only: %+v", g)
	}
}

func TestDispatchResetPassedCountsAsFull(t *testing.T) {
	r := dispatchFor(t, map[string]Snapshot{
		"grok": {Stale: true, Windows: []Window{win("subscription", "Weekly", 3, 10080, past)}},
	}, "grok")
	g := target(t, r, "grok")
	if !g.CanStart || !g.Windows[0].ResetPassed || float64(*g.WeeklyPercent) != 100 {
		t.Errorf("reset passed should count as full: %+v", g)
	}
	if len(r.StaleData) != 1 || r.StaleData[0] != "grok" {
		t.Errorf("stale_data = %v", r.StaleData)
	}
}

func TestDispatchAntigravityPools(t *testing.T) {
	r := dispatchFor(t, map[string]Snapshot{
		"antigravity": {Windows: []Window{
			win("gemini-5h", "Session", 100, 300, future),
			win("gemini-weekly", "Weekly", 8, 10080, future2),
			win("3p-5h", "Claude and GPT session", 90, 300, future),
		}},
	}, "antigravity")
	gem := target(t, r, "antigravity:gemini")
	if gem.CanStart || gem.EligibleAgainAt == nil || *gem.EligibleAgainAt != future2 || gem.PoolLabel != "Gemini models" {
		t.Errorf("gemini pool should be blocked by weekly: %+v", gem)
	}
	cg := target(t, r, "antigravity:claude-gpt")
	if !cg.CanStart || cg.WeeklyPercent != nil {
		t.Errorf("claude-gpt pool with missing weekly window should be allowed: %+v", cg)
	}
}

func TestDispatchMissingPoolIsUnknown(t *testing.T) {
	// No 3p-* windows at all. The start check refuses this pool until a refresh brings its data.
	r := dispatchFor(t, map[string]Snapshot{
		"antigravity": {Windows: []Window{win("gemini-5h", "Session", 50, 300, future)}},
	}, "antigravity")
	if cg := target(t, r, "antigravity:claude-gpt"); !cg.CanStart || cg.Quota != "unknown" ||
		slices.Contains(r.CanStart, cg.Target) || !slices.Contains(r.UnknownQuota, cg.Target) {
		t.Errorf("missing pool should be unknown: %+v", cg)
	}
	if gem := target(t, r, "antigravity:gemini"); gem.Quota != "known" || !slices.Contains(r.CanStart, gem.Target) {
		t.Errorf("the other pool changed: %+v", gem)
	}
}

func TestDispatchUnknownAndLockout(t *testing.T) {
	lock := "2027-01-15T09:00:00Z"
	r := dispatchFor(t, map[string]Snapshot{
		"opencode": {Status: "unknown"},
		"claude": {
			Status:       deriveStatus(nil, &lock),
			LockoutUntil: &lock,
			Windows:      []Window{win("five_hour", "Session", 60, 300, future)},
		},
	}, "opencode", "claude")
	if len(r.UnknownQuota) != 1 || r.UnknownQuota[0] != "opencode" {
		t.Errorf("unknown = %v", r.UnknownQuota)
	}
	if c := target(t, r, "claude"); c.CanStart || c.EligibleAgainAt == nil || *c.EligibleAgainAt != lock || !strings.Contains(c.BlockedBy[0], "lockout") {
		t.Errorf("lockout should block: %+v", c)
	}
}

func TestDispatchOrderingAndEligibleAgainAtLatest(t *testing.T) {
	r := dispatchFor(t, map[string]Snapshot{
		"codex":  {Windows: []Window{win("primary", "Session", 40, 300, future)}},
		"claude": {Windows: []Window{win("five_hour", "Session", 90, 300, future)}},
		"cursor": {Windows: []Window{win("a", "Cursor Models", 5, 10080, future), win("b", "Overall", 2, 10080, future2)}},
	}, "codex", "claude", "cursor")
	if strings.Join(r.CanStart, ",") != "claude,codex" {
		t.Errorf("can_start order = %v", r.CanStart)
	}
	if c := target(t, r, "cursor"); c.EligibleAgainAt == nil || *c.EligibleAgainAt != future2 {
		t.Errorf("eligible_again_at should be the latest blocking reset: %+v", c)
	}
}

func TestDispatchCompactOmitsDetail(t *testing.T) {
	pm := newProviderMap()
	pm.Set("codex", Snapshot{Status: "ok", Windows: []Window{win("primary", "Session", 40, 300, future)}})
	out, _ := marshalOutput(buildDispatchReport(&Report{GeneratedAt: dispatchNowISO, Providers: pm}, 15, 10, false), true)
	if bytes.Contains(out, []byte(`"targets"`)) || bytes.Contains(out, []byte(`"rule"`)) {
		t.Errorf("non-detail output should be compact: %s", out)
	}
}

func TestMCPDispatchToolAndInstructions(t *testing.T) {
	newFixture(t)
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"check_dispatch_eligibility","arguments":{"allow_live_cli_probe":false,"session_min_remaining_percent":20}}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_dispatch_eligibility","arguments":{"weekly_min_remaining_percent":"x"}}}` + "\n"
	var out bytes.Buffer
	if err := serveMCPStdio(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d responses: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"instructions":"Quota gate`) {
		t.Errorf("initialize should carry instructions: %s", lines[0])
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &resp); err != nil {
		t.Fatal(err)
	}
	res := resp["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	var rep map[string]any
	if err := json.Unmarshal([]byte(text), &rep); err != nil || res["isError"] != false {
		t.Fatalf("bad tool result: %v %s", err, text)
	}
	if rep["thresholds"].(map[string]any)["session_min_remaining_percent"] != 20.0 {
		t.Errorf("threshold arg not applied: %v", rep["thresholds"])
	}
	if !strings.Contains(lines[2], `-32602`) {
		t.Errorf("non-numeric threshold should be -32602: %s", lines[2])
	}
}
