package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (no CGO)
)

// normalizeWindow builds a Window from loosely-typed percent/reset values.
func normalizeWindow(id, label string, usedPercent, remainingPercent, resetsAt any, durationMins *int64, now float64) Window {
	w := Window{ID: id, Label: label, WindowDurationMins: durationMins}
	used, usedOK := toFloat(usedPercent)
	rem, remOK := toFloat(remainingPercent)
	if usedPercent == nil {
		usedOK = false
	}
	if remainingPercent == nil {
		remOK = false
	}
	switch {
	case remOK:
		r := pyFloat(round1(clamp(rem, 0, 100)))
		w.RemainingPercent = &r
		var u pyFloat
		if usedOK {
			u = pyFloat(round1(clamp(used, 0, 100)))
		} else {
			u = pyFloat(round1(max(0, 100-float64(r))))
		}
		w.UsedPercent = &u
	case usedOK:
		u := pyFloat(round1(clamp(used, 0, 100)))
		r := pyFloat(round1(max(0, 100-float64(u))))
		w.UsedPercent = &u
		w.RemainingPercent = &r
	}
	iso, epoch := normalizeTimestamp(resetsAt)
	w.ResetsAt = iso
	if epoch != nil {
		s := int64(max(0, *epoch-now))
		w.ResetsInSeconds = &s
	}
	return w
}

// openSQLiteRO opens a SQLite database strictly read-only
// (mode=ro + PRAGMA query_only on every pooled connection).
func openSQLiteRO(dbFile string) (*sql.DB, error) {
	st, err := os.Stat(dbFile)
	if err != nil || !st.Mode().IsRegular() {
		return nil, nil
	}
	abs, err := filepath.Abs(dbFile)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "busy_timeout(1000)")
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func sqliteTables(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			out[name] = true
		}
	}
	return out, rows.Err()
}

func sqliteColumns(db *sql.DB, table string) (map[string]bool, error) {
	// table names come from a fixed allow-list in this file, never user input
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	out := map[string]bool{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		for i, c := range cols {
			if c == "name" {
				out[strOrEmpty(vals[i])] = true
			}
		}
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Layer 1A: T3 Code provider caches (~/.t3/caches/*.json)
// ---------------------------------------------------------------------------

type t3CacheEntry struct {
	Installed         bool
	Enabled           bool
	Windows           []Window
	ObservedEpoch     *float64
	UnavailableReason string
	ResetCredits      *ResetCredits
}

// t3CacheFile lists only the fields we use. The `auth` block (email,
// workspaceId, tokens) is deliberately absent so it is never materialized.
type t3CacheFile struct {
	InstanceID  any             `json:"instanceId"`
	Driver      any             `json:"driver"`
	Installed   any             `json:"installed"`
	Enabled     any             `json:"enabled"`
	CheckedAt   any             `json:"checkedAt"`
	UsageLimits json.RawMessage `json:"usageLimits"`
}

func boolDefault(v any, def bool) bool {
	if v == nil {
		return def
	}
	return truthy(v)
}

type t3Meta struct {
	epoch       float64
	installed   bool
	enabled     bool
	unavail     string
	resetCredit *ResetCredits
}

// t3MetaBeats reports whether cand should replace cur as a provider's T3 cache
// metadata. Newer epoch wins; on equal epoch, ties break on data values rather
// than file order (non-empty unavailable reason, smaller reset-credit count,
// later expiry, then installed/enabled).
func t3MetaBeats(cand, cur t3Meta) bool {
	if cand.epoch != cur.epoch {
		return cand.epoch > cur.epoch
	}
	if (cand.unavail != "") != (cur.unavail != "") {
		return cand.unavail != ""
	}
	if cand.unavail != cur.unavail {
		return cand.unavail < cur.unavail
	}
	if (cand.resetCredit != nil) != (cur.resetCredit != nil) {
		return cand.resetCredit != nil
	}
	if cand.resetCredit != nil && cur.resetCredit != nil {
		if cand.resetCredit.AvailableCount != cur.resetCredit.AvailableCount {
			return cand.resetCredit.AvailableCount < cur.resetCredit.AvailableCount
		}
		ca, caOK := parseTimestamp(derefStr(cand.resetCredit.NextExpiresAt))
		ua, uaOK := parseTimestamp(derefStr(cur.resetCredit.NextExpiresAt))
		if caOK != uaOK {
			return caOK
		}
		if caOK && ca != ua {
			return ca > ua
		}
	}
	if cand.installed != cur.installed {
		return cand.installed
	}
	return cand.enabled && !cur.enabled
}

func readT3ProviderCaches(t3Home string, now float64) map[string]t3CacheEntry {
	type t3Accum struct {
		entry   t3CacheEntry
		obs     []observation
		hasMeta bool
		meta    t3Meta
	}
	accum := map[string]*t3Accum{}
	var providerOrder []string
	get := func(provider string) *t3Accum {
		a, ok := accum[provider]
		if !ok {
			a = &t3Accum{}
			accum[provider] = a
			providerOrder = append(providerOrder, provider)
		}
		return a
	}

	paths, _ := filepath.Glob(filepath.Join(t3Home, "caches", "*.json"))
	sort.Strings(paths)

	for _, path := range paths {
		name := filepath.Base(path)
		// Privacy invariant: never open credential caches. acp-auth-*.json
		// files hold auth state; acp-model-options-* have no usage data.
		if strings.HasPrefix(name, "acp-model-options") || strings.HasPrefix(name, "acp-auth") {
			continue
		}
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		mtime := float64(st.ModTime().UnixNano()) / 1e9
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var raw t3CacheFile
		if err := decodeLoose(data, &raw); err != nil {
			continue
		}
		provider := normalizeProviderName(strOrEmpty(raw.InstanceID))
		if provider == "" {
			provider = normalizeProviderName(strOrEmpty(raw.Driver))
		}
		if provider == "" {
			provider = normalizeProviderName(name)
		}
		if provider == "" {
			continue
		}

		var ulAny any
		if len(raw.UsageLimits) > 0 {
			_ = decodeLoose(raw.UsageLimits, &ulAny)
		}
		ul, ok := asMap(ulAny)
		if !ok {
			if _, exists := accum[provider]; !exists {
				a := get(provider)
				a.entry = t3CacheEntry{
					Installed: boolDefault(raw.Installed, false),
					Enabled:   boolDefault(raw.Enabled, false),
					Windows:   []Window{},
				}
			}
			continue
		}

		_, checked := normalizeTimestamp(orTruthy(ul["checkedAt"], raw.CheckedAt))
		obs := mtime
		if checked != nil {
			obs = *checked
		}

		windows := []Window{}
		for idx, item := range asList(firstTruthy(ul, "windows")) {
			win, ok := asMap(item)
			if !ok {
				continue
			}
			id := fmt.Sprintf("window-%d", idx)
			if v := firstTruthy(win, "id", "kind"); v != nil {
				id = toStr(v)
			}
			durRaw := win["windowDurationMins"]
			defaultLabel := id
			if n, ok := durRaw.(json.Number); ok {
				if d, _ := n.Float64(); d == 300 {
					defaultLabel = "5h rolling"
				} else if d == 10080 {
					defaultLabel = "weekly"
				}
			}
			label := defaultLabel
			if v := firstTruthy(win, "label"); v != nil {
				label = toStr(v)
			}
			var dur *int64
			if d, ok := isJSONInt(durRaw); ok {
				dur = &d
			}
			windows = append(windows, normalizeWindow(id, label,
				win["usedPercent"], win["remainingPercent"], win["resetsAt"], dur, now))
		}

		unavailReason := ""
		if u, ok := asMap(ul["unavailable"]); ok && truthy(u["reason"]) {
			unavailReason = toStr(u["reason"])
		}

		var resetCredits *ResetCredits
		if rc, ok := asMap(ul["resetCredits"]); ok && rc["availableCount"] != nil {
			exp, _ := normalizeTimestamp(rc["nextExpiresAt"])
			resetCredits = &ResetCredits{AvailableCount: toInt(rc["availableCount"]), NextExpiresAt: exp}
		}

		a := get(provider)
		if len(windows) > 0 {
			ep := obs
			a.obs = append(a.obs, observed(windows, &ep, "t3_cache"))
		}
		// The newest file with usageLimits decides metadata; equal times break deterministically.
		cand := t3Meta{
			epoch:       obs,
			installed:   boolDefault(raw.Installed, true),
			enabled:     boolDefault(raw.Enabled, true),
			unavail:     unavailReason,
			resetCredit: resetCredits,
		}
		if !a.hasMeta || t3MetaBeats(cand, a.meta) {
			a.hasMeta = true
			a.meta = cand
			a.entry.Installed = cand.installed
			a.entry.Enabled = cand.enabled
			a.entry.UnavailableReason = cand.unavail
			a.entry.ResetCredits = cand.resetCredit
		}
	}

	results := map[string]t3CacheEntry{}
	for _, provider := range providerOrder {
		a := accum[provider]
		if !a.hasMeta && len(a.obs) == 0 {
			results[provider] = a.entry
			continue
		}
		windows, winObs, _ := newestPerWindow(a.obs...)
		a.entry.Windows = windows
		if len(windows) > 0 {
			a.entry.ObservedEpoch = winObs
		} else if a.entry.UnavailableReason != "" && a.hasMeta {
			ep := a.meta.epoch
			a.entry.ObservedEpoch = &ep
		} else {
			a.entry.ObservedEpoch = nil
		}
		results[provider] = a.entry
	}
	return results
}

// ---------------------------------------------------------------------------
// Layer 1B: T3 Code statev2.sqlite 5h turn token usage & active lockouts
// ---------------------------------------------------------------------------

type t3SQLiteEntry struct {
	Tokens      TokenCounters
	LatestEpoch *float64
	ResetAt     *string
}

type t3SQLiteEntries map[string]*t3SQLiteEntry

func (r t3SQLiteEntries) entry(p string) *t3SQLiteEntry {
	e, ok := r[p]
	if !ok {
		e = &t3SQLiteEntry{}
		r[p] = e
	}
	return e
}

// laterTime returns the later of two timestamps. Nil or invalid ones lose.
func laterTime(a, b *string) *string {
	ta, okA := parseTimestamp(derefStr(a))
	tb, okB := parseTimestamp(derefStr(b))
	if !okB || (okA && ta >= tb) {
		return a
	}
	return b
}

// readT3SQLiteUsage5h also reports whether all lockouts could be read.
func readT3SQLiteUsage5h(t3Home string, now float64, countTokens bool) (t3SQLiteEntries, bool) {
	results := t3SQLiteEntries{}
	db, err := openSQLiteRO(filepath.Join(t3Home, "userdata", "statev2.sqlite"))
	if err != nil || db == nil {
		return results, false
	}
	defer db.Close()

	tables, err := sqliteTables(db)
	if err != nil {
		return results, false
	}
	if countTokens {
		readT3Turns(db, tables, results, now)
	}
	return results, readT3Lockouts(db, tables, results, now)
}

// firstProvider returns the first value that maps to a known canonical provider.
func firstProvider(vals ...any) string {
	for _, v := range vals {
		if p := normalizeProviderName(strOrEmpty(v)); p != "" {
			return p
		}
	}
	return ""
}

func readT3Turns(db *sql.DB, tables map[string]bool, results t3SQLiteEntries, now float64) {
	cutoff := now - Window5hSec
	cutoffISO := epochToISO(cutoff)

	const turnsTbl = "orchestration_v2_projection_provider_turns"
	const pthreadsTbl = "orchestration_v2_projection_provider_threads"
	if tables[turnsTbl] {
		turnCols, err := sqliteColumns(db, turnsTbl)
		if err != nil {
			return
		}
		var rows *sql.Rows
		if tables[pthreadsTbl] && turnCols["provider_thread_id"] {
			rows, err = db.Query(`
				SELECT
					th.provider_instance_id,
					th.driver,
					th.provider,
					t.started_at,
					t.completed_at,
					t.payload_json
				FROM orchestration_v2_projection_provider_turns t
				LEFT JOIN orchestration_v2_projection_provider_threads th
					ON t.provider_thread_id = th.provider_thread_id
				WHERE t.payload_json IS NOT NULL
				  AND COALESCE(t.completed_at, t.started_at, '') >= ?`, cutoffISO[:10])
		} else {
			col := func(name string) string {
				if turnCols[name] {
					return name
				}
				return "NULL"
			}
			rows, err = db.Query(fmt.Sprintf(`
				SELECT %s, NULL, NULL, %s AS started_at, %s AS completed_at, payload_json
				FROM orchestration_v2_projection_provider_turns
				WHERE payload_json IS NOT NULL`,
				col("provider"), col("started_at"), col("completed_at")))
		}
		if err != nil {
			return
		}
		for rows.Next() {
			var inst, drv, prov, started, completed, payloadRaw any
			if err := rows.Scan(&inst, &drv, &prov, &started, &completed, &payloadRaw); err != nil {
				continue
			}
			var payloadAny any
			if err := decodeLoose([]byte(strOrEmpty(payloadRaw)), &payloadAny); err != nil {
				continue
			}
			payload, ok := asMap(payloadAny)
			if !ok {
				continue
			}
			ts, ok := firstTimestamp(completed, started,
				payload["completedAt"], payload["startedAt"], payload["startedAtMs"])
			if !ok || ts < cutoff {
				continue
			}
			nativeDriver := ""
			if nr, ok := asMap(payload["nativeTurnRef"]); ok {
				nativeDriver = strOrEmpty(nr["driver"])
			}
			provider := firstProvider(inst, drv, prov, nativeDriver, payload["provider"])
			if provider == "" {
				continue
			}
			usageAny := firstTruthy(payload, "turnTokenUsage", "tokenUsage")
			usage := map[string]any{}
			if usageAny != nil {
				m, ok := asMap(usageAny)
				if !ok {
					continue
				}
				usage = m
			}
			e := results.entry(provider)
			e.Tokens.InputTokens += toInt(firstTruthy(usage, "inputTokens", "input"))
			e.Tokens.CachedInputTokens += toInt(firstTruthy(usage, "cachedInputTokens", "cachedInput"))
			e.Tokens.CacheCreationTokens += toInt(firstTruthy(usage, "cacheCreationTokens"))
			e.Tokens.OutputTokens += toInt(firstTruthy(usage, "outputTokens", "output"))
			e.Tokens.ReasoningTokens += toInt(firstTruthy(usage, "reasoningTokens", "reasoningOutputTokens", "reasoning"))
			e.Tokens.Turns++
			if e.LatestEpoch == nil || ts > *e.LatestEpoch {
				t := ts
				e.LatestEpoch = &t
			}
		}
		rows.Close()
	}
}

var scanLockoutRow = func(rows *sql.Rows, dst ...any) error {
	return rows.Scan(dst...)
}

// readT3Lockouts reports whether every thread could be read completely.
func readT3Lockouts(db *sql.DB, tables map[string]bool, results t3SQLiteEntries, now float64) bool {
	const threadsTbl = "orchestration_v2_projection_threads"
	if !tables[threadsTbl] {
		return false
	}
	thCols, err := sqliteColumns(db, threadsTbl)
	if err != nil {
		return false
	}
	instCol := "NULL"
	if thCols["provider_instance_id"] {
		instCol = "provider_instance_id"
	}
	// Include NULL payload_json rows: the schema allows NULL and we cannot verify
	// that T3 Code never clears a locked-out thread's payload to NULL. If a NULL
	// row appears during an active lockout, the lockout stays only until its known
	// end time (and new lockouts on other rows are still read).
	rows, err := db.Query(fmt.Sprintf(
		"SELECT %s, default_provider, payload_json FROM %s", instCol, threadsTbl))
	if err != nil {
		return false
	}
	defer rows.Close()
	complete := true
	for rows.Next() {
		var inst, def, payloadRaw any
		if err := scanLockoutRow(rows, &inst, &def, &payloadRaw); err != nil {
			complete = false
			continue
		}
		if payloadRaw == nil {
			complete = false
			continue
		}
		var payloadAny any
		if err := decodeLooseStrict([]byte(strOrEmpty(payloadRaw)), &payloadAny); err != nil {
			complete = false
			continue
		}
		payload, ok := asMap(payloadAny)
		if !ok {
			complete = false
			continue
		}
		if strOrEmpty(payload["lastErrorClass"]) != "usage_limit" {
			continue
		}
		provider := firstProvider(inst, def)
		if provider == "" {
			complete = false
			continue
		}
		rawReset, hasReset := payload["usageLimitResetAt"]
		if !hasReset || rawReset == nil {
			complete = false
			continue
		}
		iso, ep := normalizeTimestamp(rawReset)
		if ep == nil {
			complete = false
			continue
		}
		if *ep <= now {
			continue
		}
		// Several locked-out threads: the latest end counts.
		e := results.entry(provider)
		e.ResetAt = laterTime(e.ResetAt, iso)
	}
	return complete && rows.Err() == nil
}
