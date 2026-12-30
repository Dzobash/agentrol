package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func itoa(i int) string { return strconv.Itoa(i) }

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "."
}

func cacheFilePath() (string, error) {
	dir := quotaDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, "snapshots_v1.json"), nil
}

func quotaDir() string {
	return filepath.Join(envOr("XDG_CACHE_HOME", filepath.Join(homeDir(), ".cache")), "t3-quota-mcp")
}

func deriveStatus(windows []Window, resetLockout *string) string {
	if resetLockout != nil && *resetLockout != "" {
		return "exhausted"
	}
	lowest, found := 0.0, false
	for _, w := range windows {
		if w.RemainingPercent != nil && (!found || float64(*w.RemainingPercent) < lowest) {
			lowest, found = float64(*w.RemainingPercent), true
		}
	}
	switch {
	case !found:
		return "unknown"
	case lowest <= 0:
		return "exhausted"
	case lowest <= 15:
		return "warning"
	}
	return "ok"
}

// finalizeSnapshot recomputes time-relative fields for output and strips
// internal cache-only fields. A snapshot is stale if any kept window has no
// observation time or is older than StaleThresholdSec (falling back to
// ObservedAt when no windows are kept).
func finalizeSnapshot(s Snapshot, now float64) Snapshot {
	obs, ok := parseTimestamp(derefStr(s.ObservedAt))
	wins := make([]Window, 0, len(s.Windows))
	hasUnknownAge := false
	oldestEpoch := 0.0
	hasOldest := false
	stale := false
	for _, w := range s.Windows {
		ep := 0.0
		if w.ObservedEpoch != nil {
			ep = *w.ObservedEpoch
		} else if ok && s.ObservedAt != nil {
			ep = obs
		}
		if agedOut(w, ep, now) {
			continue
		}
		if ep <= 0 {
			hasUnknownAge = true
			stale = true
		} else {
			age := int64(max(0, now-ep))
			w.age = &age
			obsEp := ep
			w.observedEpoch = &obsEp
			if !hasOldest || ep < oldestEpoch {
				oldestEpoch = ep
				hasOldest = true
			}
			if now-ep > StaleThresholdSec {
				stale = true
			}
		}
		w.ObservedEpoch = nil
		w.ResetsInSeconds = nil
		if w.ResetsAt != nil {
			if r, ok := parseTimestamp(*w.ResetsAt); ok {
				v := int64(max(0, r-now))
				w.ResetsInSeconds = &v
			}
		}
		wins = append(wins, w)
	}
	switch {
	case len(wins) > 0:
		if hasUnknownAge {
			s.StalenessSeconds = nil
			s.Stale = true
		} else {
			st := int64(max(0, now-oldestEpoch))
			s.StalenessSeconds = &st
			s.Stale = stale
		}
	case ok && s.ObservedAt != nil:
		st := int64(max(0, now-obs))
		s.StalenessSeconds = &st
		s.Stale = now-obs > StaleThresholdSec
	default:
		s.StalenessSeconds = nil
		s.Stale = true
	}
	s.Windows = wins
	s.AuthoritativeQuota = len(wins) > 0
	if !s.lockedOut(now) {
		s.LockoutUntil = nil
	}
	// A used-up window stops counting once its reset has passed.
	current := make([]Window, len(wins))
	for i, w := range wins {
		w.RemainingPercent = w.effectiveRemaining(now)
		current[i] = w
	}
	s.Status = deriveStatus(current, s.LockoutUntil)
	if s.Notes == nil {
		s.Notes = []string{}
	}
	s.FetchedEpoch = nil
	s.Format = 0
	return s
}

// agedOut reports whether a window without a reset time was observed so long ago
// that it must have started over. The default length is 5 hours for session
// windows and one week otherwise.
func agedOut(w Window, observed, now float64) bool {
	if w.ResetsAt != nil || observed <= 0 {
		return false
	}
	length := 7 * 86400.0
	if d := w.WindowDurationMins; d != nil && *d > 0 {
		length = float64(*d) * 60
	} else if windowKind(w) == "session" {
		length = Window5hSec
	}
	return now-observed >= length
}

// observation is one reading of a provider's windows. Epoch 0 means unknown.
type observation struct {
	windows []Window
	epoch   float64
	source  string
}

func observed(windows []Window, epoch *float64, source string) observation {
	o := observation{windows: windows, source: source}
	if epoch != nil {
		o.epoch = *epoch
	}
	return o
}

// groupByEpoch splits windows into observations by each window's own
// ObservedEpoch (falling back to base when unset).
func groupByEpoch(windows []Window, base float64, source string) []observation {
	var out []observation
	byEpoch := map[float64]int{}
	for _, w := range windows {
		ep := base
		if w.ObservedEpoch != nil {
			ep = *w.ObservedEpoch
		}
		i, ok := byEpoch[ep]
		if !ok {
			i = len(out)
			byEpoch[ep] = i
			out = append(out, observation{epoch: ep, source: source})
		}
		out[i].windows = append(out[i].windows, w)
	}
	return out
}

func observedWindows(windows []Window, fallback *float64, source string) []observation {
	base := 0.0
	if fallback != nil {
		base = *fallback
	}
	return groupByEpoch(windows, base, source)
}

// earlierObservations splits a cached snapshot by the time each window was
// observed. Windows that have reset or aged out stay in the merge so an older
// reading they replaced can never come back; finalizeSnapshot drops aged-out
// windows and treats reset windows as full in the output.
func earlierObservations(prev Snapshot) []observation {
	base, _ := parseTimestamp(derefStr(prev.ObservedAt))
	kept := make([]Window, 0, len(prev.Windows))
	for _, w := range prev.Windows {
		if w.RemainingPercent == nil {
			continue
		}
		kept = append(kept, w)
	}
	return groupByEpoch(kept, base, prev.Source)
}

// windowMergeKey identifies the limit a window measures so that independent
// windows of the same kind (such as Cursor's "Overall" and "Cursor Models") do
// not overwrite each other, while synonymous single-limit ids from different
// sources (such as 5h/five_hour/primary or weekly/seven_day/secondary) do.
func windowMergeKey(w Window) string {
	pool := windowPool(w)
	kind := windowKind(w)
	if pool != "" {
		return pool + "/" + kind
	}
	id := strings.ToLower(strings.TrimSpace(w.ID))
	if (kind == "session" && sessionWindowIDs[id]) || (kind == "weekly" && weeklyWindowIDs[id]) {
		return "/" + kind
	}
	return "id:" + id
}

// windowBeats reports whether cand should replace cur as the reading for the
// same window. Order: newer epoch, lower remaining %, later reset time (known
// beats unknown), then lexicographically smaller ID and Label.
func windowBeats(cand Window, candEpoch float64, cur Window, curEpoch float64) bool {
	if candEpoch != curEpoch {
		return candEpoch > curEpoch
	}
	switch {
	case cand.RemainingPercent != nil && cur.RemainingPercent == nil:
		return true
	case cand.RemainingPercent == nil && cur.RemainingPercent != nil:
		return false
	case cand.RemainingPercent != nil && cur.RemainingPercent != nil && *cand.RemainingPercent != *cur.RemainingPercent:
		return *cand.RemainingPercent < *cur.RemainingPercent
	}
	cr, crOK := parseTimestamp(derefStr(cand.ResetsAt))
	ur, urOK := parseTimestamp(derefStr(cur.ResetsAt))
	if crOK != urOK {
		return crOK
	}
	if crOK && cr != ur {
		return cr > ur
	}
	if cand.ID != cur.ID {
		return cand.ID < cur.ID
	}
	return cand.Label < cur.Label
}

// nonFutureObservations drops readings dated beyond the clock skew, before
// newestPerWindow merges them: a future timestamp would outrank every later
// valid reading and hide it until the future arrives. An observation whose
// epoch lies in the future is dropped whole — earlierObservations propagates a
// snapshot's ObservedAt into the epoch of windows without their own
// ObservedEpoch, so this catches a future ObservedAt too — and so is any
// individual window whose own ObservedEpoch lies in the future.
func nonFutureObservations(all []observation, now float64) []observation {
	limit := now + skew.Seconds()
	out := make([]observation, 0, len(all))
	for _, o := range all {
		if o.epoch > limit {
			continue
		}
		kept := slices.DeleteFunc(slices.Clone(o.windows), func(w Window) bool {
			return w.ObservedEpoch != nil && *w.ObservedEpoch > limit
		})
		if len(kept) == 0 && len(o.windows) > 0 {
			continue
		}
		o.windows = kept
		out = append(out, o)
	}
	return out
}

// newestPerWindow takes each limit (by windowMergeKey) from the best
// observation that has it according to windowBeats. A newer reading missing
// another window therefore does not hide a limit that is already known. The
// returned time and source are those of the newest observation (breaking equal
// epoch ties by source name for order independence).
func newestPerWindow(all ...observation) ([]Window, *float64, string) {
	var obs []observation
	for _, o := range all {
		if len(o.windows) > 0 {
			obs = append(obs, o)
		}
	}
	if len(obs) == 0 {
		return []Window{}, nil, "unavailable"
	}
	sort.SliceStable(obs, func(i, j int) bool {
		if obs[i].epoch != obs[j].epoch {
			return obs[i].epoch > obs[j].epoch
		}
		return obs[i].source < obs[j].source
	})
	type winPick struct {
		idx   int
		obs   int
		epoch float64
	}
	picks := map[string]winPick{}
	var windows []Window
	for i, o := range obs {
		for _, w := range o.windows {
			if w.RemainingPercent == nil {
				if i == 0 {
					windows = append(windows, w)
				}
				continue
			}
			key := windowMergeKey(w)
			if prev, ok := picks[key]; ok && prev.obs != i {
				if windowBeats(w, o.epoch, windows[prev.idx], prev.epoch) {
					if o.epoch > 0 {
						ep := o.epoch
						w.ObservedEpoch = &ep
					}
					picks[key] = winPick{idx: prev.idx, obs: prev.obs, epoch: o.epoch}
					windows[prev.idx] = w
				}
				continue
			}
			if o.epoch > 0 {
				ep := o.epoch
				w.ObservedEpoch = &ep
			}
			picks[key] = winPick{idx: len(windows), obs: i, epoch: o.epoch}
			windows = append(windows, w)
		}
	}
	if obs[0].epoch <= 0 {
		return windows, nil, obs[0].source
	}
	ep := obs[0].epoch
	return windows, &ep, obs[0].source
}

// needsLiveProbe reports whether no windows are known or any kept window has
// no usable percentage, no observation time, or is older than StaleThresholdSec.
func needsLiveProbe(windows []Window, obs *float64, now float64) bool {
	if len(windows) == 0 {
		return true
	}
	for _, w := range windows {
		if w.RemainingPercent == nil {
			return true
		}
		ep := 0.0
		if w.ObservedEpoch != nil {
			ep = *w.ObservedEpoch
		} else if obs != nil {
			ep = *obs
		}
		if ep <= 0 || now-ep > StaleThresholdSec {
			return true
		}
	}
	return false
}

func derefStr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

const (
	t3UnavailableFixed = "T3 Code cache reports limits unavailable"
	t3UnavailableBYOK  = "BYOK provider does not expose subscription windows"
)

// safeUnavailableNote logs the raw cache reason to stderr and returns a fixed
// message so raw paths or vendor text never reach the AI model.
func safeUnavailableNote(reason string) string {
	fmt.Fprintf(os.Stderr, "t3-quota-mcp: T3 cache unavailable reason: %s\n", reason)
	if strings.Contains(strings.ToLower(reason), "byok") {
		return t3UnavailableFixed + ": " + t3UnavailableBYOK
	}
	return t3UnavailableFixed
}

// collectQuotas gathers snapshots for the requested providers, reusing the
// flock-protected on-disk cache when fresh (< LocalCacheTTLSec).
func collectQuotas(providers []string, allowLiveProbe bool, nowOverride *float64) (*Report, error) {
	return collectQuotasWithin(providers, allowLiveProbe, nowOverride, LocalCacheTTLSec)
}

// collectQuotasWithin reads every source again when the cached result is ttl seconds
// old or older. With 0 it always reads again.
func collectQuotasWithin(providers []string, allowLiveProbe bool, nowOverride *float64, ttl float64) (*Report, error) {
	now := float64(time.Now().UnixNano()) / 1e9
	if nowOverride != nil {
		now = *nowOverride
	}

	var requested []string
	seen := map[string]bool{}
	for _, p := range providers {
		if isSupported(p) && !seen[p] {
			requested = append(requested, p)
			seen[p] = true
		}
	}
	if len(requested) == 0 {
		requested = append([]string(nil), SupportedProviders...)
	}

	cpath, err := cacheFilePath()
	if err != nil {
		return nil, fmt.Errorf("cache dir: %w", err)
	}
	// Same lock file as Python's Path.with_suffix(".lock") -> snapshots_v1.lock,
	// so Go and Python instances exclude each other.
	unlock, err := lockFile(strings.TrimSuffix(cpath, ".json") + ".lock")
	if err != nil {
		return nil, fmt.Errorf("cache lock: %w", err)
	}
	defer unlock()

	state, err := readCache(cpath, true)
	if err != nil {
		return nil, err
	}
	var needsRefresh []string
	for _, p := range requested {
		snap, ok := state.Snapshots[p]
		fetched := 0.0
		if ok && snap.FetchedEpoch != nil {
			fetched = *snap.FetchedEpoch
		}
		if !ok || snap.Format != snapshotFormat || ttl <= 0 || now-fetched >= ttl {
			needsRefresh = append(needsRefresh, p)
		}
	}

	if len(needsRefresh) > 0 {
		refreshProviders(needsRefresh, &state, allowLiveProbe, now, true)
		if err := writeCacheAtomic(cpath, &state); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not write cache %s: %v\n", cpath, err)
		}
	}

	out := newProviderMap()
	for _, p := range requested {
		if s, ok := state.Snapshots[p]; ok {
			out.Set(p, finalizeSnapshot(s, now))
		}
	}
	return &Report{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   epochToISO(now),
		Providers:     out,
	}, nil
}

func readCache(cpath string, repair bool) (cacheState, error) {
	var state cacheState
	data, err := os.ReadFile(cpath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return state, fmt.Errorf("cache read: %w", err)
	}
	if err == nil {
		if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
			err = errors.New("null cache")
		} else {
			err = json.Unmarshal(data, &state)
		}
		if err != nil && repair {
			backup := cpath + ".corrupt"
			if rerr := os.Rename(cpath, backup); rerr != nil {
				return state, fmt.Errorf("cache backup: %w", rerr)
			}
			return state, fmt.Errorf("cache corrupt (moved to %s): %w", backup, err)
		}
		if err != nil {
			return state, err
		}
	}
	if state.Snapshots == nil {
		state.Snapshots = map[string]Snapshot{}
	}
	if state.Backoffs == nil {
		state.Backoffs = map[string]float64{}
	}
	if state.ProbeTimes == nil {
		state.ProbeTimes = map[string]float64{}
	}
	return state, nil
}

func refreshProviders(needsRefresh []string, state *cacheState, allowLiveProbe bool, now float64, countTokens bool) {
	home := homeDir()
	t3Home := envOr("T3_HOME", filepath.Join(home, ".t3"))
	t3Caches := readT3ProviderCaches(t3Home, now)
	t3SQLite, lockoutsKnown := readT3SQLiteUsage5h(t3Home, now, countTokens)

	var codexLog *codexLocal
	for _, p := range needsRefresh {
		if p == "codex" {
			c := scanCodex(home, now, countTokens)
			codexLog = &c
		}
	}

	for _, provider := range needsRefresh {
		t3c := t3Caches[provider]
		t3s := t3SQLite[provider]
		if t3s == nil {
			t3s = &t3SQLiteEntry{}
		}

		t3Tokens := t3s.Tokens
		var harness TokenCounters
		switch {
		case !countTokens:
			// A route check needs only quota windows and lockouts.
		case provider == "codex":
			if codexLog != nil {
				harness = codexLog.Tokens5h
			}
		case provider == "claude":
			harness = readClaudeLocalLogs5h(home, now)
		case provider == "opencode":
			harness = readOpenCodeSQLite5h(home, now)
		case provider == "mistral-vibe":
			harness = readVibeLocalLogs5h(home, now)
		}

		// Avoid double-counting T3-spawned turns that also write native harness logs.
		var primary TokenCounters
		tokenSource := "none"
		if harness.nonZero() {
			primary, tokenSource = harness, "harness_logs"
		} else if t3Tokens.nonZero() {
			primary, tokenSource = t3Tokens, "t3_sqlite"
		}

		// Candidate quota windows, from every source that has some.
		notes := []string{}
		if t3c.UnavailableReason != "" && len(t3c.Windows) == 0 {
			notes = append(notes, safeUnavailableNote(t3c.UnavailableReason))
		}
		candidates := observedWindows(t3c.Windows, t3c.ObservedEpoch, "t3_cache")
		if provider == "codex" && codexLog != nil {
			candidates = append(candidates, observedWindows(codexLog.Windows, codexLog.LimitsEpoch, "harness_logs")...)
		}
		// Earlier readings stay in use until newer ones arrive. Without this, a known
		// limit was forgotten as soon as its source stopped answering.
		prev := state.Snapshots[provider]
		candidates = append(candidates, earlierObservations(prev)...)
		windows, obs, source := newestPerWindow(nonFutureObservations(candidates, now)...)

		// Live CLI refresh ONLY if windows are missing or any kept window is >15m stale.
		missingOrStale := needsLiveProbe(windows, obs, now)
		if allowLiveProbe && missingOrStale && (provider == "antigravity" || provider == "codex" || provider == "muse") {
			backoffUntil := state.Backoffs[provider]
			lastProbe := state.ProbeTimes[provider]
			if now < backoffUntil {
				notes = append(notes, fmt.Sprintf("Live CLI probe in cooldown for %ds", int64(backoffUntil-now)))
			} else if now-lastProbe >= MinLiveProbeTTLSec {
				state.ProbeTimes[provider] = now
				var live []Window
				var errMsg string
				switch provider {
				case "antigravity":
					live, errMsg = probeAntigravityCLI(now)
				case "muse":
					live, errMsg = probeMuseCLI(now)
				default:
					live, errMsg = probeCodexAppServer(now)
				}
				if errMsg != "" {
					state.Backoffs[provider] = now + BackoffSec
					notes = append(notes, errMsg)
				} else if len(live) > 0 {
					candidates = append(candidates, observed(live, &now, "vendor_cli"))
					windows, obs, source = newestPerWindow(nonFutureObservations(candidates, now)...)
					delete(state.Backoffs, provider)
				}
			}
		}

		if len(windows) == 0 && source == "unavailable" && tokenSource != "none" {
			source = tokenSource
			n := now
			if t3s.LatestEpoch != nil {
				n = *t3s.LatestEpoch
			}
			obs = &n
		}

		if provider == "claude" && len(windows) == 0 {
			notes = append(notes,
				"No cached Claude windows found in ~/.t3/caches/claudeAgent.json; "+
					"open Usage -> Limits in T3 Code once to populate (direct /api/oauth/usage polling is disabled to prevent 429s).")
		}

		// Only a completed read of T3 Code's database can end a lockout early.
		lockout := t3s.ResetAt
		if !lockoutsKnown && prev.lockedOut(now) {
			lockout = laterTime(lockout, prev.LockoutUntil)
		}

		fetched := now
		state.Snapshots[provider] = Snapshot{
			Provider:           provider,
			Status:             deriveStatus(windows, lockout),
			AuthoritativeQuota: len(windows) > 0,
			Source:             source,
			ObservedAt:         epochToISOPtr(obs),
			Stale:              true,
			Windows:            windows,
			ResetCredits:       t3c.ResetCredits,
			LocalUsage5h:       primary,
			LocalUsageSource:   tokenSource,
			T3Usage5h:          t3Tokens,
			Notes:              notes,
			LockoutUntil:       lockout,
			FetchedEpoch:       &fetched,
			Format:             snapshotFormat,
		}
	}
}

func writeCacheAtomic(path string, state *cacheState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// writeFileAtomic writes via temp file + rename so a crash never leaves a
// truncated file behind.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".snapshots-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// buildRoutingRecommendation ranks providers by their tightest remaining window.
func buildRoutingRecommendation(report *Report, minRemaining float64) Recommendation {
	rec := Recommendation{
		GeneratedAt:                  report.GeneratedAt,
		MinRemainingPercentThreshold: pyFloat(minRemaining),
		RecommendedOrder:             []RouteSummary{},
		LowOrExhausted:               []RouteSummary{},
		UnknownQuota:                 []UnknownSummary{},
	}
	now := float64(time.Now().Unix())
	if t, ok := parseTimestamp(report.GeneratedAt); ok {
		now = t
	}
	for _, provider := range report.Providers.keys {
		snap := report.Providers.vals[provider]
		var bottleneck *Window
		for i := range snap.Windows {
			current := snap.Windows[i]
			current.RemainingPercent = current.effectiveRemaining(now)
			w := &current
			if w.RemainingPercent != nil && (bottleneck == nil || *w.RemainingPercent < *bottleneck.RemainingPercent) {
				bottleneck = w
			}
		}
		if bottleneck == nil {
			rec.UnknownQuota = append(rec.UnknownQuota, UnknownSummary{
				Provider:     provider,
				Reason:       "no authoritative quota window available",
				LocalTurns5h: snap.LocalUsage5h.Turns,
			})
			continue
		}
		limiting := bottleneck.Label
		if limiting == "" {
			limiting = bottleneck.ID
		}
		summary := RouteSummary{
			Provider:            provider,
			MinRemainingPercent: *bottleneck.RemainingPercent,
			LimitingWindow:      limiting,
			ResetsAt:            bottleneck.ResetsAt,
			ResetsInSeconds:     bottleneck.ResetsInSeconds,
			Stale:               snap.Stale,
			Source:              snap.Source,
		}
		if float64(summary.MinRemainingPercent) >= minRemaining && snap.Status != "exhausted" {
			rec.RecommendedOrder = append(rec.RecommendedOrder, summary)
		} else {
			rec.LowOrExhausted = append(rec.LowOrExhausted, summary)
		}
	}
	sort.SliceStable(rec.RecommendedOrder, func(i, j int) bool {
		return rec.RecommendedOrder[i].MinRemainingPercent > rec.RecommendedOrder[j].MinRemainingPercent
	})
	sort.SliceStable(rec.LowOrExhausted, func(i, j int) bool {
		return rec.LowOrExhausted[i].MinRemainingPercent < rec.LowOrExhausted[j].MinRemainingPercent
	})
	return rec
}
