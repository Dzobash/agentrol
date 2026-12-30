package main

// Sources, cache, recommendation and MCP transport.

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testBinary is built once in TestMain with the real environment (tests
// override HOME, which would otherwise relocate GOPATH/GOCACHE).
var testBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "t3qm-bin-")
	if err != nil {
		panic(err)
	}
	// The tests use the fixed policy in testdata, in this process and in the program they run.
	// So they also pass for somebody who lists other plans in routes.json.
	fixed, _ := filepath.Abs("testdata/routes.json")
	real, _ := filepath.Abs("routes.json")
	policy = readPolicy(fixed)
	overlay := filepath.Join(dir, "overlay.json")
	replace, _ := json.Marshal(map[string]any{"Replace": map[string]string{real: fixed}})
	if err := os.WriteFile(overlay, replace, 0o600); err != nil {
		panic(err)
	}
	testBinary = filepath.Join(dir, "t3-quota-mcp")
	if out, err := exec.Command("go", "build", "-overlay", overlay, "-o", testBinary, ".").CombinedOutput(); err != nil {
		os.Stderr.Write(out)
		testBinary = ""
	}
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	os.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func readPolicy(path string) (p routingPolicy) {
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &p)
	}
	if err != nil {
		panic(err)
	}
	return p
}

const testNow = 1_800_000_000.0

type fixture struct {
	root, home, t3Home, xdgCache, xdgData string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		root:     root,
		home:     filepath.Join(root, "home"),
		xdgCache: filepath.Join(root, "cache"),
	}
	f.t3Home = filepath.Join(f.home, ".t3")
	f.xdgData = filepath.Join(f.home, ".local", "share")
	for _, d := range []string{
		filepath.Join(f.t3Home, "caches"),
		filepath.Join(f.t3Home, "userdata"),
		f.xdgCache,
		filepath.Join(f.xdgData, "opencode"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("T3_HOME", f.t3Home)
	t.Setenv("XDG_CACHE_HOME", f.xdgCache)
	t.Setenv("XDG_DATA_HOME", f.xdgData)
	t.Setenv("VIBE_HOME", filepath.Join(f.home, ".vibe"))
	t.Setenv("OPENCODE_DATA", "")
	t.Setenv("T3CODE_THREAD_ID", "")
	return f
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// touchAt sets a fixture's mtime relative to testNow (the readers filter on
// mtime, and testNow is a fixed instant that may lie in the future).
func touchAt(t *testing.T, path string, epoch float64) {
	t.Helper()
	tm := time.Unix(int64(epoch), 0)
	if err := os.Chtimes(path, tm, tm); err != nil {
		t.Fatal(err)
	}
}

func collect(t *testing.T, providers []string, now float64) *Report {
	t.Helper()
	r, err := collectQuotas(providers, false, &now)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func snap(t *testing.T, r *Report, p string) Snapshot {
	t.Helper()
	s, ok := r.Providers.vals[p]
	if !ok {
		t.Fatalf("provider %q missing from report", p)
	}
	return s
}

func eqInt(t *testing.T, name string, got *int64, want int64) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %v, want %d", name, ptrStr(got), want)
	}
}

func ptrStr[T any](p *T) any {
	if p == nil {
		return "nil"
	}
	return *p
}

func TestT3CacheParsingAndAuthRedaction(t *testing.T) {
	f := newFixture(t)
	writeJSON(t, filepath.Join(f.t3Home, "caches", "claudeAgent.json"), map[string]any{
		"instanceId": "claudeAgent",
		"driver":     "claudeAgent",
		"enabled":    true,
		"installed":  true,
		"auth": map[string]any{
			"status":      "authenticated",
			"email":       "private-user@example.com",
			"workspaceId": "ws-secret-12345",
		},
		"usageLimits": map[string]any{
			"checkedAt": epochToISO(testNow - 120),
			"windows": []any{
				map[string]any{"id": "five_hour", "kind": "primary", "label": "5-hour rolling",
					"windowDurationMins": 300, "usedPercent": 38, "resetsAt": epochToISO(testNow + 3600)},
				map[string]any{"id": "seven_day", "kind": "secondary", "label": "Weekly",
					"windowDurationMins": 10080, "usedPercent": 15, "resetsAt": testNow + 86400},
			},
		},
	})
	writeJSON(t, filepath.Join(f.t3Home, "caches", "opencode.json"), map[string]any{
		"instanceId": "opencode",
		"driver":     "opencode",
		"usageLimits": map[string]any{
			"checkedAt":   epochToISO(testNow - 120),
			"windows":     []any{},
			"unavailable": map[string]any{"reason": "BYOK provider does not expose subscription windows"},
		},
	})

	r := collect(t, []string{"claude", "opencode"}, testNow)
	out, _ := marshalOutput(r, true)
	for _, secret := range []string{"private-user@example.com", "ws-secret-12345"} {
		if bytes.Contains(out, []byte(secret)) {
			t.Errorf("output leaks %q", secret)
		}
	}
	// Cache file must not contain secrets either.
	cacheData, _ := os.ReadFile(filepath.Join(f.xdgCache, "t3-quota-mcp", "snapshots_v1.json"))
	if bytes.Contains(cacheData, []byte("private-user")) {
		t.Error("cache file leaks auth data")
	}

	c := snap(t, r, "claude")
	if c.Status != "ok" || !c.AuthoritativeQuota || c.Source != "t3_cache" || c.Stale {
		t.Errorf("claude status/auth/source/stale = %s/%v/%s/%v", c.Status, c.AuthoritativeQuota, c.Source, c.Stale)
	}
	eqInt(t, "staleness_seconds", c.StalenessSeconds, 120)
	if got := *c.Windows[0].RemainingPercent; got != 62.0 {
		t.Errorf("remaining_percent = %v, want 62", got)
	}
	eqInt(t, "windows[0].resets_in_seconds", c.Windows[0].ResetsInSeconds, 3600)
	if c.Windows[1].ResetsAt == nil || !strings.HasSuffix(*c.Windows[1].ResetsAt, "Z") {
		t.Errorf("numeric resetsAt not normalized to ISO Z: %v", ptrStr(c.Windows[1].ResetsAt))
	}
	eqInt(t, "windows[1].resets_in_seconds", c.Windows[1].ResetsInSeconds, 86400)

	oc := snap(t, r, "opencode")
	if oc.AuthoritativeQuota {
		t.Error("opencode should not be authoritative")
	}
	found := false
	for _, n := range oc.Notes {
		found = found || strings.Contains(n, "BYOK")
	}
	if !found {
		t.Errorf("opencode notes missing BYOK reason: %v", oc.Notes)
	}
}

func TestAcpAuthFilesAreNeverRead(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.t3Home, "caches", "acp-auth-deadbeef.json")
	writeJSON(t, path, map[string]any{"instanceId": "acpRegistry_mistral_vibe", "installed": true, "token": "sekrit"})
	// Make it unreadable: if we tried to open it, the read would fail anyway,
	// but more importantly it must not influence the result.
	r := collect(t, []string{"mistral-vibe"}, testNow)
	out, _ := marshalOutput(r, true)
	if bytes.Contains(out, []byte("sekrit")) {
		t.Fatal("acp-auth content leaked")
	}
	if got := readT3ProviderCaches(f.t3Home, testNow); len(got) != 0 {
		t.Fatalf("acp-auth file was parsed: %+v", got)
	}
}

func TestStalenessPreservedAcrossLocalCacheHit(t *testing.T) {
	f := newFixture(t)
	obs := testNow - 1953
	writeJSON(t, filepath.Join(f.t3Home, "caches", "codex.json"), map[string]any{
		"instanceId": "codex",
		"usageLimits": map[string]any{
			"checkedAt": epochToISO(obs),
			"windows": []any{map[string]any{
				"id": "primary", "usedPercent": 99, "windowDurationMins": 300, "resetsAt": int64(testNow + 1800),
			}},
		},
	})

	first := collect(t, []string{"codex", "mistral-vibe"}, testNow)
	eqInt(t, "first codex staleness", snap(t, first, "codex").StalenessSeconds, 1953)
	if !snap(t, first, "codex").Stale {
		t.Error("codex should be stale")
	}
	if snap(t, first, "mistral-vibe").StalenessSeconds != nil {
		t.Error("mistral-vibe staleness should be nil")
	}

	second := collect(t, []string{"codex", "mistral-vibe"}, testNow+25)
	eqInt(t, "second codex staleness", snap(t, second, "codex").StalenessSeconds, 1978)
	eqInt(t, "second resets_in", snap(t, second, "codex").Windows[0].ResetsInSeconds, 1775)
	if snap(t, second, "mistral-vibe").StalenessSeconds != nil {
		t.Error("mistral-vibe staleness should stay nil")
	}
	if got := snap(t, second, "codex").Status; got != "warning" {
		t.Errorf("codex status = %s, want warning", got)
	}
}

func execSQL(t *testing.T, path string, stmts ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return db
}

func TestStatev2SQLiteJoinAndHarness5hTokens(t *testing.T) {
	f := newFixture(t)
	db := execSQL(t, filepath.Join(f.t3Home, "userdata", "statev2.sqlite"),
		`CREATE TABLE orchestration_v2_projection_provider_threads (
			provider_thread_id TEXT PRIMARY KEY, thread_id TEXT, provider TEXT, driver TEXT, provider_instance_id TEXT)`,
		`CREATE TABLE orchestration_v2_projection_provider_turns (
			provider_turn_id TEXT PRIMARY KEY, thread_id TEXT, provider_thread_id TEXT,
			started_at TEXT, completed_at TEXT, payload_json TEXT)`,
		`CREATE TABLE orchestration_v2_projection_threads (
			thread_id TEXT PRIMARY KEY, default_provider TEXT, provider_instance_id TEXT, payload_json TEXT)`,
	)
	mustExec := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO orchestration_v2_projection_provider_threads VALUES (?, ?, ?, ?, ?)`,
		"pth-1", "th-1", "antigravity", "antigravity", "antigravity")
	payload, _ := json.Marshal(map[string]any{
		"nativeTurnRef": map[string]any{"driver": "antigravity"},
		"turnTokenUsage": map[string]any{"inputTokens": 12000, "cachedInputTokens": 8000,
			"cacheCreationTokens": 500, "outputTokens": 1500, "reasoningTokens": 400},
	})
	mustExec(`INSERT INTO orchestration_v2_projection_provider_turns VALUES (?, ?, ?, ?, ?, ?)`,
		"turn-1", "th-1", "pth-1", epochToISO(testNow-600), epochToISO(testNow-590), string(payload))
	// Active usage-limit lockout on a claude thread.
	lock, _ := json.Marshal(map[string]any{"lastErrorClass": "usage_limit", "usageLimitResetAt": epochToISO(testNow + 600)})
	mustExec(`INSERT INTO orchestration_v2_projection_threads VALUES (?, ?, ?, ?)`, "th-2", "claudeAgent", nil, string(lock))
	db.Close()

	// Claude streaming JSONL dedup by message.id.
	ts := epochToISO(testNow - 300)
	line := func(out int) string {
		b, _ := json.Marshal(map[string]any{"timestamp": ts, "message": map[string]any{"id": "msg_01",
			"usage": map[string]any{"input_tokens": 1000, "cache_read_input_tokens": 5000,
				"cache_creation_input_tokens": 200, "output_tokens": out}}})
		return string(b)
	}
	claudeFile := filepath.Join(f.home, ".claude", "projects", "demo", "sess.jsonl")
	os.MkdirAll(filepath.Dir(claudeFile), 0o755)
	os.WriteFile(claudeFile, []byte(line(10)+"\n"+line(250)+"\n"), 0o644)
	touchAt(t, claudeFile, testNow-60)

	// OpenCode session_v2.
	oc := execSQL(t, filepath.Join(f.xdgData, "opencode", "opencode.db"),
		`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, tokens_input INTEGER, tokens_output INTEGER,
			tokens_reasoning INTEGER, tokens_cache_read INTEGER, tokens_cache_write INTEGER, time_updated INTEGER)`)
	if _, err := oc.Exec(`INSERT INTO session_v2 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"s1", 4000, 900, 300, 2500, 100, int64((testNow-100)*1000)); err != nil {
		t.Fatal(err)
	}
	oc.Close()

	r := collect(t, []string{"antigravity", "claude", "opencode"}, testNow)
	ag := snap(t, r, "antigravity")
	if ag.LocalUsage5h.InputTokens != 12000 || ag.LocalUsageSource != "t3_sqlite" {
		t.Errorf("antigravity tokens/source = %d/%s", ag.LocalUsage5h.InputTokens, ag.LocalUsageSource)
	}
	cl := snap(t, r, "claude")
	if cl.LocalUsage5h.Turns != 1 || cl.LocalUsage5h.OutputTokens != 250 || cl.LocalUsageSource != "harness_logs" {
		t.Errorf("claude usage = %+v source=%s", cl.LocalUsage5h, cl.LocalUsageSource)
	}
	if cl.Status != "exhausted" {
		t.Errorf("claude with active usage_limit lockout: status = %s, want exhausted", cl.Status)
	}
	o := snap(t, r, "opencode")
	if o.LocalUsage5h.InputTokens != 4000 || o.LocalUsage5h.ReasoningTokens != 300 {
		t.Errorf("opencode usage = %+v", o.LocalUsage5h)
	}
}

func TestCodexRolloutLogs(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".codex", "sessions", "2027", "01", "15")
	os.MkdirAll(dir, 0o755)
	evt := func(ts float64, in, out int, rl bool) string {
		p := map[string]any{"type": "token_count",
			"info": map[string]any{"total_token_usage": map[string]any{"input_tokens": in, "output_tokens": out}}}
		if rl {
			p["rate_limits"] = map[string]any{
				"primary":   map[string]any{"used_percent": 40.0, "resets_at": testNow + 1000},
				"secondary": map[string]any{"used_percent": 90.0, "resets_at": testNow + 90000},
			}
		}
		b, _ := json.Marshal(map[string]any{"timestamp": epochToISO(ts), "payload": p})
		return string(b)
	}
	content := strings.Join([]string{
		evt(testNow-200, 100, 10, false),
		evt(testNow-150, 100, 10, false), // duplicate totals -> skipped
		evt(testNow-100, 300, 50, true),
		"not json",
	}, "\n")
	path := filepath.Join(dir, "rollout-abc.jsonl")
	os.WriteFile(path, []byte(content), 0o644)
	touchAt(t, path, testNow-60)

	got := readCodexLocalLogs(f.home, testNow)
	if got.Tokens5h.InputTokens != 300 || got.Tokens5h.OutputTokens != 50 || got.Tokens5h.Turns != 2 {
		t.Errorf("codex tokens = %+v", got.Tokens5h)
	}
	if len(got.Windows) != 2 || *got.Windows[0].RemainingPercent != 60 || *got.Windows[1].RemainingPercent != 10 {
		t.Fatalf("codex windows = %+v", got.Windows)
	}
	if got.LimitsEpoch == nil || *got.LimitsEpoch != testNow-100 {
		t.Errorf("limits epoch = %v", ptrStr(got.LimitsEpoch))
	}
}

func TestVibeMetaLogs(t *testing.T) {
	f := newFixture(t)
	meta := filepath.Join(f.home, ".vibe", "logs", "a", "b", "meta.json")
	writeJSON(t, meta, map[string]any{
		"start_time":  epochToISO(testNow - 60),
		"token_usage": map[string]any{"prompt_tokens": 70, "completion_tokens": 30},
	})
	touchAt(t, meta, testNow-60)
	got := readVibeLocalLogs5h(f.home, testNow)
	if got.InputTokens != 70 || got.OutputTokens != 30 || got.Turns != 1 {
		t.Errorf("vibe = %+v", got)
	}
}

func TestRecommendationOrdering(t *testing.T) {
	mk := func(rem pyFloat, status string) Snapshot {
		return Snapshot{Status: status, Windows: []Window{{ID: "w", Label: "L", RemainingPercent: &rem}}}
	}
	pm := newProviderMap()
	pm.Set("cursor", mk(50, "ok"))
	pm.Set("claude", mk(80, "ok"))
	pm.Set("codex", mk(5, "warning"))
	pm.Set("grok", Snapshot{})
	rec := buildRoutingRecommendation(&Report{Providers: pm}, 15)
	if len(rec.RecommendedOrder) != 2 || rec.RecommendedOrder[0].Provider != "claude" || rec.RecommendedOrder[1].Provider != "cursor" {
		t.Errorf("recommended = %+v", rec.RecommendedOrder)
	}
	if len(rec.LowOrExhausted) != 1 || rec.LowOrExhausted[0].Provider != "codex" {
		t.Errorf("low = %+v", rec.LowOrExhausted)
	}
	if len(rec.UnknownQuota) != 1 || rec.UnknownQuota[0].Provider != "grok" {
		t.Errorf("unknown = %+v", rec.UnknownQuota)
	}
}

func TestProviderOrderPreservedInJSON(t *testing.T) {
	newFixture(t)
	r := collect(t, []string{"cursor", "antigravity", "cursor"}, testNow)
	out, _ := marshalOutput(r, true)
	ci := bytes.Index(out, []byte(`"cursor":`))
	ai := bytes.Index(out, []byte(`"antigravity":`))
	if ci < 0 || ai < 0 || ci > ai {
		t.Errorf("provider order not preserved: %s", out)
	}
	if len(r.Providers.keys) != 2 {
		t.Errorf("duplicates not removed: %v", r.Providers.keys)
	}
}

func TestParseTimestamp(t *testing.T) {
	cases := []struct {
		in   any
		want float64
		ok   bool
	}{
		{"2027-01-15T08:00:00Z", 1800000000 - 0, false}, // placeholder replaced below
		{json.Number("1800000000000"), 1800000000, true},
		{json.Number("1800000000"), 1800000000, true},
		{"1800000000", 1800000000, true},
		{json.Number("0"), 0, false},
		{true, 0, false},
		{"", 0, false},
		{"garbage", 0, false},
		{"2027-01-15", 0, true},
		{"2027-01-15T08:00:00.123456+02:00", 0, true},
	}
	cases[0].want, cases[0].ok = 1800000000, true
	cases[0].in = epochToISO(1800000000)
	for _, c := range cases {
		got, ok := parseTimestamp(c.in)
		if ok != c.ok || (c.want != 0 && got != c.want) {
			t.Errorf("parseTimestamp(%#v) = %v,%v want %v,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestMCPLineFramingInProcess(t *testing.T) {
	newFixture(t)
	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"recommend_available_providers","arguments":{"providers":["claude"],"allow_live_cli_probe":false}}}`,
		`{oops`,
		`{"jsonrpc":"2.0","id":4,"method":"nope"}`,
	}
	var out bytes.Buffer
	if err := serveMCPStdio(strings.NewReader(strings.Join(reqs, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("got %d responses: %s", len(lines), out.String())
	}
	var resp []map[string]any
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad response %q: %v", l, err)
		}
		resp = append(resp, m)
	}
	if v := resp[0]["result"].(map[string]any)["protocolVersion"]; v != "2025-03-26" {
		t.Errorf("protocolVersion = %v", v)
	}
	tools := resp[1]["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	if !names["get_provider_quotas"] || !names["recommend_available_providers"] {
		t.Errorf("tools = %v", names)
	}
	if resp[2]["result"].(map[string]any)["isError"] != false {
		t.Errorf("tools/call isError: %v", resp[2])
	}
	if code := resp[3]["error"].(map[string]any)["code"]; code != float64(-32700) {
		t.Errorf("parse error code = %v", code)
	}
	if code := resp[4]["error"].(map[string]any)["code"]; code != float64(-32601) {
		t.Errorf("unknown method code = %v", code)
	}
}

func TestMCPContentLengthFraming(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":99,"method":"ping"}`
	framed := "Content-Length: " + itoa(len(body)) + "\r\n\r\n" + body
	r := bufio.NewReader(strings.NewReader(framed))
	msg, mode, err := readMCPMessage(r)
	if err != nil || mode != framingHeader {
		t.Fatalf("mode=%s err=%v", mode, err)
	}
	var out bytes.Buffer
	if err := writeMCPMessage(&out, handleMCPRequest(msg), mode); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "Content-Length: ") || !strings.Contains(out.String(), `"id":99`) {
		t.Errorf("response = %q", out.String())
	}
}

// TestMCPSubprocess runs the real binary end-to-end over stdio.
func TestMCPSubprocess(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping subprocess end-to-end test in -short mode")
	}
	if testBinary == "" {
		t.Fatal("test binary failed to build (see TestMain output)")
	}
	newFixture(t)
	cmd := exec.Command(testBinary, "--mcp")
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_provider_quotas","arguments":{"allow_live_cli_probe":false}}}` + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var resp map[string]any
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	text := resp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var report map[string]any
	if err := json.Unmarshal([]byte(text), &report); err != nil {
		t.Fatal(err)
	}
	if report["schema_version"] != SchemaVersion || len(report["providers"].(map[string]any)) != len(SupportedProviders) {
		t.Errorf("report = %v", report)
	}
}

func TestRound1MatchesPython(t *testing.T) {
	// Expected values from CPython's round(x, 1).
	cases := map[float64]float64{
		0.15: 0.1, 0.35: 0.3, 0.45: 0.5, 62.45: 62.5, 87.45: 87.5,
		62.0: 62.0, 99.99: 100.0, 2.25: 2.2, 12.55: 12.6,
	}
	for in, want := range cases {
		if got := round1(in); got != want {
			t.Errorf("round1(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestNormalizeWindowRefusesWhatIsNoPercentage(t *testing.T) {
	for _, bad := range []any{true, false, "NaN", "Inf", math.NaN(), math.Inf(-1), "x", nil} {
		for _, w := range []Window{normalizeWindow("x", "x", bad, nil, nil, nil, testNow), normalizeWindow("x", "x", nil, bad, nil, nil, testNow)} {
			if w.UsedPercent != nil || w.RemainingPercent != nil {
				t.Errorf("%v became used=%v left=%v", bad, ptrStr(w.UsedPercent), ptrStr(w.RemainingPercent))
			}
		}
		// The other number still counts.
		if w := normalizeWindow("x", "x", json.Number("30"), bad, nil, nil, testNow); w.RemainingPercent == nil || *w.RemainingPercent != 70 {
			t.Errorf("%v hid the used percent: %v", bad, ptrStr(w.RemainingPercent))
		}
	}
}

func TestLockPathMatchesPython(t *testing.T) {
	f := newFixture(t)
	collect(t, []string{"grok"}, testNow)
	if _, err := os.Stat(filepath.Join(f.xdgCache, "t3-quota-mcp", "snapshots_v1.lock")); err != nil {
		t.Errorf("expected Python-compatible lock file snapshots_v1.lock: %v", err)
	}
}

func TestMCPKeyOrderMatchesPython(t *testing.T) {
	var out bytes.Buffer
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	if err := serveMCPStdio(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if !strings.HasPrefix(lines[0], `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities"`) {
		t.Errorf("initialize order: %s", lines[0])
	}
	if !strings.HasPrefix(lines[1], `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"get_provider_quotas","description"`) {
		t.Errorf("tools/list order: %.120s", lines[1])
	}
	if !strings.Contains(lines[1], `"default":15.0`) {
		t.Error("min_remaining_percent default should render as 15.0")
	}
}

// The specification asks for the same version if the server knows it, and else for the server's latest.
func TestMCPProtocolVersion(t *testing.T) {
	for asked, want := range map[string]string{"2024-11-05": "2024-11-05", "2025-06-18": "2025-06-18", "2099-01-01": "2025-11-25", "": "2025-11-25"} {
		body, _ := json.Marshal(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": asked}})
		answer, _ := json.Marshal(handleMCPRequest(body))
		if !bytes.Contains(answer, []byte(`"protocolVersion":"`+want+`"`)) {
			t.Errorf("asked for %q, want %s: %.120s", asked, want, answer)
		}
	}
}

func TestMCPFramingEdgeCases(t *testing.T) {
	ping := `{"jsonrpc":"2.0","id":7,"method":"ping"}`
	cases := []struct {
		name, in string
		want     []string // substrings expected, in order; nil = no output
	}{
		{"oversized length drained, stream continues",
			"Content-Length: 20000000\r\n\r\n" + strings.Repeat("x", 20000000) + ping + "\n",
			[]string{`-32700`, `"id":7`}},
		{"truncated body reported", "Content-Length: 500\r\n\r\n" + ping, []string{`truncated body`}},
		{"zero length ends input like Python", "Content-Length: 0\r\n\r\n" + ping + "\n", nil},
		{"no trailing newline still processed", ping, []string{`"id":7`}},
		{"non-object JSON gets -32600, server continues", "[1,2]\n" + ping + "\n", []string{`-32600`, `"id":7`}},
		{"id null is a notification", `{"jsonrpc":"2.0","id":null,"method":"ping"}` + "\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := serveMCPStdio(strings.NewReader(c.in), &out); err != nil {
				t.Fatal(err)
			}
			got := out.String()
			if c.want == nil && got != "" {
				t.Fatalf("expected no output, got %q", got)
			}
			pos := 0
			for _, w := range c.want {
				i := strings.Index(got[pos:], w)
				if i < 0 {
					t.Fatalf("missing %q (in order) in %.300q", w, got)
				}
				pos += i + len(w)
			}
		})
	}
}
