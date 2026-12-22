package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fakeCLI(t *testing.T, f *fixture, name, script string) {
	t.Helper()
	dir := filepath.Join(f.root, "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
}

func TestDispatchWeeklyPace(t *testing.T) {
	// now is 2027-01-15T08:00Z; a reset 1.75 days later leaves 25% of the week.
	quarter := "2027-01-17T02:00:00Z"
	r := dispatchFor(t, map[string]Snapshot{
		"claude": {Windows: []Window{win("seven_day", "Weekly", 62, 10080, quarter)}},
		"codex":  {Windows: []Window{win("secondary", "Weekly", 15, 10080, quarter)}},
		"cursor": {Windows: []Window{win("a", "A", 90, 10080, quarter), win("b", "B", 30, 10080, quarter)}},
		"grok":   {Windows: []Window{win("subscription", "Weekly", 40, 10080, past)}},
		"muse":   {Windows: []Window{win("weekly", "Weekly", 5, 10080, quarter)}},
	}, "codex", "cursor", "claude", "grok", "muse")
	want := []PaceSummary{{"claude", 37}, {"cursor", 5}, {"codex", -10}}
	if len(r.Pace) != len(want) {
		t.Fatalf("pace = %+v, want %+v (no entry for passed resets or blocked targets)", r.Pace, want)
	}
	for i := range want {
		if r.Pace[i] != want[i] {
			t.Errorf("pace[%d] = %+v, want %+v", i, r.Pace[i], want[i])
		}
	}
	if !target(t, r, "codex").CanStart {
		t.Error("a negative pace must never block a target")
	}
}

func TestParseMuseUsage(t *testing.T) {
	w := parseMuseUsage("Tier: Muse Code Everyday Usage\nWindow: 18% used, resets in 4h 57m\nWeekly: 11% used, resets in 5d 14h\n", testNow)
	if len(w) != 2 || *w[0].RemainingPercent != 82 || *w[1].RemainingPercent != 89 {
		t.Fatalf("windows = %+v", w)
	}
	eqInt(t, "session reset", w[0].ResetsInSeconds, 4*3600+57*60)
	eqInt(t, "weekly reset", w[1].ResetsInSeconds, 5*86400+14*3600)
	if windowKind(w[0]) != "session" || windowKind(w[1]) != "weekly" || windowPool(w[0]) != "" || windowPool(w[1]) != "" {
		t.Error("muse windows must form one pool with a session and a weekly window")
	}
	if n := parseMuseUsage("No usage data (server_sent_no_usage)", testNow); len(n) != 0 {
		t.Errorf("no data should give no windows: %+v", n)
	}
}

func TestMuseLiveValueSurvivesNextRefresh(t *testing.T) {
	f := newFixture(t)
	fakeCLI(t, f, "muse", "echo 'Window: 18% used, resets in 4h 57m'\n")
	for _, now := range []float64{testNow, testNow + LocalCacheTTLSec + 1} {
		r, err := collectQuotas([]string{"muse"}, true, &now)
		if err != nil {
			t.Fatal(err)
		}
		if s := snap(t, r, "muse"); len(s.Windows) != 1 || s.Source != "vendor_cli" || s.Stale {
			t.Errorf("at +%vs: %+v", now-testNow, s)
		}
	}
}

// A value read live must win over older data and lose to newer data.
func TestNewestObservationWins(t *testing.T) {
	for _, tc := range []struct {
		name     string
		t3Age    float64 // seconds before the live value; negative = newer
		wantUsed pyFloat
	}{{"older T3 cache", 600, 18}, {"newer T3 cache", -30, 40}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			fakeCLI(t, f, "muse", "echo 'Window: 18% used, resets in 4h 57m'\n")
			now := testNow
			if _, err := collectQuotas([]string{"muse"}, true, &now); err != nil {
				t.Fatal(err)
			}
			writeJSON(t, filepath.Join(f.t3Home, "caches", "muse.json"), map[string]any{
				"instanceId": "muse",
				"usageLimits": map[string]any{
					"checkedAt": epochToISO(testNow - tc.t3Age),
					"windows":   []any{map[string]any{"id": "5h", "usedPercent": 40, "windowDurationMins": 300}},
				},
			})
			s := snap(t, collect(t, []string{"muse"}, testNow+LocalCacheTTLSec+1), "muse")
			if len(s.Windows) != 1 || *s.Windows[0].UsedPercent != tc.wantUsed {
				t.Errorf("used = %+v, want %v", s.Windows, tc.wantUsed)
			}
		})
	}
}

// A used-up window must stop blocking after its reset, even while the old value
// is still the latest one and Muse answers "No usage data".
func TestUsedUpWindowFreesAfterReset(t *testing.T) {
	f := newFixture(t)
	fakeCLI(t, f, "muse", "echo 'Window: 100% used, resets in 2m'; echo 'Weekly: 50% used, resets in 5d'\n")
	status := ""
	gate := func(now float64) DispatchTarget {
		r, err := collectQuotas([]string{"muse"}, true, &now)
		if err != nil {
			t.Fatal(err)
		}
		status = snap(t, r, "muse").Status
		return target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "muse")
	}
	if g := gate(testNow); g.CanStart || status != "exhausted" {
		t.Errorf("must be blocked while used up: %+v", g)
	}
	fakeCLI(t, f, "muse", "echo 'No usage data (server_sent_no_usage)'\n")
	for _, after := range []float64{180, 400, 1000} { // before and after the next live check
		if g := gate(testNow + after); !g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 50 || status != "ok" {
			t.Errorf("at +%vs: want startable with the weekly value kept: %+v", after, g)
		}
	}
}

func TestMuseFailedRunIsNotUsed(t *testing.T) {
	for name, script := range map[string]string{
		"nonzero exit": "echo 'Window: 18% used, resets in 4h 57m'; exit 1\n",
		"hangs":        "echo 'Window: 18% used, resets in 4h 57m'; exec sleep 20\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fixture{root: t.TempDir()}
			dir := filepath.Join(f.root, "bin")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "muse")
			if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
				t.Fatal(err)
			}
			if w, msg := readMuseUsage(p, testNow); len(w) != 0 || msg == "" {
				t.Errorf("partial output was used: %+v %q", w, msg)
			}
		})
	}
}

func TestLockoutWithoutWindowsBlocks(t *testing.T) {
	end := "2027-01-15T09:00:00Z"
	r := dispatchFor(t, map[string]Snapshot{"muse": {LockoutUntil: &end}}, "muse")
	if g := target(t, r, "muse"); g.CanStart || len(r.UnknownQuota) != 0 || g.EligibleAgainAt == nil || *g.EligibleAgainAt != end {
		t.Errorf("a locked-out provider must be blocked until %s: %+v", end, g)
	}
}

func TestLockoutOutlastsWindowReset(t *testing.T) {
	r := dispatchFor(t, map[string]Snapshot{"claude": {
		LockoutUntil: ptr(future2),
		Windows:      []Window{win("five_hour", "Session", 5, 300, future)},
	}}, "claude")
	if g := target(t, r, "claude"); g.EligibleAgainAt == nil || *g.EligibleAgainAt != future2 || len(g.BlockedBy) != 2 {
		t.Errorf("must stay blocked until the lockout ends: %+v", g)
	}
}

func ptr[T any](v T) *T { return &v }

// Two locked-out threads: the later end counts, in any row order, and the
// lockout ends on time even when the answer comes from the cache.
func TestLockoutEndsOnTimeOnCacheHit(t *testing.T) {
	for name, ends := range map[string][2]float64{"later first": {30, 10}, "later last": {10, 30}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			db := execSQL(t, filepath.Join(f.t3Home, "userdata", "statev2.sqlite"),
				`CREATE TABLE orchestration_v2_projection_threads (
					thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`)
			for i, end := range ends {
				p, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(testNow + end)})
				if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_threads VALUES (?, 'claudeAgent', NULL, ?)`, itoa(i), string(p)); err != nil {
					t.Fatal(err)
				}
			}
			db.Close()
			for _, after := range []float64{0, 20, 31} {
				want := after > 30
				r := collect(t, []string{"claude"}, testNow+after)
				g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "claude")
				if s := snap(t, r, "claude"); g.CanStart != want || (s.Status == "exhausted") == want {
					t.Errorf("at +%vs: status=%s target=%+v", after, s.Status, g)
				}
			}
		})
	}
}

// A snapshot from an older version does not say whether T3 Code reported a lockout.
func TestOlderCacheFormatIsRefreshed(t *testing.T) {
	f := newFixture(t)
	writeJSON(t, filepath.Join(f.xdgCache, "t3-quota-mcp", "snapshots_v1.json"), map[string]any{
		"snapshots": map[string]any{"claude": map[string]any{
			"provider": "claude", "status": "exhausted", "source": "t3_cache",
			"observed_at": epochToISO(testNow - 5), "_fetched_epoch": testNow - 5,
			"windows": []any{map[string]any{"id": "five_hour", "label": "Session", "remaining_percent": 80,
				"resets_at": epochToISO(testNow + 3600), "window_duration_mins": 300}},
		}},
	})
	db := execSQL(t, filepath.Join(f.t3Home, "userdata", "statev2.sqlite"),
		`CREATE TABLE orchestration_v2_projection_threads (
			thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`)
	p, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(testNow + 600)})
	if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_threads VALUES ('a', 'claudeAgent', NULL, ?)`, string(p)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r := collect(t, []string{"claude"}, testNow)
	if g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "claude"); g.CanStart {
		t.Errorf("the lockout was missed: %+v", g)
	}
}

// A limit that T3 Code reported once still counts when T3 Code and Muse stop
// answering, also after the next live check.
func TestKnownLimitSurvivesSilentSources(t *testing.T) {
	f := newFixture(t)
	ran := filepath.Join(f.root, "muse-ran")
	fakeCLI(t, f, "muse", "echo x > '"+ran+"'\necho 'No usage data (server_sent_no_usage)'\n")
	cache := filepath.Join(f.t3Home, "caches", "muse.json")
	writeJSON(t, cache, map[string]any{"instanceId": "muse", "usageLimits": map[string]any{
		"checkedAt": epochToISO(testNow),
		"windows": []any{map[string]any{"id": "weekly", "usedPercent": 95, "windowDurationMins": 10080,
			"resetsAt": int64(testNow + 86400)}},
	}})
	for _, after := range []float64{0, 100, 1000, 86401} {
		if after == 100 {
			if err := os.Remove(cache); err != nil {
				t.Fatal(err)
			}
		}
		now := testNow + after
		r, err := collectQuotas([]string{"muse"}, true, &now)
		if err != nil {
			t.Fatal(err)
		}
		g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "muse")
		if want := after > 86400; g.CanStart != want {
			t.Errorf("at +%vs: can start = %v, want %v: %+v", after, g.CanStart, want, g)
		}
		if _, err := os.Stat(ran); (err == nil) != (after >= 1000) {
			t.Errorf("at +%vs: unexpected live check state: %v", after, err)
		}
	}
}

func museCache(t *testing.T, f *fixture, observed float64, windows ...map[string]any) {
	t.Helper()
	ws := make([]any, len(windows))
	for i, w := range windows {
		ws[i] = w
	}
	writeJSON(t, filepath.Join(f.t3Home, "caches", "muse.json"), map[string]any{"instanceId": "muse",
		"usageLimits": map[string]any{"checkedAt": epochToISO(observed), "windows": ws}})
}

func museGate(t *testing.T, now float64) DispatchTarget {
	t.Helper()
	return target(t, buildDispatchReport(collect(t, []string{"muse"}, now), defaultSessionMin, defaultWeeklyMin, true), "muse")
}

// T3 Code's cache never changes and gives no reset time: the limit still ends
// once the window's own length has passed, also when the answer is cached.
func TestWindowWithoutResetExpires(t *testing.T) {
	f := newFixture(t)
	museCache(t, f, testNow, map[string]any{"id": "5h", "usedPercent": 100, "windowDurationMins": 300})
	for _, c := range []struct {
		after float64
		want  bool
	}{{0, false}, {5*3600 - 10, false}, {5*3600 + 10, true}, {6 * 3600, true}} {
		if g := museGate(t, testNow+c.after); g.CanStart != c.want {
			t.Errorf("at +%vs: can start = %v, want %v", c.after, g.CanStart, c.want)
		}
	}
}

// Each kind of window comes from the newest reading that has it.
func TestNewerPartialReadingKeepsWeeklyLimit(t *testing.T) {
	f := newFixture(t)
	reset := int64(testNow + 86400)
	session := map[string]any{"id": "5h", "usedPercent": 10, "windowDurationMins": 300, "resetsAt": int64(testNow + 9000)}
	weekly := func(used int) map[string]any {
		return map[string]any{"id": "weekly", "usedPercent": used, "windowDurationMins": 10080, "resetsAt": reset}
	}
	museCache(t, f, testNow, weekly(95))
	if g := museGate(t, testNow); g.CanStart {
		t.Fatalf("weekly 5%% must block: %+v", g)
	}
	museCache(t, f, testNow+90, session)
	for _, after := range []float64{100, 200} { // merged, then merged again from the cache
		if g := museGate(t, testNow+after); g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 5 || g.SessionPercent == nil {
			t.Errorf("at +%vs: weekly limit was forgotten: %+v", after, g)
		}
	}
	// Newer than the kept weekly value, older than the session reading.
	museCache(t, f, testNow+50, weekly(20))
	if g := museGate(t, testNow+300); !g.CanStart || *g.WeeklyPercent != 80 || g.SessionPercent == nil {
		t.Errorf("a newer weekly value must replace the kept one: %+v", g)
	}
}

// An unreadable T3 Code database does not end a known lockout.
func TestLockoutSurvivesUnreadableDatabase(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.t3Home, "userdata", "statev2.sqlite")
	lockoutDB := func(end float64) {
		os.Remove(path)
		db := execSQL(t, path, `CREATE TABLE orchestration_v2_projection_threads (
			thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`)
		if end > 0 {
			p, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(end)})
			if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_threads VALUES ('a', 'muse', NULL, ?)`, string(p)); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
	}
	end := testNow + 1000
	lockoutDB(end)
	if g := museGate(t, testNow); g.CanStart {
		t.Fatal("must be locked out")
	}
	if err := os.WriteFile(path, []byte("this is not a database, but it is long enough to be read as one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if g := museGate(t, testNow+100); g.CanStart {
		t.Error("unreadable database: the lockout was forgotten")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if g := museGate(t, testNow+200); g.CanStart {
		t.Error("missing database: the lockout was forgotten")
	}
	if g := museGate(t, end+1); !g.CanStart {
		t.Error("the lockout must still end on time")
	}
	lockoutDB(end + 1000)
	if g := museGate(t, end+100); g.CanStart {
		t.Error("the new lockout was missed")
	}
	lockoutDB(0)
	if g := museGate(t, end+200); !g.CanStart {
		t.Error("a readable database without lockouts must end the lockout")
	}
}

func TestAntigravityPoolsAlwaysListed(t *testing.T) {
	end := "2027-01-15T09:00:00Z"
	for name, s := range map[string]Snapshot{"unknown": {}, "locked out": {LockoutUntil: &end}} {
		r := dispatchFor(t, map[string]Snapshot{"antigravity": s}, "antigravity")
		if len(r.Targets) != 2 {
			t.Fatalf("%s: targets = %+v", name, r.Targets)
		}
		for _, pool := range []string{"gemini", "claude-gpt"} {
			g := target(t, r, "antigravity:"+pool)
			if g.CanStart != (s.LockoutUntil == nil) || g.EligibleAgainAt != s.LockoutUntil || g.Quota != "unknown" {
				t.Errorf("%s: %+v", name, g)
			}
		}
	}
}

// A file that was modified later can still hold older limits.
func TestCodexNewestRateLimitsWin(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, observed, modified, used float64) {
		b, _ := json.Marshal(map[string]any{"timestamp": epochToISO(observed), "payload": map[string]any{
			"type": "token_count", "rate_limits": map[string]any{"primary": map[string]any{"used_percent": used}}}})
		p := filepath.Join(dir, "rollout-"+name+".jsonl")
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		touchAt(t, p, modified)
	}
	for i, name := range []string{"a", "b", "c", "d"} {
		write(name, testNow-3000-float64(i), testNow-10-float64(i), 40)
	}
	write("newest", testNow-300, testNow-290, 92)
	// Right away, and after a night in which no file was modified.
	for _, later := range []float64{0, 10 * 3600} {
		got := readCodexLocalLogs(f.home, testNow+later)
		if len(got.Windows) != 1 || *got.Windows[0].UsedPercent != 92 {
			t.Errorf("at +%vs: windows = %+v, want the newest observation (92%% used)", later, got.Windows)
		}
	}
}

func TestRecommendationIgnoresPassedReset(t *testing.T) {
	pm := newProviderMap()
	pm.Set("claude", finalizeSnapshot(Snapshot{Windows: []Window{win("five_hour", "Session", 0, 300, past)}}, testNow))
	rec := buildRoutingRecommendation(&Report{GeneratedAt: dispatchNowISO, Providers: pm}, 15)
	if len(rec.RecommendedOrder) != 1 {
		t.Errorf("a window that has started over must not count as used up: %+v", rec)
	}
}

func TestPaceOnlyForWeeks(t *testing.T) {
	r := dispatchFor(t, map[string]Snapshot{
		"cursor": {Windows: []Window{win("month", "Monthly", 60, 30*24*60, "2027-01-30T08:00:00Z")}},
	}, "cursor")
	if len(r.Pace) != 0 {
		t.Errorf("a 30-day window has no weekly pace: %+v", r.Pace)
	}
}

// The server's own child keeps stdout open and nobody ever answers.
func TestCodexProbeTimesOutWithOpenPipe(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nsleep 12 &\nwait\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := runUntilReply(p, nil, "{}\n", 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > cliProbeTimeout+3*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestCodexProbeKeepsStdinOpenUntilReply(t *testing.T) {
	f := newFixture(t)
	// Like codex app-server: quits at end of input, answers id 2 after a delay.
	fakeCLI(t, f, "codex", `read a; read b; read c
( sleep 0.3; echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":7,"windowDurationMins":300}}}}' ) &
job=$!
cat >/dev/null
kill $job 2>/dev/null
`)
	w, msg := probeCodexAppServer(testNow)
	if msg != "" || len(w) != 1 || *w[0].UsedPercent != 7 {
		t.Errorf("windows=%+v msg=%q", w, msg)
	}
}
