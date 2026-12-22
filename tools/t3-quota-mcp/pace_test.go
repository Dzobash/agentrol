package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	stale := false
	gate := func(now float64) DispatchTarget {
		r, err := collectQuotas([]string{"muse"}, true, &now)
		if err != nil {
			t.Fatal(err)
		}
		s := snap(t, r, "muse")
		status, stale = s.Status, s.Stale
		return target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "muse")
	}
	if g := gate(testNow); g.CanStart || status != "exhausted" {
		t.Errorf("must be blocked while used up: %+v", g)
	}
	fakeCLI(t, f, "muse", "echo 'No usage data (server_sent_no_usage)'\n")
	for _, after := range []float64{180, 400, 900, 1000} { // before, at, and after StaleThresholdSec
		if g := gate(testNow + after); !g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 50 || status != "ok" || stale != (after > StaleThresholdSec) {
			t.Errorf("at +%vs: want startable with weekly=50 status=ok stale=%v, got status=%s stale=%v target=%+v",
				after, after > StaleThresholdSec, status, stale, g)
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

func writeCodexRollout(t *testing.T, dir, name string, mtime float64, lines []string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-"+name+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	touchAt(t, p, mtime)
	return p
}

func codexLimitLine(ts float64, rl map[string]any, tokens map[string]any) string {
	p := map[string]any{"type": "token_count", "rate_limits": rl}
	if tokens != nil {
		p["info"] = map[string]any{"total_token_usage": tokens}
	}
	b, _ := json.Marshal(map[string]any{"timestamp": epochToISO(ts), "payload": p})
	return string(b)
}

func TestCodexTracksWindowsSeparately(t *testing.T) {
	t.Run("across files with tokens and epoch propagation", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
		writeCodexRollout(t, dir, "a", testNow-10, []string{
			codexLimitLine(testNow-20, map[string]any{"primary": map[string]any{"used_percent": 30}},
				map[string]any{"input_tokens": 100, "output_tokens": 10}),
		})
		writeCodexRollout(t, dir, "b", testNow-200, []string{
			codexLimitLine(testNow-210, map[string]any{"primary": map[string]any{"used_percent": 50}}, nil),
		})
		writeCodexRollout(t, dir, "c", testNow-400, []string{
			codexLimitLine(testNow-410, map[string]any{"primary": map[string]any{"used_percent": 80}}, nil),
		})
		writeCodexRollout(t, dir, "d", testNow-600, []string{
			codexLimitLine(testNow-610, map[string]any{
				"primary":   map[string]any{"used_percent": 99},
				"secondary": map[string]any{"used_percent": 93},
			}, nil),
		})

		got := readCodexLocalLogs(f.home, testNow)
		if len(got.Windows) != 2 {
			t.Fatalf("windows = %+v, want primary and secondary", got.Windows)
		}
		if got.Windows[0].ID != "primary" || *got.Windows[0].UsedPercent != 30 ||
			got.Windows[0].ObservedEpoch == nil || *got.Windows[0].ObservedEpoch != testNow-20 {
			t.Errorf("primary = %+v", got.Windows[0])
		}
		if got.Windows[1].ID != "secondary" || *got.Windows[1].UsedPercent != 93 ||
			got.Windows[1].ObservedEpoch == nil || *got.Windows[1].ObservedEpoch != testNow-610 {
			t.Errorf("secondary = %+v", got.Windows[1])
		}
		if got.LimitsEpoch == nil || *got.LimitsEpoch != testNow-20 {
			t.Errorf("LimitsEpoch = %v, want %v", ptrStr(got.LimitsEpoch), testNow-20)
		}
		if got.Tokens5h.InputTokens != 100 || got.Tokens5h.OutputTokens != 10 || got.Tokens5h.Turns != 1 {
			t.Errorf("Tokens5h = %+v", got.Tokens5h)
		}

		// A T3 cache weekly reading newer than testNow-610 (but older than testNow-20)
		// must beat Codex's older weekly reading instead of losing to primary's epoch.
		writeJSON(t, filepath.Join(f.t3Home, "caches", "codex.json"), map[string]any{
			"instanceId": "codex",
			"usageLimits": map[string]any{
				"checkedAt": epochToISO(testNow - 500),
				"windows":   []any{map[string]any{"id": "secondary", "usedPercent": 55, "windowDurationMins": 10080}},
			},
		})
		s := snap(t, collect(t, []string{"codex"}, testNow), "codex")
		if len(s.Windows) != 2 {
			t.Fatalf("merged windows = %+v", s.Windows)
		}
		var secUsed pyFloat
		for _, w := range s.Windows {
			if w.ID == "secondary" && w.UsedPercent != nil {
				secUsed = *w.UsedPercent
			}
		}
		if secUsed != 55 {
			t.Errorf("secondary used = %v, want 55 from newer T3 cache: %+v", secUsed, s.Windows)
		}
	})

	t.Run("same file splits newer primary and older secondary", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
		writeCodexRollout(t, dir, "split", testNow-10, []string{
			codexLimitLine(testNow-200, map[string]any{"secondary": map[string]any{"used_percent": 94}}, nil),
			codexLimitLine(testNow-50, map[string]any{"primary": map[string]any{"used_percent": 25}}, nil),
		})
		got := readCodexLocalLogs(f.home, testNow)
		if len(got.Windows) != 2 || *got.Windows[0].UsedPercent != 25 || *got.Windows[1].UsedPercent != 94 {
			t.Fatalf("windows = %+v", got.Windows)
		}
		if *got.Windows[0].ObservedEpoch != testNow-50 || *got.Windows[1].ObservedEpoch != testNow-200 {
			t.Errorf("epochs = %v, %v", *got.Windows[0].ObservedEpoch, *got.Windows[1].ObservedEpoch)
		}
	})

	t.Run("keeps 7-day bound after newest 3 files", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
		for _, tc := range []struct {
			name string
			age  float64
		}{{"n1", 10}, {"n2", 20}, {"n3", 30}} {
			writeCodexRollout(t, dir, tc.name, testNow-tc.age, []string{
				codexLimitLine(testNow-tc.age, map[string]any{"primary": map[string]any{"used_percent": 15}}, nil),
			})
		}
		writeCodexRollout(t, dir, "old", testNow-8*86400, []string{
			codexLimitLine(testNow-8*86400, map[string]any{"secondary": map[string]any{"used_percent": 95}}, nil),
		})
		got := readCodexLocalLogs(f.home, testNow)
		if len(got.Windows) != 1 || got.Windows[0].ID != "primary" {
			t.Errorf("8-day-old 4th file must be skipped by 7-day bound: %+v", got.Windows)
		}
	})
}

func TestCodexBackwardSearchPast250LinesAndTimeLimit(t *testing.T) {
	t.Run("finds reading past 250 lines including long line", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
		lines := []string{
			codexLimitLine(testNow-1200, map[string]any{"secondary": map[string]any{"used_percent": 91}}, nil),
			`{"type":"tool_output","text":"` + strings.Repeat("z", 100*1024) + `"}`,
		}
		pad := `{"type":"tool_output","text":"` + strings.Repeat("x", 2000) + `"}`
		for i := 0; i < 400; i++ {
			lines = append(lines, pad)
		}
		lines = append(lines, codexLimitLine(testNow-100, map[string]any{"primary": map[string]any{"used_percent": 20}}, nil))
		writeCodexRollout(t, dir, "large", testNow-60, lines)

		start := time.Now()
		got := readCodexLocalLogs(f.home, testNow)
		if d := time.Since(start); d > time.Second {
			t.Errorf("backward scan of ~900KB took %v", d)
		}
		if len(got.Windows) != 2 || *got.Windows[0].UsedPercent != 20 || *got.Windows[1].UsedPercent != 91 {
			t.Fatalf("windows = %+v, want primary=20 secondary=91", got.Windows)
		}
	})

	t.Run("readLinesBackward handles small chunks and CRLF", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "lines.txt")
		if err := os.WriteFile(p, []byte("first\r\nsecond-longer\n\r\nthird"), 0o644); err != nil {
			t.Fatal(err)
		}
		var got []string
		err := readLinesBackward(p, 5, time.Time{}, func(line []byte) bool {
			got = append(got, string(line))
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"third", "", "second-longer", "first"}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("stops when time limit expires", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
		lines := []string{
			codexLimitLine(testNow-1200, map[string]any{"secondary": map[string]any{"used_percent": 95}}, nil),
		}
		pad := `{"type":"tool_output","text":"` + strings.Repeat("y", 1000) + `"}`
		for i := 0; i < 500; i++ {
			lines = append(lines, pad)
		}
		lines = append(lines, codexLimitLine(testNow-100, map[string]any{"primary": map[string]any{"used_percent": 20}}, nil))
		writeCodexRollout(t, dir, "slow", testNow-60, lines)

		origClock := codexScanClock
		origFileTimeout := codexLimitsFileTimeout
		defer func() {
			codexScanClock = origClock
			codexLimitsFileTimeout = origFileTimeout
		}()
		base := time.Unix(1_800_000_000, 0)
		calls := 0
		codexLimitsFileTimeout = 50 * time.Millisecond
		codexScanClock = func() time.Time {
			calls++
			// Advance past file timeout after the initial deadline checks and 1 chunk.
			if calls > 4 {
				return base.Add(100 * time.Millisecond)
			}
			return base
		}

		got := readCodexLocalLogs(f.home, testNow)
		if len(got.Windows) != 1 || got.Windows[0].ID != "primary" {
			t.Errorf("expected scan to stop at time limit before finding secondary: %+v", got.Windows)
		}
	})
}

func TestAgedOutInfersSessionWithoutDuration(t *testing.T) {
	sessionWin := Window{ID: "five_hour", RemainingPercent: ptr(pyFloat(0))}
	weeklyWin := Window{ID: "seven_day", RemainingPercent: ptr(pyFloat(0))}
	if agedOut(sessionWin, testNow, testNow+5*3600-10) {
		t.Error("five_hour window without duration must not age out before 5h")
	}
	if !agedOut(sessionWin, testNow, testNow+5*3600) {
		t.Error("five_hour window without duration must age out at 5h")
	}
	if agedOut(weeklyWin, testNow, testNow+5*3600) {
		t.Error("seven_day window without duration must not age out at 5h")
	}
	if !agedOut(weeklyWin, testNow, testNow+7*86400) {
		t.Error("seven_day window without duration must age out at 7d")
	}

	f := newFixture(t)
	museCache(t, f, testNow, map[string]any{"id": "five_hour", "usedPercent": 100})
	if g := museGate(t, testNow+5*3600-10); g.CanStart {
		t.Errorf("must stay blocked before 5h: %+v", g)
	}
	if g := museGate(t, testNow+5*3600); !g.CanStart {
		t.Errorf("must age out at 5h: %+v", g)
	}
}

func TestNewestPerWindowCursorAndAliases(t *testing.T) {
	t.Run("cursor keeps independent weekly windows", func(t *testing.T) {
		f := newFixture(t)
		cursorWin := func(id, label string, used int) map[string]any {
			return map[string]any{
				"id": id, "label": label, "usedPercent": used,
				"windowDurationMins": 10080, "resetsAt": int64(testNow + 86400),
			}
		}
		writeJSON(t, filepath.Join(f.t3Home, "caches", "cursor.json"), map[string]any{
			"instanceId": "cursor",
			"usageLimits": map[string]any{
				"checkedAt": epochToISO(testNow),
				"windows": []any{
					cursorWin("totalPercentUsed", "Overall", 20),
					cursorWin("cursorModels", "Cursor Models", 95),
				},
			},
		})
		if g := target(t, buildDispatchReport(collect(t, []string{"cursor"}, testNow), defaultSessionMin, defaultWeeklyMin, true), "cursor"); g.CanStart {
			t.Fatalf("cursor models at 5%% must block: %+v", g)
		}
		writeJSON(t, filepath.Join(f.t3Home, "caches", "cursor.json"), map[string]any{
			"instanceId": "cursor",
			"usageLimits": map[string]any{
				"checkedAt": epochToISO(testNow + 100),
				"windows":   []any{cursorWin("totalPercentUsed", "Overall", 30)},
			},
		})
		r := collect(t, []string{"cursor"}, testNow+100)
		s := snap(t, r, "cursor")
		if len(s.Windows) != 2 {
			t.Fatalf("cursor lost an independent weekly window: %+v", s.Windows)
		}
		if g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "cursor"); g.CanStart || *g.WeeklyPercent != 5 {
			t.Errorf("cursor models limit must stay enforced: %+v", g)
		}

		// Even generic primary/secondary labels used for weekly windows stay distinct.
		merged, _, _ := newestPerWindow(
			observed([]Window{win("primary", "Overall", 70, 10080, future2)}, ptr(testNow+100), "t3_cache"),
			observed([]Window{
				win("primary", "Overall", 80, 10080, future2),
				win("secondary", "Cursor Models", 5, 10080, future2),
			}, ptr(testNow), "t3_cache"),
		)
		if len(merged) != 2 {
			t.Errorf("weekly primary and secondary must not overwrite each other: %+v", merged)
		}
	})

	t.Run("synonymous ids replace each other", func(t *testing.T) {
		cases := []struct {
			olderID, newerID string
			mins             int64
		}{
			{"5h", "primary", 300},
			{"five_hour", "primary", 300},
			{"five_hour", "5h", 300},
			{"primary", "5h", 300},
			{"weekly", "secondary", 10080},
			{"seven_day", "secondary", 10080},
			{"seven_day", "weekly", 10080},
			{"secondary", "weekly", 10080},
			{"3p-5h", "claude-gpt-5h", 300},
		}
		for _, tc := range cases {
			merged, _, _ := newestPerWindow(
				observed([]Window{win(tc.newerID, tc.newerID, 80, tc.mins, future2)}, ptr(testNow+60), "vendor_cli"),
				observed([]Window{win(tc.olderID, tc.olderID, 5, tc.mins, future2)}, ptr(testNow), "t3_cache"),
			)
			if len(merged) != 1 || merged[0].ID != tc.newerID || *merged[0].RemainingPercent != 80 {
				t.Errorf("%s -> %s: got %+v, want single %s at 80%%", tc.olderID, tc.newerID, merged, tc.newerID)
			}
		}
	})
}

func TestMCPNoLiveProbeFlagBlocksVendorCLI(t *testing.T) {
	if testBinary == "" {
		t.Fatal("test binary failed to build (see TestMain output)")
	}
	f := newFixture(t)
	marker := filepath.Join(f.root, "cli-ran")
	for _, cli := range []string{"muse", "codex", "agy"} {
		fakeCLI(t, f, cli, "echo "+cli+" >> '"+marker+"'\necho 'Window: 10% used, resets in 4h'\n")
	}
	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_provider_quotas","arguments":{"providers":["muse","codex","antigravity"],"allow_live_cli_probe":true}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"recommend_available_providers","arguments":{"providers":["muse","codex","antigravity"],"allow_live_cli_probe":true}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_dispatch_eligibility","arguments":{"providers":["muse","codex","antigravity"],"allow_live_cli_probe":true}}}`,
	}
	cmd := exec.Command(testBinary, "--mcp", "--no-live-probe")
	cmd.Stdin = strings.NewReader(strings.Join(reqs, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("mcp --no-live-probe failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d responses: %s", len(lines), out)
	}
	for i, line := range lines {
		var resp map[string]any
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("response %d bad JSON: %v", i, err)
		}
		if resp["result"].(map[string]any)["isError"] != false {
			t.Errorf("response %d isError: %s", i, line)
		}
	}
	if data, err := os.ReadFile(marker); err == nil {
		t.Fatalf("vendor CLI ran despite --mcp --no-live-probe: %s", data)
	}
}

func TestFreshSessionStillProbesStaleWeekly(t *testing.T) {
	f := newFixture(t)
	runsFile := filepath.Join(f.root, "muse-runs")
	fakeCLI(t, f, "muse", "echo run >> '"+runsFile+"'\necho 'Weekly: 20% used, resets in 5d'\n")
	countRuns := func() int {
		data, err := os.ReadFile(runsFile)
		if err != nil {
			return 0
		}
		return strings.Count(string(data), "run\n")
	}

	// Seed a weekly reading that will be >15m stale by testNow.
	weeklyObs := testNow - StaleThresholdSec - 10
	museCache(t, f, weeklyObs, map[string]any{
		"id": "weekly", "usedPercent": 95, "windowDurationMins": 10080, "resetsAt": int64(testNow + 5*86400),
	})
	collect(t, []string{"muse"}, weeklyObs)

	// Add a fresh session reading only; weekly stays stale.
	museCache(t, f, testNow-30, map[string]any{
		"id": "5h", "usedPercent": 10, "windowDurationMins": 300, "resetsAt": int64(testNow + 3600),
	})
	now := testNow
	r, err := collectQuotas([]string{"muse"}, true, &now)
	if err != nil {
		t.Fatal(err)
	}
	if n := countRuns(); n != 1 {
		t.Fatalf("expected 1 live probe for stale weekly window despite fresh session, got %d", n)
	}
	g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "muse")
	if !g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 80 || g.SessionPercent == nil || *g.SessionPercent != 90 {
		t.Errorf("expected fresh weekly=80 and session=90: %+v", g)
	}

	// Now have the probe return only a session reading while weekly becomes stale again;
	// MinLiveProbeTTLSec (300s) must still throttle back-to-back probes.
	fakeCLI(t, f, "muse", "echo run >> '"+runsFile+"'\necho 'Window: 15% used, resets in 4h'\n")
	museCache(t, f, testNow+100, map[string]any{
		"id": "weekly", "usedPercent": 40, "windowDurationMins": 10080, "resetsAt": int64(testNow + 5*86400),
	})
	// Force a fresh weekly reading at testNow+100, then jump past StaleThresholdSec.
	t1 := testNow + 100
	collect(t, []string{"muse"}, t1)
	museCache(t, f, t1+StaleThresholdSec+5, map[string]any{
		"id": "5h", "usedPercent": 12, "windowDurationMins": 300, "resetsAt": int64(t1 + 4*3600),
	})
	t2 := t1 + StaleThresholdSec + 10
	if _, err := collectQuotas([]string{"muse"}, true, &t2); err != nil {
		t.Fatal(err)
	}
	if n := countRuns(); n != 2 {
		t.Fatalf("expected 2nd probe once weekly is stale again, got %d", n)
	}
	t3 := t2 + LocalCacheTTLSec + 1 // < MinLiveProbeTTLSec (300s) after t2
	if _, err := collectQuotas([]string{"muse"}, true, &t3); err != nil {
		t.Fatal(err)
	}
	if n := countRuns(); n != 2 {
		t.Errorf("expected probe to stay throttled within MinLiveProbeTTLSec, got %d runs", n)
	}
	t4 := t2 + MinLiveProbeTTLSec + 1
	if _, err := collectQuotas([]string{"muse"}, true, &t4); err != nil {
		t.Fatal(err)
	}
	if n := countRuns(); n != 3 {
		t.Errorf("expected probe to run again after MinLiveProbeTTLSec, got %d runs", n)
	}
}

func TestWindowKindSessionIDsWithoutDuration(t *testing.T) {
	for _, id := range []string{"5h", "five_hour", "primary", "session"} {
		w := Window{ID: id, Label: id, RemainingPercent: ptr(pyFloat(12))}
		if got := windowKind(w); got != "session" {
			t.Errorf("windowKind(%q without duration) = %q, want session", id, got)
		}
	}

	// Codex "primary" without duration or descriptive label is gated as session (15%)
	// and ages out after 5h rather than 7d.
	r := dispatchFor(t, map[string]Snapshot{
		"codex": {Windows: []Window{{ID: "primary", Label: "primary", RemainingPercent: ptr(pyFloat(12))}}},
	}, "codex")
	if g := target(t, r, "codex"); g.CanStart || g.SessionPercent == nil || *g.SessionPercent != 12 {
		t.Errorf("primary without duration at 12%% must be blocked as session: %+v", g)
	}
	primaryNoDur := Window{ID: "primary", Label: "primary", RemainingPercent: ptr(pyFloat(5))}
	if agedOut(primaryNoDur, testNow, testNow+5*3600-10) {
		t.Error("primary without duration must not age out before 5h")
	}
	if !agedOut(primaryNoDur, testNow, testNow+5*3600) {
		t.Error("primary without duration must age out at 5h")
	}

	// A "primary" window with an explicit weekly duration stays weekly (10% threshold).
	rw := dispatchFor(t, map[string]Snapshot{
		"cursor": {Windows: []Window{win("primary", "Overall", 12, 10080, future2)}},
	}, "cursor")
	if g := target(t, rw, "cursor"); !g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 12 {
		t.Errorf("primary with weekly duration at 12%% must stay weekly and allowed: %+v", g)
	}
}

func TestT3CachesMergePerProviderOrderIndependent(t *testing.T) {
	cases := []struct {
		name, olderFile, newerFile string
	}{
		{"older read first", "01-older.json", "02-newer.json"},
		{"newer read first", "01-newer.json", "02-older.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			writeJSON(t, filepath.Join(f.t3Home, "caches", tc.olderFile), map[string]any{
				"instanceId": "codex-a",
				"driver":     "codex",
				"usageLimits": map[string]any{
					"checkedAt":    epochToISO(testNow - 1200),
					"windows":      []any{map[string]any{"id": "secondary", "usedPercent": 95, "windowDurationMins": 10080, "resetsAt": int64(testNow + 86400)}},
					"unavailable":  map[string]any{"reason": "old"},
					"resetCredits": map[string]any{"availableCount": 3},
				},
			})
			writeJSON(t, filepath.Join(f.t3Home, "caches", tc.newerFile), map[string]any{
				"instanceId": "codex-b",
				"driver":     "codex",
				"usageLimits": map[string]any{
					"checkedAt":    epochToISO(testNow - 60),
					"windows":      []any{map[string]any{"id": "primary", "usedPercent": 10, "windowDurationMins": 300, "resetsAt": int64(testNow + 3600)}},
					"unavailable":  map[string]any{"reason": "new"},
					"resetCredits": map[string]any{"availableCount": 1},
				},
			})

			entries := readT3ProviderCaches(f.t3Home, testNow)
			e, ok := entries["codex"]
			if !ok {
				t.Fatalf("missing codex entry: %+v", entries)
			}
			if len(e.Windows) != 2 {
				t.Fatalf("windows = %+v, want merged primary and secondary", e.Windows)
			}
			if e.Windows[0].ID != "primary" || *e.Windows[0].UsedPercent != 10 || e.Windows[0].ObservedEpoch == nil || *e.Windows[0].ObservedEpoch != testNow-60 {
				t.Errorf("windows[0] = %+v", e.Windows[0])
			}
			if e.Windows[1].ID != "secondary" || *e.Windows[1].UsedPercent != 95 || e.Windows[1].ObservedEpoch == nil || *e.Windows[1].ObservedEpoch != testNow-1200 {
				t.Errorf("windows[1] = %+v", e.Windows[1])
			}
			if e.UnavailableReason != "new" {
				t.Errorf("UnavailableReason = %q, want new", e.UnavailableReason)
			}
			if e.ResetCredits == nil || e.ResetCredits.AvailableCount != 1 {
				t.Errorf("ResetCredits = %+v, want count 1", e.ResetCredits)
			}
			if e.ObservedEpoch == nil || *e.ObservedEpoch != testNow-60 {
				t.Errorf("ObservedEpoch = %v, want %v", ptrStr(e.ObservedEpoch), testNow-60)
			}

			// collectQuotas must propagate the per-window epoch from the merged T3 caches.
			r := collect(t, []string{"codex"}, testNow)
			s := snap(t, r, "codex")
			if !s.Stale || s.StalenessSeconds == nil || *s.StalenessSeconds != 1200 {
				t.Errorf("codex snapshot should be stale at 1200s from older weekly window: stale=%v staleness=%v", s.Stale, ptrStr(s.StalenessSeconds))
			}
			d := buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true)
			if len(d.StaleData) != 1 || d.StaleData[0] != "codex" {
				t.Errorf("stale_data = %v, want [codex]", d.StaleData)
			}
		})
	}

	t.Run("newer empty unavailable file keeps older window and overrides metadata", func(t *testing.T) {
		f := newFixture(t)
		writeJSON(t, filepath.Join(f.t3Home, "caches", "01-new.json"), map[string]any{
			"instanceId": "codex-new",
			"driver":     "codex",
			"usageLimits": map[string]any{
				"checkedAt":   epochToISO(testNow - 30),
				"windows":     []any{},
				"unavailable": map[string]any{"reason": "down"},
			},
		})
		writeJSON(t, filepath.Join(f.t3Home, "caches", "02-old.json"), map[string]any{
			"instanceId": "codex-old",
			"driver":     "codex",
			"usageLimits": map[string]any{
				"checkedAt":    epochToISO(testNow - 500),
				"windows":      []any{map[string]any{"id": "secondary", "usedPercent": 92, "windowDurationMins": 10080}},
				"resetCredits": map[string]any{"availableCount": 4},
			},
		})
		e := readT3ProviderCaches(f.t3Home, testNow)["codex"]
		if len(e.Windows) != 1 || e.Windows[0].ID != "secondary" || *e.Windows[0].UsedPercent != 92 {
			t.Fatalf("older weekly window lost: %+v", e.Windows)
		}
		if e.UnavailableReason != "down" || e.ResetCredits != nil {
			t.Errorf("metadata should come from newer file: reason=%q credits=%+v", e.UnavailableReason, e.ResetCredits)
		}
		if e.ObservedEpoch == nil || *e.ObservedEpoch != testNow-500 {
			t.Errorf("ObservedEpoch = %v, want %v", ptrStr(e.ObservedEpoch), testNow-500)
		}
	})
}

func TestFinalizeSnapshotMarksStalePerKeptWindow(t *testing.T) {
	obsFresh := epochToISO(testNow - 60)
	s := Snapshot{
		Provider:   "codex",
		ObservedAt: &obsFresh,
		Windows: []Window{
			{ID: "primary", Label: "Session", RemainingPercent: ptr(pyFloat(80)), ObservedEpoch: ptr(testNow - 60)},
			{ID: "secondary", Label: "Weekly", RemainingPercent: ptr(pyFloat(50)), ObservedEpoch: ptr(testNow - 1200)},
		},
	}
	fin := finalizeSnapshot(s, testNow)
	if !fin.Stale || fin.StalenessSeconds == nil || *fin.StalenessSeconds != 1200 {
		t.Fatalf("stale=%v staleness=%v, want true / 1200", fin.Stale, ptrStr(fin.StalenessSeconds))
	}
	pm := newProviderMap()
	pm.Set("codex", fin)
	rep := buildDispatchReport(&Report{GeneratedAt: epochToISO(testNow), Providers: pm}, defaultSessionMin, defaultWeeklyMin, true)
	if len(rep.StaleData) != 1 || rep.StaleData[0] != "codex" {
		t.Errorf("stale_data = %v, want [codex]", rep.StaleData)
	}

	// Boundary: exactly 900s is fresh, 901s is stale.
	for _, tc := range []struct {
		age  float64
		want bool
	}{{900, false}, {901, true}} {
		sb := Snapshot{
			Provider:   "codex",
			ObservedAt: &obsFresh,
			Windows: []Window{
				{ID: "primary", Label: "Session", RemainingPercent: ptr(pyFloat(80)), ObservedEpoch: ptr(testNow - 60)},
				{ID: "secondary", Label: "Weekly", RemainingPercent: ptr(pyFloat(50)), ObservedEpoch: ptr(testNow - tc.age)},
			},
		}
		if got := finalizeSnapshot(sb, testNow).Stale; got != tc.want {
			t.Errorf("at age=%vs: Stale=%v, want %v", tc.age, got, tc.want)
		}
	}

	// An aged-out window is dropped and must not mark a fresh snapshot stale.
	sa := Snapshot{
		Provider:   "codex",
		ObservedAt: &obsFresh,
		Windows: []Window{
			{ID: "primary", Label: "Session", RemainingPercent: ptr(pyFloat(80)), ObservedEpoch: ptr(testNow - 60)},
			{ID: "five_hour", Label: "Old", RemainingPercent: ptr(pyFloat(5)), ObservedEpoch: ptr(testNow - 6*3600)},
		},
	}
	fa := finalizeSnapshot(sa, testNow)
	if len(fa.Windows) != 1 || fa.Stale || fa.StalenessSeconds == nil || *fa.StalenessSeconds != 60 {
		t.Errorf("aged-out window should not make snapshot stale: len=%d stale=%v staleness=%v", len(fa.Windows), fa.Stale, ptrStr(fa.StalenessSeconds))
	}
}

func TestT3SQLiteCustomInstanceFallsBackToDefaultProvider(t *testing.T) {
	f := newFixture(t)
	lockEnd := epochToISO(testNow + 600)
	db := execSQL(t, filepath.Join(f.t3Home, "userdata", "statev2.sqlite"),
		`CREATE TABLE orchestration_v2_projection_provider_threads (
			provider_thread_id TEXT PRIMARY KEY, thread_id TEXT, provider TEXT, driver TEXT, provider_instance_id TEXT)`,
		`CREATE TABLE orchestration_v2_projection_provider_turns (
			provider_turn_id TEXT PRIMARY KEY, thread_id TEXT, provider_thread_id TEXT,
			started_at TEXT, completed_at TEXT, payload_json TEXT)`,
		`CREATE TABLE orchestration_v2_projection_threads (
			thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`,
	)
	lockPayload, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": lockEnd})
	if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_threads VALUES ('th-1', 'codex', 'codex-a', ?)`, string(lockPayload)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_provider_threads VALUES ('pth-1', 'th-1', 'codex', 'codex', 'codex-a')`); err != nil {
		t.Fatal(err)
	}
	turnPayload, _ := json.Marshal(map[string]any{"turnTokenUsage": map[string]any{"inputTokens": 123, "outputTokens": 45}})
	if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_provider_turns VALUES ('turn-1', 'th-1', 'pth-1', ?, ?, ?)`,
		epochToISO(testNow-120), epochToISO(testNow-100), string(turnPayload)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	r := collect(t, []string{"codex"}, testNow)
	s := snap(t, r, "codex")
	if s.LocalUsage5h.InputTokens != 123 || s.LocalUsage5h.OutputTokens != 45 || s.LocalUsage5h.Turns != 1 {
		t.Errorf("custom instance token fallback failed: %+v", s.LocalUsage5h)
	}
	g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "codex")
	if g.CanStart || g.EligibleAgainAt == nil || *g.EligibleAgainAt != lockEnd {
		t.Errorf("custom instance lockout was skipped: %+v", g)
	}
}

func TestNewestPerWindowEqualTimeKeepsLowestRemaining(t *testing.T) {
	obsHigh := observed([]Window{win("secondary", "Weekly", 80, 10080, future2)}, ptr(testNow), "t3_cache")
	obsLow := observed([]Window{win("secondary", "Weekly", 5, 10080, future2)}, ptr(testNow), "t3_cache")
	for _, tc := range []struct {
		name string
		obs  []observation
	}{
		{"high then low", []observation{obsHigh, obsLow}},
		{"low then high", []observation{obsLow, obsHigh}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wins, _, _ := newestPerWindow(tc.obs...)
			if len(wins) != 1 || wins[0].RemainingPercent == nil || *wins[0].RemainingPercent != 5 {
				t.Errorf("got %+v, want single window at 5%% remaining", wins)
			}
		})
	}

	for _, tc := range []struct {
		name, firstFile, secondFile string
		firstUsed, secondUsed       int
	}{
		{"t3 cache high then low", "01-high.json", "02-low.json", 20, 95},
		{"t3 cache low then high", "01-low.json", "02-high.json", 95, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			writeJSON(t, filepath.Join(f.t3Home, "caches", tc.firstFile), map[string]any{
				"instanceId": "codex-1", "driver": "codex",
				"usageLimits": map[string]any{
					"checkedAt": epochToISO(testNow),
					"windows":   []any{map[string]any{"id": "secondary", "usedPercent": tc.firstUsed, "windowDurationMins": 10080}},
				},
			})
			writeJSON(t, filepath.Join(f.t3Home, "caches", tc.secondFile), map[string]any{
				"instanceId": "codex-2", "driver": "codex",
				"usageLimits": map[string]any{
					"checkedAt": epochToISO(testNow),
					"windows":   []any{map[string]any{"id": "secondary", "usedPercent": tc.secondUsed, "windowDurationMins": 10080}},
				},
			})
			wins := readT3ProviderCaches(f.t3Home, testNow)["codex"].Windows
			if len(wins) != 1 || wins[0].RemainingPercent == nil || *wins[0].RemainingPercent != 5 {
				t.Errorf("got %+v, want single window at 5%% remaining", wins)
			}
		})
	}
}

func TestMCPCacheErrorHidesPath(t *testing.T) {
	if testBinary == "" {
		t.Fatal("test binary failed to build (see TestMain output)")
	}
	f := newFixture(t)
	badCache := filepath.Join(f.root, "not-a-dir")
	if err := os.WriteFile(badCache, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", badCache)

	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_provider_quotas","arguments":{"allow_live_cli_probe":false}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"recommend_available_providers","arguments":{"allow_live_cli_probe":false}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_dispatch_eligibility","arguments":{"allow_live_cli_probe":false}}}`,
	}
	var stderr strings.Builder
	cmd := exec.Command(testBinary, "--mcp", "--no-live-probe")
	cmd.Stdin = strings.NewReader(strings.Join(reqs, "\n") + "\n")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("mcp exited with error: %v (stderr=%s)", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d responses: %s", len(lines), out)
	}
	for i, line := range lines {
		var resp map[string]any
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("response %d bad JSON: %v", i, err)
		}
		res := resp["result"].(map[string]any)
		text := res["content"].([]any)[0].(map[string]any)["text"].(string)
		if res["isError"] != true {
			t.Errorf("response %d isError = %v, want true", i, res["isError"])
		}
		if !strings.Contains(text, mcpCollectError) {
			t.Errorf("response %d missing fixed error message: %s", i, text)
		}
		for _, secret := range []string{f.root, "not-a-dir", "t3-quota-mcp"} {
			if strings.Contains(line, secret) {
				t.Errorf("response %d leaked %q: %s", i, secret, line)
			}
		}
	}
	if !strings.Contains(stderr.String(), "not-a-dir") {
		t.Errorf("expected detailed path error on stderr, got %q", stderr.String())
	}
}

func TestWindowBeatsTieOrder(t *testing.T) {
	w := func(id, label string, rem float64, resets string) Window {
		r := pyFloat(rem)
		out := Window{ID: id, Label: label, RemainingPercent: &r}
		if resets != "" {
			out.ResetsAt = &resets
		}
		return out
	}
	early := epochToISO(testNow + 3600)
	late := epochToISO(testNow + 7200)

	cases := []struct {
		name              string
		winA, winB        Window
		epochA, epochB    float64
		wantID, wantLabel string
		wantRem           pyFloat
		wantResets        string
	}{
		{"newer epoch beats lower remaining", w("secondary", "A", 80, early), w("secondary", "B", 5, late), testNow + 10, testNow, "secondary", "A", 80, early},
		{"equal epoch picks lower remaining", w("secondary", "A", 80, late), w("secondary", "B", 5, early), testNow, testNow, "secondary", "B", 5, early},
		{"equal time and remaining picks later reset", w("secondary", "A", 40, early), w("secondary", "B", 40, late), testNow, testNow, "secondary", "B", 40, late},
		{"equal time and remaining known reset beats nil", w("secondary", "A", 40, ""), w("secondary", "B", 40, early), testNow, testNow, "secondary", "B", 40, early},
		{"equal everything else picks smaller id", w("secondary", "Z", 40, early), w("weekly", "A", 40, early), testNow, testNow, "secondary", "Z", 40, early},
		{"equal id picks smaller label", w("secondary", "Beta", 40, early), w("secondary", "Alpha", 40, early), testNow, testNow, "secondary", "Alpha", 40, early},
	}

	for _, tc := range cases {
		for _, order := range []struct {
			name string
			obs  []observation
		}{
			{"A then B", []observation{observed([]Window{tc.winA}, ptr(tc.epochA), "t3_cache"), observed([]Window{tc.winB}, ptr(tc.epochB), "t3_cache")}},
			{"B then A", []observation{observed([]Window{tc.winB}, ptr(tc.epochB), "t3_cache"), observed([]Window{tc.winA}, ptr(tc.epochA), "t3_cache")}},
		} {
			t.Run(tc.name+"/"+order.name, func(t *testing.T) {
				wins, _, _ := newestPerWindow(obsOrEmpty(order.obs)...)
				if len(wins) != 1 {
					t.Fatalf("got %d windows: %+v", len(wins), wins)
				}
				got := wins[0]
				gotReset := ""
				if got.ResetsAt != nil {
					gotReset = *got.ResetsAt
				}
				if got.ID != tc.wantID || got.Label != tc.wantLabel || *got.RemainingPercent != tc.wantRem || gotReset != tc.wantResets {
					t.Errorf("got %+v, want id=%s label=%s rem=%v reset=%s", got, tc.wantID, tc.wantLabel, tc.wantRem, tc.wantResets)
				}
			})
		}
	}

	// Equal-epoch observations from different sources also return a deterministic source.
	obs1 := observed([]Window{w("secondary", "W", 50, early)}, ptr(testNow), "t3_cache")
	obs2 := observed([]Window{w("secondary", "W", 50, early)}, ptr(testNow), "harness_logs")
	_, _, s1 := newestPerWindow(obs1, obs2)
	_, _, s2 := newestPerWindow(obs2, obs1)
	if s1 != s2 {
		t.Errorf("equal-epoch source depends on order: %q vs %q", s1, s2)
	}
}

func obsOrEmpty(in []observation) []observation { return in }

func TestCodexLocalLogsEqualTimeTies(t *testing.T) {
	t.Run("lower remaining wins in both file orders", func(t *testing.T) {
		for _, tc := range []struct {
			name, first, second string
			firstUsed, secUsed  int
		}{
			{"high then low", "01-high", "02-low", 20, 95},
			{"low then high", "01-low", "02-high", 95, 20},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newFixture(t)
				dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
				writeCodexRollout(t, dir, tc.first, testNow-60, []string{
					codexLimitLine(testNow-60, map[string]any{"secondary": map[string]any{"used_percent": tc.firstUsed}}, nil),
				})
				writeCodexRollout(t, dir, tc.second, testNow-60, []string{
					codexLimitLine(testNow-60, map[string]any{"secondary": map[string]any{"used_percent": tc.secUsed}}, nil),
				})
				got := readCodexLocalLogs(f.home, testNow)
				if len(got.Windows) != 1 || *got.Windows[0].RemainingPercent != 5 {
					t.Errorf("got %+v, want 5%% remaining", got.Windows)
				}
			})
		}
	})

	t.Run("later reset wins in both file orders", func(t *testing.T) {
		early := epochToISO(testNow + 3600)
		late := epochToISO(testNow + 7200)
		for _, tc := range []struct {
			name, first, second  string
			firstReset, secReset string
		}{
			{"early then late", "01-early", "02-late", early, late},
			{"late then early", "01-late", "02-early", late, early},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newFixture(t)
				dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
				writeCodexRollout(t, dir, tc.first, testNow-60, []string{
					codexLimitLine(testNow-60, map[string]any{"secondary": map[string]any{"used_percent": 50, "resets_at": tc.firstReset}}, nil),
				})
				writeCodexRollout(t, dir, tc.second, testNow-60, []string{
					codexLimitLine(testNow-60, map[string]any{"secondary": map[string]any{"used_percent": 50, "resets_at": tc.secReset}}, nil),
				})
				got := readCodexLocalLogs(f.home, testNow)
				if len(got.Windows) != 1 || got.Windows[0].ResetsAt == nil || *got.Windows[0].ResetsAt != late {
					t.Errorf("got %+v, want resets_at=%s", got.Windows, late)
				}
			})
		}
	})
}

func TestT3CacheEqualTimeMetaOrderIndependent(t *testing.T) {
	writePair := func(t *testing.T, f *fixture, a, b map[string]any) t3CacheEntry {
		t.Helper()
		writeJSON(t, filepath.Join(f.t3Home, "caches", "01-a.json"), a)
		writeJSON(t, filepath.Join(f.t3Home, "caches", "02-b.json"), b)
		return readT3ProviderCaches(f.t3Home, testNow)["codex"]
	}
	early := epochToISO(testNow + 3600)
	late := epochToISO(testNow + 7200)
	base := func(id string, ul map[string]any) map[string]any {
		ul["checkedAt"] = epochToISO(testNow)
		return map[string]any{"instanceId": id, "driver": "codex", "usageLimits": ul}
	}

	// Non-empty unavailable beats empty regardless of file order.
	u1 := base("codex-1", map[string]any{"unavailable": map[string]any{"reason": "reason-a"}})
	u2 := base("codex-2", map[string]any{"resetCredits": map[string]any{"availableCount": 3}})
	for _, tc := range []struct {
		name string
		a, b map[string]any
	}{{"unavail first", u1, u2}, {"unavail second", u2, u1}} {
		t.Run(tc.name, func(t *testing.T) {
			e := writePair(t, newFixture(t), tc.a, tc.b)
			if e.UnavailableReason != "reason-a" || e.ResetCredits != nil {
				t.Errorf("got reason=%q credits=%+v, want reason-a/nil", e.UnavailableReason, e.ResetCredits)
			}
		})
	}

	// Smaller reset-credit count wins regardless of file order.
	c1 := base("codex-1", map[string]any{"resetCredits": map[string]any{"availableCount": 3}})
	c2 := base("codex-2", map[string]any{"resetCredits": map[string]any{"availableCount": 1}})
	for _, tc := range []struct {
		name string
		a, b map[string]any
	}{{"high first", c1, c2}, {"low first", c2, c1}} {
		t.Run(tc.name, func(t *testing.T) {
			e := writePair(t, newFixture(t), tc.a, tc.b)
			if e.ResetCredits == nil || e.ResetCredits.AvailableCount != 1 {
				t.Errorf("got credits=%+v, want count 1", e.ResetCredits)
			}
		})
	}

	// Equal count breaks on later expiry regardless of file order.
	e1 := base("codex-1", map[string]any{"resetCredits": map[string]any{"availableCount": 2, "nextExpiresAt": early}})
	e2 := base("codex-2", map[string]any{"resetCredits": map[string]any{"availableCount": 2, "nextExpiresAt": late}})
	for _, tc := range []struct {
		name string
		a, b map[string]any
	}{{"early first", e1, e2}, {"late first", e2, e1}} {
		t.Run(tc.name, func(t *testing.T) {
			e := writePair(t, newFixture(t), tc.a, tc.b)
			if e.ResetCredits == nil || e.ResetCredits.NextExpiresAt == nil || *e.ResetCredits.NextExpiresAt != late {
				t.Errorf("got credits=%+v, want expiry %s", e.ResetCredits, late)
			}
		})
	}
}

func TestMCPToolsRedactSourceAndProbeErrors(t *testing.T) {
	if testBinary == "" {
		t.Fatal("test binary failed to build (see TestMain output)")
	}
	f := newFixture(t)
	secretDir := filepath.Join(f.root, "synthetic-secret-path")
	binDir := filepath.Join(f.root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Missing interpreters cause fork/exec *os.PathError containing secretDir.
	if err := os.WriteFile(filepath.Join(binDir, "muse"), []byte("#!"+secretDir+"/no-muse\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!"+secretDir+"/no-agy\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	codexScript := "#!/bin/sh\nread a; read b; read c\necho '{\"id\":2,\"error\":{\"message\":\"boom at " + secretDir + "/codex.db\"}}'\n"
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte(codexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":/usr/bin:/bin")

	// T3 cache unavailable reasons containing synthetic paths.
	writeJSON(t, filepath.Join(f.t3Home, "caches", "opencode.json"), map[string]any{
		"instanceId": "opencode",
		"usageLimits": map[string]any{
			"checkedAt":   epochToISO(testNow),
			"windows":     []any{},
			"unavailable": map[string]any{"reason": "failed reading " + secretDir + "/opencode.json"},
		},
	})
	writeJSON(t, filepath.Join(f.t3Home, "caches", "cursor.json"), map[string]any{
		"instanceId": "cursor",
		"usageLimits": map[string]any{
			"checkedAt":   epochToISO(testNow),
			"windows":     []any{},
			"unavailable": map[string]any{"reason": "BYOK leaked " + secretDir + "/cursor.json"},
		},
	})

	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_provider_quotas","arguments":{"providers":["muse","antigravity","codex","opencode","cursor"],"allow_live_cli_probe":true}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"recommend_available_providers","arguments":{"providers":["muse","antigravity","codex","opencode","cursor"],"allow_live_cli_probe":true}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_dispatch_eligibility","arguments":{"providers":["muse","antigravity","codex","opencode","cursor"],"allow_live_cli_probe":true}}}`,
		"Content-Length: " + secretDir + "\r\n\r\n",
		"[1,2]",
	}
	var stderr strings.Builder
	cmd := exec.Command(testBinary, "--mcp")
	cmd.Stdin = strings.NewReader(strings.Join(reqs, "\n") + "\n")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("mcp failed: %v (stderr=%s)", err, stderr.String())
	}
	r := bufio.NewReader(bytes.NewReader(out))
	var lines []string
	for {
		body, _, rerr := readMCPMessage(r)
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("readMCPMessage failed: %v", rerr)
		}
		lines = append(lines, string(body))
	}
	if len(lines) != 5 {
		t.Fatalf("got %d responses: %q", len(lines), out)
	}
	for i, line := range lines {
		for _, secret := range []string{f.root, "synthetic-secret-path", "no-muse", "no-agy", "codex.db", "opencode.json", "cursor.json", "boom at"} {
			if strings.Contains(line, secret) {
				t.Errorf("response %d leaked %q: %s", i, secret, line)
			}
		}
	}
	for _, want := range []string{
		"muse usage probe failed",
		"agy usage probe failed",
		"codex account/rateLimits/read failed",
		t3UnavailableFixed,
		t3UnavailableBYOK,
	} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("get_provider_quotas missing fixed message %q: %s", want, lines[0])
		}
	}
	for _, diag := range []string{"synthetic-secret-path", "codex.db", "opencode.json", "cursor.json"} {
		if !strings.Contains(stderr.String(), diag) {
			t.Errorf("expected diagnostic %q on stderr, got %q", diag, stderr.String())
		}
	}
}

func TestOlderCacheFormatDropsNotesAndKeepsLimits(t *testing.T) {
	f := newFixture(t)
	lockEnd := epochToISO(testNow + 600)
	writeJSON(t, filepath.Join(f.xdgCache, "t3-quota-mcp", "snapshots_v1.json"), map[string]any{
		"snapshots": map[string]any{"codex": map[string]any{
			"provider": "codex", "status": "exhausted", "source": "vendor_cli",
			"_format": 2, "_fetched_epoch": testNow - 5,
			"observed_at":               epochToISO(testNow - 5),
			"usage_limit_lockout_until": lockEnd,
			"notes":                     []string{"codex account/rateLimits/read: /synthetic-old-path/secret"},
			"windows": []any{map[string]any{
				"id": "secondary", "label": "weekly", "remaining_percent": 5, "used_percent": 95,
				"resets_at": epochToISO(testNow + 86400), "window_duration_mins": 10080,
				"_observed_epoch": testNow - 5,
			}},
		}},
	})
	// Missing statev2.sqlite means lockoutsKnown=false, so the cached lockout must survive.
	r := collect(t, []string{"codex"}, testNow)
	out, _ := marshalOutput(r, true)
	if strings.Contains(string(out), "synthetic-old-path") || strings.Contains(string(out), "account/rateLimits/read:") {
		t.Fatalf("old format note leaked: %s", out)
	}
	s := snap(t, r, "codex")
	if len(s.Notes) != 0 {
		t.Errorf("expected old notes dropped, got %v", s.Notes)
	}
	if len(s.Windows) != 1 || s.Windows[0].RemainingPercent == nil || *s.Windows[0].RemainingPercent != 5 {
		t.Errorf("expected weekly 5%% limit kept, got %+v", s.Windows)
	}
	if s.LockoutUntil == nil || *s.LockoutUntil != lockEnd {
		t.Errorf("expected lockout %s kept, got %v", lockEnd, ptrStr(s.LockoutUntil))
	}
}

func TestReplacedReadingDoesNotComeBackAfterReset(t *testing.T) {
	f := newFixture(t)
	// Older T3 cache reading: weekly 5% left, no reset time (stale by testNow so live probe runs).
	oldObs := testNow - StaleThresholdSec - 10
	museCache(t, f, oldObs, map[string]any{"id": "weekly", "usedPercent": 95, "windowDurationMins": 10080})
	if g := museGate(t, oldObs); g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 5 {
		t.Fatalf("initial T3 weekly 5%% must block: %+v", g)
	}

	// Newer live reading replaces it: 20% used (80% left), resets in 2m.
	fakeCLI(t, f, "muse", "echo 'Weekly: 20% used, resets in 2m'\n")
	t1 := testNow
	r, err := collectQuotas([]string{"muse"}, true, &t1)
	if err != nil {
		t.Fatal(err)
	}
	if g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "muse"); !g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 80 {
		t.Fatalf("live weekly 80%% must allow: %+v", g)
	}

	// After reset passes and live source goes silent, the older T3 5% reading must never come back.
	fakeCLI(t, f, "muse", "echo 'No usage data (server_sent_no_usage)'\n")
	for _, after := range []float64{200, 400, 1000, 2000} {
		now := testNow + after
		r, err := collectQuotas([]string{"muse"}, true, &now)
		if err != nil {
			t.Fatal(err)
		}
		s := snap(t, r, "muse")
		g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "muse")
		if !g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 100 || s.Status != "ok" {
			t.Errorf("at +%vs: replaced T3 reading came back or blocked: status=%s target=%+v", after, s.Status, g)
		}
	}

	// A genuinely newer reading with a low limit must still take effect.
	fakeCLI(t, f, "muse", "echo 'Weekly: 96% used, resets in 5d'\n")
	t2 := testNow + 2400
	r, err = collectQuotas([]string{"muse"}, true, &t2)
	if err != nil {
		t.Fatal(err)
	}
	if g := target(t, buildDispatchReport(r, defaultSessionMin, defaultWeeklyMin, true), "muse"); g.CanStart || g.WeeklyPercent == nil || *g.WeeklyPercent != 4 {
		t.Errorf("newer real 4%% limit must block: %+v", g)
	}
}

func TestT3LockoutSurvivesSingleBrokenRow(t *testing.T) {
	causes := []struct {
		name    string
		payload string
		scanErr bool
	}{
		{"scan error", `{"lastErrorClass":"other"}`, true},
		{"broken JSON", `{not-json`, false},
		{"invalid lockout time", `{"lastErrorClass":"usage_limit","usageLimitResetAt":"not-a-timestamp"}`, false},
	}
	for _, tc := range causes {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			dbPath := filepath.Join(f.t3Home, "userdata", "statev2.sqlite")
			writeDB := func(rows ...string) {
				os.Remove(dbPath)
				db := execSQL(t, dbPath, `CREATE TABLE orchestration_v2_projection_threads (
					thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`)
				for i, p := range rows {
					if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_threads VALUES (?, 'muse', NULL, ?)`, itoa(i), p); err != nil {
						t.Fatal(err)
					}
				}
				db.Close()
			}
			end := testNow + 1000
			lockJSON, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(end)})
			normalJSON := `{"lastErrorClass":"other"}`

			writeDB(normalJSON, string(lockJSON))
			if g := museGate(t, testNow); g.CanStart {
				t.Fatal("initial lockout must block")
			}

			origScan := scanLockoutRow
			defer func() { scanLockoutRow = origScan }()
			if tc.scanErr {
				scanCalls := 0
				scanLockoutRow = func(rows *sql.Rows, dst ...any) error {
					scanCalls++
					if scanCalls == 1 {
						return errors.New("synthetic scan error")
					}
					return origScan(rows, dst...)
				}
			}

			writeDB(tc.payload, normalJSON)
			if g := museGate(t, testNow+100); g.CanStart {
				t.Errorf("%s: known lockout was dropped on incomplete read: %+v", tc.name, g)
			}
			// A permanently broken row must not extend the lockout past its known end time.
			if tc.scanErr {
				scanCalls := 0
				scanLockoutRow = func(rows *sql.Rows, dst ...any) error {
					scanCalls++
					if scanCalls == 1 {
						return errors.New("synthetic scan error")
					}
					return origScan(rows, dst...)
				}
			}
			if g := museGate(t, end+1); !g.CanStart {
				t.Errorf("%s: lockout lasted past its known end time: %+v", tc.name, g)
			}

			// A complete read with only a normal non-usage-limit thread clears an active lockout.
			scanLockoutRow = origScan
			lock2, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(end + 1000)})
			writeDB(normalJSON, string(lock2))
			if g := museGate(t, end+100); g.CanStart {
				t.Fatal("second lockout must block")
			}
			writeDB(normalJSON)
			if g := museGate(t, end+200); !g.CanStart {
				t.Errorf("complete read with normal thread must clear lockout: %+v", g)
			}
		})
	}
}

func TestT3LockoutNullAndTrailingJSON(t *testing.T) {
	writeDB := func(t *testing.T, dbPath string, rows ...any) {
		t.Helper()
		os.Remove(dbPath)
		db := execSQL(t, dbPath, `CREATE TABLE orchestration_v2_projection_threads (
			thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`)
		for i, p := range rows {
			if _, err := db.Exec(`INSERT INTO orchestration_v2_projection_threads VALUES (?, 'muse', NULL, ?)`, itoa(i), p); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
	}

	t.Run("SQL NULL payload keeps active lockout until end without hiding new lockouts", func(t *testing.T) {
		f := newFixture(t)
		dbPath := filepath.Join(f.t3Home, "userdata", "statev2.sqlite")
		end := testNow + 1000
		lockJSON, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(end)})
		writeDB(t, dbPath, string(lockJSON))
		if g := museGate(t, testNow); g.CanStart {
			t.Fatal("initial lockout must block")
		}
		writeDB(t, dbPath, nil, `{"lastErrorClass":"other"}`)
		if g := museGate(t, testNow+100); g.CanStart {
			t.Errorf("NULL payload must not clear active lockout early: %+v", g)
		}
		// A new lockout on another row is still read alongside the NULL row.
		end2 := testNow + 2000
		lock2, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(end2)})
		writeDB(t, dbPath, nil, string(lock2))
		if g := museGate(t, end+1); g.CanStart || g.EligibleAgainAt == nil || *g.EligibleAgainAt != epochToISO(end2) {
			t.Errorf("new lockout alongside NULL row must block until %s: %+v", epochToISO(end2), g)
		}
		// After all known lockouts expire, a persistent NULL row must not keep blocking.
		if g := museGate(t, end2+1); !g.CanStart {
			t.Errorf("expired lockout must not be held past end by NULL row: %+v", g)
		}
	})

	for _, tc := range []struct {
		name    string
		payload string
	}{
		{"trailing garbage", `{"lastErrorClass":"other"} garbage`},
		{"trailing object", `{"lastErrorClass":"other"} {}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			dbPath := filepath.Join(f.t3Home, "userdata", "statev2.sqlite")
			end := testNow + 1000
			lockJSON, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(end)})
			writeDB(t, dbPath, string(lockJSON))
			if g := museGate(t, testNow); g.CanStart {
				t.Fatal("initial lockout must block")
			}
			writeDB(t, dbPath, tc.payload)
			if g := museGate(t, testNow+100); g.CanStart {
				t.Errorf("%s: known lockout was dropped: %+v", tc.name, g)
			}
			if g := museGate(t, end+1); !g.CanStart {
				t.Errorf("%s: lockout lasted past its known end time: %+v", tc.name, g)
			}
		})
	}
}

func TestCacheFileErrorHandling(t *testing.T) {
	t.Run("unreadable existing cache returns error and is not overwritten", func(t *testing.T) {
		f := newFixture(t)
		cacheDir := filepath.Join(f.xdgCache, "t3-quota-mcp")
		cpath := filepath.Join(cacheDir, "snapshots_v1.json")
		sentinel := filepath.Join(cpath, "keep")
		if err := os.MkdirAll(cpath, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		now := testNow
		if _, err := collectQuotas([]string{"muse"}, false, &now); err == nil {
			t.Fatal("expected error for unreadable cache file")
		}
		if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
			t.Fatalf("unreadable cache entry was modified: err=%v data=%q", err, data)
		}
	})

	for _, tc := range []struct {
		name, content string
	}{
		{"broken JSON", "{broken"},
		{"null JSON", "null"},
	} {
		t.Run("corrupt cache moved to backup once/"+tc.name, func(t *testing.T) {
			f := newFixture(t)
			cacheDir := filepath.Join(f.xdgCache, "t3-quota-mcp")
			if err := os.MkdirAll(cacheDir, 0o755); err != nil {
				t.Fatal(err)
			}
			cpath := filepath.Join(cacheDir, "snapshots_v1.json")
			backup := cpath + ".corrupt"
			if err := os.WriteFile(backup, []byte("old-backup"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cpath, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			now := testNow
			if _, err := collectQuotas([]string{"muse"}, false, &now); err == nil {
				t.Fatalf("expected error on corrupt cache %q", tc.content)
			}
			if data, err := os.ReadFile(backup); err != nil || string(data) != tc.content {
				t.Fatalf("backup = %q err=%v, want %q", data, err, tc.content)
			}
			if _, err := os.Stat(cpath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("corrupt cache should have been moved aside, stat err=%v", err)
			}
			// Next call starts fresh and writes a valid cache file.
			if _, err := collectQuotas([]string{"muse"}, false, &now); err != nil {
				t.Fatalf("next call after backup should succeed: %v", err)
			}
			var state cacheState
			data, err := os.ReadFile(cpath)
			if err != nil || json.Unmarshal(data, &state) != nil {
				t.Fatalf("fresh cache invalid: err=%v data=%q", err, data)
			}
			tmps, _ := filepath.Glob(filepath.Join(cacheDir, ".snapshots-*.tmp"))
			if len(tmps) != 0 {
				t.Errorf("leftover temp files: %v", tmps)
			}
		})
	}
}

func TestCodexNonNumericUsedPercentAndLiveRefresh(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
	writeCodexRollout(t, dir, "badpct", testNow-50, []string{
		codexLimitLine(testNow-300, map[string]any{"secondary": map[string]any{"used_percent": 91}}, nil),
		codexLimitLine(testNow-100, map[string]any{"secondary": map[string]any{"used_percent": "N/A"}}, nil),
		codexLimitLine(testNow-80, map[string]any{"secondary": map[string]any{"used_percent": true}}, nil),
		codexLimitLine(testNow-60, map[string]any{"secondary": map[string]any{"used_percent": "NaN"}}, nil),
	})
	got := readCodexLocalLogs(f.home, testNow)
	if len(got.Windows) != 1 || got.Windows[0].UsedPercent == nil || *got.Windows[0].UsedPercent != 91 {
		t.Fatalf("bad used_percent stopped search before valid reading: %+v", got.Windows)
	}
	if !needsLiveProbe([]Window{{ID: "primary", ObservedEpoch: ptr(testNow)}}, ptr(testNow), testNow) {
		t.Error("window without usable percentage must trigger live refresh")
	}
	if needsLiveProbe([]Window{{ID: "primary", RemainingPercent: ptr(pyFloat(80)), ObservedEpoch: ptr(testNow)}}, ptr(testNow), testNow) {
		t.Error("fresh window with usable percentage must not trigger live refresh")
	}
}

func TestMCPParseErrorMirrorsFraming(t *testing.T) {
	in := "Content-Length: 5\r\n\r\n{oops" +
		"Content-Length: bad\r\n\r\n" +
		"{oops\n"
	var out bytes.Buffer
	if err := serveMCPStdio(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(bytes.NewReader(out.Bytes()))
	wantFramings := []string{framingHeader, framingHeader, framingLine}
	for i, want := range wantFramings {
		body, mode, err := readMCPMessage(r)
		if err != nil {
			t.Fatalf("resp %d read error: %v (raw=%q)", i, err, out.String())
		}
		if mode != want {
			t.Errorf("resp %d framing = %q, want %q (body=%s)", i, mode, want, body)
		}
		if !bytes.Contains(body, []byte(`-32700`)) {
			t.Errorf("resp %d missing -32700: %s", i, body)
		}
	}
}
