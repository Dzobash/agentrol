package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const routeTimeout = 8 * time.Second

// Never launch a vendor CLI from route mode.
func routeQuota(now time.Time, repair bool) (map[string]targetState, error) {
	busy := false
	if repair {
		unlock, err := lockFileWithin(filepath.Join(quotaDir(), "snapshots_v1.lock"), 200*time.Millisecond)
		if err != nil {
			return nil, err
		}
		busy = unlock == nil
		if !busy {
			defer unlock()
		}
	}
	cache, err := readCache(filepath.Join(quotaDir(), "snapshots_v1.json"), repair && !busy)
	if err != nil {
		return nil, err
	}
	epoch := float64(now.Unix())
	providers := []string{"claude", "codex", "antigravity", "cursor", "mistral-vibe"}
	before := maps.Clone(cache.Snapshots)
	refreshProviders(providers, &cache, false, epoch, false)
	if busy {
		var saved bool
		cache, saved = saveLater(cache, epoch)
		busy = !saved // A recovered lock means fresh readings, not a busy cache.
	} else if repair { // under the lock
		if err := saveReadings(before, cache, epoch); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not save the quota readings: %v\n", err)
		}
	}
	report := &Report{GeneratedAt: epochToISO(epoch), Providers: newProviderMap()}
	for _, p := range providers {
		snap := cache.Snapshots[p]
		for i, w := range snap.Windows {
			if w.ObservedEpoch != nil && *w.ObservedEpoch > epoch+skew.Seconds() {
				snap.Windows[i].ObservedEpoch = new(float64) // unknown age
			}
		}
		report.Providers.Set(p, finalizeSnapshot(snap, epoch))
	}
	check := startChecker{collect: func([]string) (*Report, error) { return report, nil }}
	states, err := check.states(providers)
	if busy {
		for plan, q := range states {
			if q.state == "unknown" {
				q.state = "busy"
				states[plan] = q
			}
		}
	}
	return states, err
}

// saveLater tries the lock once more after a check that found it busy. Another program may have
// saved newer readings meanwhile, so it compares both. The sources are not read again, and a
// lock that stays busy only costs this reading: neither may delay or refuse the start.
// It returns the merged readings, or the seen ones when the lock or read failed, so that the
// current start decision can use the newest readings too. The second result reports whether the
// lock was acquired, the latest cache was read, and the merged readings were saved.
func saveLater(seen cacheState, now float64) (cacheState, bool) {
	unlock, err := lockFileWithin(filepath.Join(quotaDir(), "snapshots_v1.lock"), 500*time.Millisecond)
	if err != nil || unlock == nil {
		return seen, false
	}
	defer unlock()
	latest, err := readCache(filepath.Join(quotaDir(), "snapshots_v1.json"), false)
	if err != nil {
		return seen, false
	}
	merged := latest
	merged.Snapshots = map[string]Snapshot{}
	for provider, snap := range seen.Snapshots {
		other := latest.Snapshots[provider]
		windows, observedAt, source := newestPerWindow(nonFutureObservations(append(earlierObservations(other), earlierObservations(snap)...), now)...)
		snap.Windows, snap.ObservedAt, snap.Source = windows, epochToISOPtr(observedAt), source
		snap.LockoutUntil = laterTime(snap.LockoutUntil, other.LockoutUntil) // the next complete read ends it
		merged.Snapshots[provider] = snap
	}
	if err := saveReadings(latest.Snapshots, merged, now); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not save the quota readings: %v\n", err)
		return merged, false
	}
	return merged, true
}

// saveReadings keeps the windows and lockouts that a route check saw, so that an older and better
// reading cannot come back when their source disappears. Everything else stays as the last full
// refresh left it. A route check counts no tokens, so its fetch time must not look like one.
func saveReadings(before map[string]Snapshot, seen cacheState, now float64) error {
	saved := cacheState{Snapshots: maps.Clone(before), Backoffs: seen.Backoffs, ProbeTimes: seen.ProbeTimes}
	for provider, next := range seen.Snapshots {
		snap, ok := before[provider]
		if !ok { // No fetch time and no format: the next full refresh does not reuse it.
			snap = Snapshot{Provider: provider, Source: next.Source, LocalUsageSource: "none", Notes: []string{}, Windows: []Window{}}
		}
		// A time in the future would hide every later reading, so future-dated observations are
		// dropped before merging instead of skipping the whole provider: valid windows and the
		// lockout of this reading are still kept, and ObservedAt is recomputed from kept windows.
		nextObs := nonFutureObservations(earlierObservations(next), now)
		if len(nextObs) > 0 {
			candidates := append(nonFutureObservations(earlierObservations(snap), now), nextObs...)
			windows, observedAt, source := newestPerWindow(candidates...)
			snap.Windows, snap.ObservedAt, snap.Source = windows, epochToISOPtr(observedAt), source
		}
		snap.LockoutUntil = next.LockoutUntil
		saved.Snapshots[provider] = snap
	}
	return writeCacheAtomic(filepath.Join(quotaDir(), "snapshots_v1.json"), &saved)
}

func threadTarget(id string) (map[string]any, string, string, error) {
	db, err := openT3State()
	if err != nil {
		return nil, "", "", err
	}
	defer db.Close()
	var inst, def, raw any
	err = db.QueryRow(`SELECT provider_instance_id, default_provider, json_extract(payload_json,'$.modelSelection')
		FROM orchestration_v2_projection_threads WHERE thread_id=?`, id).Scan(&inst, &def, &raw)
	sel := looseMap(raw)
	provider, model := providerAndModel(sel, sel["providerInstanceId"], inst, def)
	if sel != nil && !truthy(sel["instanceId"]) {
		sel["instanceId"] = orTruthy(sel["providerInstanceId"], inst, def)
	}
	return sel, provider, poolOf(provider, model), err
}

func selection(sel map[string]any) (routeModel, string) {
	opts, ok := asMap(sel["options"])
	if !ok {
		opts = map[string]any{}
		for _, raw := range asList(sel["options"]) {
			item := looseMap(raw)
			id := strOrEmpty(item["id"])
			if id == "" || opts[id] != nil {
				return routeModel{}, ""
			}
			opts[id] = item["value"]
		}
	}
	provider := firstTruthy(sel, "instanceId", "providerInstanceId")
	for _, m := range policy.Models {
		effort := strOrEmpty(opts[m.Option])
		if m.Provider == provider && m.Model == sel["model"] && slices.Contains(m.Efforts, effort) {
			for _, other := range policy.Models {
				if other.Option != m.Option && opts[other.Option] != nil {
					return routeModel{}, ""
				}
			}
			if sel["providerInstanceId"] == nil || sel["providerInstanceId"] == provider {
				return m, effort
			}
		}
	}
	return routeModel{}, ""
}

func quotaHint(plan, state string) string {
	if state == "busy" {
		return "quota cache busy, try again"
	}
	if plan == "claude" {
		return "old or missing data. Ask the owner to open Usage -> Limits in T3 Code"
	}
	m := policy.Models[policy.Refresh[plan]]
	if len(m.Efforts) == 0 {
		return "missing or old data"
	}
	return fmt.Sprintf("old or missing data. Use delegate_task providerInstanceId=%s model=%s options.%s=%s task=%q (once per 10 minutes), then recheck",
		m.Provider, m.Model, m.Option, m.Efforts[0], refreshText)
}

func hasArg(args map[string]any, key string) bool {
	v, ok := args[key]
	return ok && v != nil
}

// settledRefusal returns a refusal reason when the calling thread is settled or its
// settled state cannot be verified, and the call is not a genuine continuation of
// existing work (ADR 0019).
func (a *activity) settledRefusal(w workStart, call hookCall, tool string) string {
	if a.callerSettled == settledActive {
		return ""
	}
	native := ownMessageTools[tool]
	promote := tool == "t3_queue" && call.Args["action"] == "promote_to_steer"
	plan := targetName(w.Provider, w.Pool)
	steer := w.Provider != "" && a.working == plan && call.Args["mode"] == "steer" && !hasArg(call.Args, "outputSchema")
	follow := followUpLine.MatchString(w.Text)
	if promote || (w.Message && !strings.HasPrefix(w.Text, "JOB:") && (follow || (!native && steer))) {
		return ""
	}
	if a.callerSettled == settledYes {
		return settledThreadReason
	}
	return settledUnknownReason
}

func (a *activity) decide(w workStart, call hookCall, tool, thread string, now time.Time, e *routeEvent) {
	j, jobErr := parseJob(w.Text)
	if j.kind != "" {
		e.Kind, e.Risk = j.kind, j.risk
	}
	if reason := a.settledRefusal(w, call, tool); reason != "" {
		if w.Provider != "" {
			e.Used = targetName(w.Provider, w.Pool)
		}
		e.Reason = reason
		return
	}
	native := ownMessageTools[tool]
	promote := tool == "t3_queue" && call.Args["action"] == "promote_to_steer"
	if w.Problem != "" || w.Provider == "" {
		e.Reason = "Unknown target or invalid call. " + jobHelp()
		if w.Problem == otherMachine {
			e.Reason = otherMachine
		}
		return
	}
	plan := targetName(w.Provider, w.Pool)
	e.Used = plan
	q := a.quota[plan].state
	if plan == "antigravity" {
		for _, pool := range knownPools[plan] {
			if a.quota[targetName(plan, pool)].state == "low" {
				q = "low"
			}
		}
	}
	m, effort := selection(w.Selection)
	switch {
	case tool == "Agent" && e.Tool == "claude" && call.Args["subagent_type"] == "web-fetch":
		e.Kind, e.Allowed, e.Reason = "web-fetch", q == "ok", "Page reader."
		if q == "low" {
			e.Reason = "Too little quota for the page reader."
		} else if q != "ok" {
			e.Reason = quotaHint(plan, q)
		} else if a.capped(plan) && a.full(plan) {
			e.Allowed, e.Reason = false, a.fullReason(plan)
		}
		return
	case native || promote || w.Message && !strings.HasPrefix(w.Text, "JOB:"):
		e.Kind, e.Reason = "message", "Existing work."
		active := a.working == plan && call.Args["mode"] != "queue" && call.Args["mode"] != "restart" && !hasArg(call.Args, "outputSchema")
		follow := followUpLine.MatchString(w.Text)
		if !native && !promote && (a.last != plan || !active && !follow) {
			e.Reason = "Use JOB for new or switched threads. For existing work on the same plan use FOLLOW-UP: <task>."
			return
		}
		open := slices.ContainsFunc(takeoverTargets, func(p string) bool {
			return policy.Limits[p] > 0 && a.quota[p].state == "ok" // not a plan that this setup no longer has
		})
		e.Allowed = q != "low" || follow && !open
		if !e.Allowed {
			e.Reason = "Too little quota. Use another eligible plan or wait."
		} else if q == "low" { // The exception of ADR 0009. The owner sees it, without the text of the task.
			e.Reason = "Low-quota exception for a follow-up: " + plan + " is too low, and no other plan is free."
			a.note = e.Reason
		}
		return
	case ownStartTools[tool] || tool == "RemoteTrigger":
		e.Reason = "Use delegate_task with an explicit target. " + jobHelp()
		return
	case call.Args["role"] == "review" || truthy(call.Args["reviewPullRequest"]):
		if jobErr == nil && !j.authored() {
			e.Reason = "Provide a message with a review JOB and authors. " + jobHelp()
			return
		}
	case strings.TrimSpace(w.Text) == refreshText && !w.Several && !w.Extra && thread == "" && !w.Message:
		e.Kind, e.Reason = "refresh", plan+" "+quotaHint(plan, q)
		if q == "ok" {
			e.Reason = plan + " needs no refresh. Start your job with its JOB line."
		} else if q == "low" {
			e.Reason = plan + " is too low, and a refresh does not change that."
			if reset := a.quota[plan].target.EligibleAgainAt; reset != nil {
				e.Reason += " Wait until " + *reset + "."
			}
		} else if a.full(plan) {
			e.Reason = a.fullReason(plan) + " Wait for a slot before refreshing."
		} else if q == "unknown" && m.Plan == plan && m.Model == policy.Models[policy.Refresh[plan]].Model {
			minutes, ok, err := bookRefresh(plan, func() float64 { return float64(time.Now().Unix()) })
			if err != nil {
				e.Reason = fmt.Sprintf("%s: cannot record the refresh task. Check the quota cache directory. Ask the owner.", plan)
				return
			}
			if !ok {
				e.Reason = fmt.Sprintf("%s already got a refresh task %d minutes ago. Wait for that one, then recheck. Only one may run per 10 minutes.", plan, minutes)
				return
			}
			e.Allowed, e.Model, e.Effort, e.Thread, e.Ticket = true, m.Model, effort, plan, a.count[plan]+1
		}
		return
	}
	if jobErr != nil {
		e.Reason = jobErr.Error()
		return
	}
	var err error
	e.Evidence, err = reviewEvidence(&j)
	if err != nil {
		e.Reason = err.Error()
		return
	}
	e.Risk = j.risk
	key := threadKey(thread, plan)
	state := a.forThread(key, plan)
	c := chooseRoute(j, state)
	e.Chosen, e.Reason = c.Plan, c.refusal(tool)
	if c.Plan != "" && c.Plan != plan && q == "ok" && state.capped(plan) && state.full(plan) {
		e.Reason += " " + state.fullReason(plan)
	}
	if c.newThread && !slices.Contains([]string{"delegate_task", "create_threads", "t3_thread_launch"}, tool) {
		return
	}
	if c.Plan == plan && slices.Contains(c.Routes, routeOption{m.Provider, m.Model, m.Option, effort}) {
		e.Model, e.Effort, e.Allowed, e.Reason, e.Override = m.Model, effort, true, c.Reason, c.UsedKey
		note := strings.TrimSpace(c.notice)
		if c.newThread {
			note = c.Reason
		}
		if note != "" && !strings.Contains(a.note, note) {
			a.note = strings.TrimSpace(a.note + " " + note)
		}
		e.Time = now
		e.Thread = key
		e.Ticket = a.count[e.Thread] + 1
		a.book(*e)
		if c.UsedKey {
			a.override = ""
		}
	}
}

func routeLock() (func(), error) {
	if !crossProcessLock {
		return nil, errors.New("route mode requires cross-process locking")
	}
	if _, err := cacheFilePath(); err != nil {
		return nil, err
	}
	return lockFile(routeLog() + ".lock")
}

func checkRoutes(harness string, raw []byte) startDecision {
	call, err := parseHookCall(raw)
	if harness == "claude" && call.Cursor {
		harness = "cursor" // The answer keeps Claude's format, which both of them read.
	}
	provider, known := hookHarnesses[harness]
	if !known {
		harness = "unknown"
	}
	tool := shortToolName(call.Tool)
	if harness == "grok" {
		tool = grokTool(call.Tool)
	}
	// Defer the lookup until after STOP and the lock.
	var thread, invalid string
	check := startChecker{thread: func(id string) (string, string, error) {
		thread = id
		return "", "", nil
	}}
	starts := []workStart{{Problem: "invalid input"}}
	if known && err == nil && json.Valid(raw) {
		switch {
		case tool == "t3_thread_configure" && truthy(call.Args["modelSelection"]):
			invalid = "Cannot change plan, model or effort. Start a new job with a JOB line."
		case tool == "t3_queue" && call.Args["action"] == "edit":
			invalid = "Do not edit a queued message. Cancel it and send a new one."
		case tool == "schedule_task" || tool == "run_scheduled_task_now":
			invalid = "Scheduled starts are unsupported in route mode. Ask the owner."
		case tool == "t3_thread_launch" && truthy(call.Args["reviewPullRequest"]) && !truthy(call.Args["message"]):
			invalid = "Provide a message with a review JOB and authors."
		default:
			starts = check.startsOf(call, harness)
		}
		if len(starts) == 0 {
			return startDecision{Allow: true}
		}
		if w := starts[0]; len(starts) == 1 && w.Message && !w.Extra && stopMessage.MatchString(strings.TrimSpace(w.Text)) {
			return startDecision{Allow: true, Kind: "stop"}
		}
	}
	unlock, err := routeLock()
	if err != nil {
		return startDecision{Target: "unknown", Reason: "Cannot lock the start log."}
	}
	defer unlock()
	if thread != "" && starts[0].Problem == "" {
		w := &starts[0]
		w.Selection, w.Provider, w.Pool, err = threadTarget(thread)
		if err != nil {
			invalid = "Cannot find that thread."
		}
	}
	now := time.Now().UTC()
	callerThread := strings.TrimSpace(os.Getenv("T3CODE_THREAD_ID"))
	a, loadErr := loadActivity(now, targetName(provider, poolOf(provider, call.Model)), thread, callerThread)
	cfg, err := loadSettings()
	if err != nil {
		return startDecision{Target: "unknown", Reason: "Cannot read quota settings. Ask the owner to run doctor."}
	}
	key := callKey(harness, tool, call)
	if key != "" {
		// Expiry or a settings change invalidates even a recent duplicate answer.
		for plan, end := range cfg.Expires {
			if !now.Before(end) {
				delete(cfg.Expires, plan)
			}
		}
		key = threadKey(key, cfg.hash())
	}
	if d := a.answered(key, now); d != nil && loadErr == nil {
		if d.Allow && a.callerSettled != settledActive {
			for _, w := range starts {
				if reason := a.settledRefusal(w, call, tool); reason != "" {
					target := cmp.Or(targetName(w.Provider, w.Pool), "unknown")
					return startDecision{Target: target, Reason: reason}
				}
			}
		}
		return *d
	}
	a.quota, err = routeQuota(now, true)
	if loadErr == nil && err == nil {
		a.countRecentStarts()
	}
	result := startDecision{Allow: true}
	events := make([]routeEvent, len(starts))
	for i, w := range starts {
		e := &events[i]
		e.Tool, e.Kind, e.Risk = harness, "invalid", "unknown"
		w.Several = len(starts) > 1
		switch {
		case !result.Allow:
			e.Reason = "Earlier start refused in this call."
		case invalid != "":
			e.Reason = invalid
		case loadErr != nil:
			e.Reason = "Check the T3 database schema, log and clock."
		case err != nil:
			e.Reason = "Cannot read quota data. Please try again."
		default:
			a.decide(w, call, tool, thread, now, e)
		}
		if !e.Allowed && result.Allow {
			result = startDecision{Target: cmp.Or(e.Used, "unknown"), Reason: e.Reason}
		}
	}
	for i := range events {
		if !result.Allow && events[i].Allowed {
			events[i].Allowed, events[i].Override = false, false
			events[i].Reason = "Batch refused. No slot reserved."
		}
		events[i].Time = time.Now().UTC()
	}
	if result.Allow {
		result.Note = a.note
	}
	if key != "" {
		events[0].Call, events[0].Answer = key, &result
	}
	if writeEvents(events) != nil {
		return startDecision{Target: "unknown", Reason: "Cannot record the start decision."}
	}
	return result
}

// The hook process exits immediately after this answer, even on a stuck read
// or lock. Never let a panic, a late answer or oversized input mean approval.
func runRouteCheck(harness string, in io.Reader, out io.Writer, timeout time.Duration) int {
	done := make(chan startDecision, 1)
	go func() {
		result := startDecision{Target: "unknown", Reason: "Route check failed."}
		defer func() {
			if recover() != nil {
				result = startDecision{Target: "unknown", Reason: "Route check failed."}
			}
			done <- result
		}()
		raw, err := io.ReadAll(io.LimitReader(in, maxContentLength+1))
		if err != nil || len(raw) > maxContentLength {
			raw = nil
		}
		result = checkRoutes(harness, raw)
	}()
	return routeAnswer(harness, out, timeout, done)
}

func routeAnswer(harness string, out io.Writer, timeout time.Duration, done <-chan startDecision) int {
	var d startDecision
	select {
	case d = <-done:
	case <-time.After(timeout):
		d = startDecision{Target: "unknown", Reason: "Route check timed out. Ask the owner."}
	}
	fields := hookAnswer(harness, d)
	if d.Allow && d.Note != "" && harness == "cursor" {
		fields = append(fields, kv{"agent_message", d.Note})
	}
	answer, err := marshalNoEscape(fields)
	if err != nil || len(answer) == 0 {
		return 1
	}
	fmt.Fprintf(out, "%s\n", answer)
	return 0
}
