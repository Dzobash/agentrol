package main

// Dispatch gate: decides whether an orchestrator may START a new task on a
// provider (or provider pool). It never says anything about running tasks;
// those are always allowed to finish.
//
// Rules (thresholds are parameters):
//   - session window (5h): new task only if remaining > sessionMin (default 15%)
//   - weekly window:       new task only if remaining > weeklyMin  (default 10%)
//   - both must pass; a pool without a session window is gated on weekly only
//   - a window that is missing counts as 100% remaining (pool unused since its reset)
//   - a window whose reset time has passed counts as 100% remaining (it has started over)
//   - Antigravity is gated per pool (Gemini vs Claude/GPT)
//   - providers with no quota data at all are allowed but reported as unknown
//   - a T3 Code usage-limit lockout blocks the whole provider
//
// Pace is advice on top of the gate, never a block: weekly remaining % minus the
// % of the weekly window still ahead. Positive means quota will go unused at the
// current rate; negative means it will run out before the reset.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultSessionMin = 15.0
	defaultWeeklyMin  = 10.0
)

// knownPools lists the quota pools a provider is known to have. A pool with no
// windows at all has unknown quota, also when another pool of the provider has some.
var knownPools = map[string][]string{
	"antigravity": {"gemini", "claude-gpt"},
}

var poolRenames = map[string]string{"3p": "claude-gpt"}

var poolLabels = map[string]string{
	"gemini":     "Gemini models",
	"claude-gpt": "Claude and GPT models",
}

type DispatchWindow struct {
	ID               string  `json:"id"`
	Label            string  `json:"label"`
	Kind             string  `json:"kind"` // "session" or "weekly"
	RemainingPercent pyFloat `json:"remaining_percent"`
	ResetsAt         *string `json:"resets_at"`
	ResetPassed      bool    `json:"reset_passed,omitempty"`
}

type DispatchTarget struct {
	Target          string           `json:"target"` // "codex" or "antigravity:gemini"
	Provider        string           `json:"provider"`
	Pool            string           `json:"pool,omitempty"`
	PoolLabel       string           `json:"pool_label,omitempty"`
	CanStart        bool             `json:"can_start"`
	Quota           string           `json:"quota"` // "known" or "unknown"
	SessionPercent  *pyFloat         `json:"session_remaining_percent"`
	WeeklyPercent   *pyFloat         `json:"weekly_remaining_percent"`
	BlockedBy       []string         `json:"blocked_by"`
	EligibleAgainAt *string          `json:"eligible_again_at"`
	WeeklyPace      *pyFloat         `json:"weekly_pace"`
	Stale           bool             `json:"stale"`
	DataAgeSeconds  *int64           `json:"data_age_seconds"` // of this target's own windows; nil if unknown
	Windows         []DispatchWindow `json:"windows"`
	headroom        float64
	readingEpoch    *float64
	limits          settings
	manualNote      string

	Effective DispatchThresholds `json:"effective_thresholds"`
}

type BlockedSummary struct {
	Target          string  `json:"target"`
	Reason          string  `json:"reason"`
	EligibleAgainAt *string `json:"eligible_again_at"`
}

// PaceSummary compares weekly quota left with weekly time left, for targets
// that may start a new task.
type PaceSummary struct {
	Target string  `json:"target"`
	Pace   pyFloat `json:"pace"`
}

type DispatchThresholds struct {
	SessionMin pyFloat `json:"session_min_remaining_percent"`
	WeeklyMin  pyFloat `json:"weekly_min_remaining_percent"`
}

type DispatchReport struct {
	GeneratedAt  string             `json:"generated_at"`
	Thresholds   DispatchThresholds `json:"thresholds"`
	Rule         string             `json:"rule,omitempty"`
	CanStart     []string           `json:"can_start"`
	UnknownQuota []string           `json:"can_start_unknown_quota"`
	Pace         []PaceSummary      `json:"weekly_pace"`
	Blocked      []BlockedSummary   `json:"blocked"`
	StaleData    []string           `json:"stale_data"`
	Targets      []DispatchTarget   `json:"targets,omitempty"`

	Overrides map[string]time.Time `json:"weekly_overrides,omitempty"`
	Error     string               `json:"error,omitempty"`
}

const dispatchRule = "Gate for NEW tasks only: never stop or interrupt a running task because of quota. " +
	"Start new tasks only on targets in can_start, or on Mistral Vibe when listed under can_start_unknown_quota. " +
	refreshRule + "Your routing order decides between them. Prefer more headroom (can_start is sorted best first) " +
	"only between otherwise equal options. Do not start tasks on blocked targets before eligible_again_at. " +
	paceRule

const lockoutReason = "T3 Code reports a usage-limit lockout for this provider"

// refreshRule says what the start check (startcheck.go) does with missing and old data.
const refreshRule = "Any other target in can_start_unknown_quota, or with data_age_seconds above 3600 or null " +
	"(shown with detail), first needs one tiny task that refreshes its data: send a new agent exactly " +
	"\"" + refreshText + "\" and check again. "

const paceRule = "weekly_pace is weekly % left minus % of the week left, best first: positive means quota " +
	"would go unused, negative means it runs out before the reset. It never blocks a target."

// windowPace returns remaining % minus the % of the window still ahead, or nil
// when the window is not exactly one week long, or its reset is unknown or past.
func windowPace(w Window, remaining, now float64) *pyFloat {
	if w.ResetsAt == nil || w.WindowDurationMins == nil || *w.WindowDurationMins != 7*24*60 {
		return nil
	}
	reset, ok := parseTimestamp(*w.ResetsAt)
	if !ok || reset <= now {
		return nil
	}
	timeLeft := clamp((reset-now)/(float64(*w.WindowDurationMins)*60)*100, 0, 100)
	p := pyFloat(round1(remaining - timeLeft))
	return &p
}

// Canonical single-limit ids shared between windowKind and windowMergeKey.
var sessionWindowIDs = map[string]bool{
	"5h":        true,
	"five_hour": true,
	"primary":   true,
	"session":   true,
}

var weeklyWindowIDs = map[string]bool{
	"weekly":    true,
	"seven_day": true,
	"secondary": true,
}

// windowKind classifies a window as "session" (<= 1 day) or "weekly".
func windowKind(w Window) string {
	if d := w.WindowDurationMins; d != nil && *d > 0 {
		if *d <= 24*60 {
			return "session"
		}
		return "weekly"
	}
	if sessionWindowIDs[strings.ToLower(strings.TrimSpace(w.ID))] {
		return "session"
	}
	s := strings.ToLower(w.ID + " " + w.Label)
	for _, k := range []string{"5h", "five", "session", "hour"} {
		if strings.Contains(s, k) {
			return "session"
		}
	}
	return "weekly"
}

// windowPool returns the pool a window belongs to ("" = the provider's only pool).
// Pooled window ids look like "<pool>-5h" / "<pool>-weekly".
func windowPool(w Window) string {
	id := strings.ToLower(w.ID)
	for _, suf := range []string{"-5h", "-weekly"} {
		if strings.HasSuffix(id, suf) && len(id) > len(suf) {
			p := id[:len(id)-len(suf)]
			if r, ok := poolRenames[p]; ok {
				return r
			}
			return p
		}
	}
	return ""
}

func targetName(provider, pool string) string {
	if pool == "" {
		return provider
	}
	return provider + ":" + pool
}

func buildDispatchReport(report *Report, sessionMin, weeklyMin float64, detail bool) DispatchReport {
	now := float64(time.Now().Unix())
	if t, ok := parseTimestamp(report.GeneratedAt); ok {
		now = t
	}
	cfg, err := loadSettings()
	if err != nil {
		return DispatchReport{GeneratedAt: report.GeneratedAt, Error: "Cannot read quota settings. Ask the owner to run doctor."}
	}
	at := time.Unix(int64(now), 0)
	globalSession, _ := resolve(cfg.Session, "global", defaultSessionMin)
	globalWeekly, _ := resolve(cfg.Weekly, "global", defaultWeeklyMin)
	out := DispatchReport{
		Overrides:    map[string]time.Time{},
		GeneratedAt:  report.GeneratedAt,
		Thresholds:   DispatchThresholds{pyFloat(max(sessionMin, globalSession)), pyFloat(max(weeklyMin, globalWeekly))},
		CanStart:     []string{},
		UnknownQuota: []string{},
		Pace:         []PaceSummary{},
		Blocked:      []BlockedSummary{},
		StaleData:    []string{},
	}

	var targets []DispatchTarget
	for _, provider := range report.Providers.keys {
		snap := report.Providers.vals[provider]
		if snap.Stale && len(snap.Windows) > 0 {
			out.StaleData = append(out.StaleData, provider)
		}

		// Group windows by pool, keeping first-seen order.
		var poolOrder []string
		byPool := map[string][]Window{}
		for _, w := range snap.Windows {
			if w.RemainingPercent == nil {
				continue
			}
			p := windowPool(w)
			if _, seen := byPool[p]; !seen {
				poolOrder = append(poolOrder, p)
			}
			byPool[p] = append(byPool[p], w)
		}

		lockedOut := snap.lockedOut(now)
		if len(poolOrder) == 0 {
			pools := knownPools[provider]
			if len(pools) == 0 {
				pools = []string{""}
			}
			for _, pool := range pools {
				t := DispatchTarget{
					Target: targetName(provider, pool), Provider: provider, Pool: pool, PoolLabel: poolLabels[pool],
					CanStart: !lockedOut, Quota: "unknown", BlockedBy: []string{}, Stale: snap.Stale,
					Windows: []DispatchWindow{}, headroom: -1,
				}
				if lockedOut {
					t.BlockedBy, t.EligibleAgainAt = []string{lockoutReason}, snap.LockoutUntil
				}
				targets = append(targets, t)
			}
			continue
		}
		for _, p := range knownPools[provider] {
			if _, seen := byPool[p]; !seen {
				poolOrder = append(poolOrder, p)
				byPool[p] = nil
			}
		}

		for _, pool := range poolOrder {
			t := DispatchTarget{
				Target: targetName(provider, pool), Provider: provider, Pool: pool, PoolLabel: poolLabels[pool],
				CanStart: true, Quota: "known", BlockedBy: []string{}, Stale: snap.Stale,
				Windows: []DispatchWindow{}, headroom: 100,
			}
			if len(byPool[pool]) == 0 {
				t.Quota, t.headroom = "unknown", -1
			}
			sessionFloor, _ := resolve(cfg.Session, t.Target, defaultSessionMin)
			weeklyFloor, _ := cfg.weekly(t.Target, at)
			t.DataAgeSeconds = dataAge(byPool[pool], now)
			var blockResets []*string
			for _, w := range byPool[pool] {
				kind := windowKind(w)
				rem := float64(*w.RemainingPercent)
				dw := DispatchWindow{ID: w.ID, Label: w.Label, Kind: kind, RemainingPercent: pyFloat(rem), ResetsAt: w.ResetsAt}
				dw.ResetPassed = w.resetPassed(now)
				rem = float64(*w.effectiveRemaining(now))
				t.Windows = append(t.Windows, dw)

				min, slot := max(weeklyFloor, weeklyMin), &t.WeeklyPercent
				if kind == "session" {
					min, slot = max(sessionFloor, sessionMin), &t.SessionPercent
				}
				eff := pyFloat(rem)
				if *slot == nil || eff < **slot {
					*slot = &eff
				}
				if kind == "weekly" {
					// Several weekly windows: the tightest pace counts.
					if p := windowPace(w, rem, now); p != nil && (t.WeeklyPace == nil || *p < *t.WeeklyPace) {
						t.WeeklyPace = p
						t.readingEpoch = w.observedEpoch
					}
				}
				if rem < t.headroom {
					t.headroom = rem
				}
				if rem <= min {
					label := w.Label
					if label == "" {
						label = w.ID
					}
					t.BlockedBy = append(t.BlockedBy, fmt.Sprintf("%s %s%% <= %s%% (%s)",
						kind, fmtPct(rem), fmtPct(min), label))
					blockResets = append(blockResets, w.ResetsAt)
				}
			}
			// A nil session/weekly percentage means "no such window": counts as 100% remaining.
			if t.readingEpoch == nil && t.DataAgeSeconds != nil && !neverReports[t.Provider] {
				ep := now - float64(*t.DataAgeSeconds)
				t.readingEpoch = &ep
			}
			if lockedOut {
				t.BlockedBy = append(t.BlockedBy, lockoutReason)
				blockResets = append(blockResets, snap.LockoutUntil)
			}
			if len(t.BlockedBy) > 0 {
				t.CanStart = false
				t.EligibleAgainAt = latestReset(blockResets)
			}
			targets = append(targets, t)
		}
	}

	for i := range targets {
		t := &targets[i]
		t.limits = cfg
		session, _ := resolve(cfg.Session, t.Target, defaultSessionMin)
		weekly, source := cfg.weekly(t.Target, at)
		if source == "override" {
			out.Overrides[t.Target] = cfg.Expires[t.Target]
		}
		t.Effective = DispatchThresholds{pyFloat(max(session, sessionMin)), pyFloat(max(weekly, weeklyMin))}
		if t.Target == "mistral-vibe" {
			readMistral().apply(t, at, float64(t.Effective.WeeklyMin))
		}
	}
	sort.SliceStable(targets, func(i, j int) bool { return targets[i].headroom > targets[j].headroom })
	for _, t := range targets {
		switch {
		case !t.CanStart:
			out.Blocked = append(out.Blocked, BlockedSummary{t.Target, strings.Join(t.BlockedBy, "; "), t.EligibleAgainAt})
		case t.Quota == "unknown":
			out.UnknownQuota = append(out.UnknownQuota, t.Target)
		default:
			out.CanStart = append(out.CanStart, t.Target)
			if t.WeeklyPace != nil {
				out.Pace = append(out.Pace, PaceSummary{t.Target, *t.WeeklyPace})
			}
		}
	}
	sort.SliceStable(out.Pace, func(i, j int) bool { return out.Pace[i].Pace > out.Pace[j].Pace })
	if detail {
		out.Rule = dispatchRule
		out.Targets = targets
	}
	return out
}

// dataAge returns the age of the oldest window, or nil if it is unknown or there is no
// window. A window that has reset and is missing from a newer reading of the same pool
// does not count: it is unused since its reset, and would otherwise look old forever.
func dataAge(windows []Window, now float64) *int64 {
	var newest, oldest *int64
	for _, w := range windows {
		if w.age == nil {
			return nil
		}
		if newest == nil || *w.age < *newest {
			newest = w.age
		}
	}
	for _, w := range windows {
		if w.resetPassed(now) && *w.age > *newest {
			continue
		}
		if oldest == nil || *w.age > *oldest {
			oldest = w.age
		}
	}
	return oldest
}

// latestReset returns the latest of the given reset times, or nil if any is
// unknown (then we cannot say when the target becomes eligible again).
func latestReset(resets []*string) *string {
	var best *string
	var bestT float64
	for _, r := range resets {
		if r == nil {
			return nil
		}
		t, ok := parseTimestamp(*r)
		if !ok {
			return nil
		}
		if best == nil || t > bestT {
			best, bestT = r, t
		}
	}
	return best
}

func fmtPct(f float64) string {
	return strconv.FormatFloat(round1(f), 'f', -1, 64)
}
