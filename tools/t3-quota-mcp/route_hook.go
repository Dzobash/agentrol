package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const routeTimeout = 8 * time.Second

// Read local sources on every decision. The dispatch check can refresh the
// probe cache before this, but neither a preview nor a hook starts vendor CLIs.
func routeQuota(now time.Time) (map[string]targetState, error) {
	var cache cacheState
	data, err := os.ReadFile(filepath.Join(quotaDir(), "snapshots_v1.json"))
	if err == nil {
		if err := json.Unmarshal(data, &cache); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if cache.Snapshots == nil {
		cache.Snapshots = map[string]Snapshot{}
	}
	epoch := float64(now.Unix())
	providers := []string{"claude", "codex", "antigravity", "cursor", "mistral-vibe"}
	refreshProviders(providers, &cache, false, epoch, false)
	report := &Report{GeneratedAt: epochToISO(epoch), Providers: newProviderMap()}
	for _, p := range providers {
		snap := cache.Snapshots[p]
		final := finalizeSnapshot(snap, epoch)
		for _, w := range snap.Windows {
			if w.ObservedEpoch != nil && *w.ObservedEpoch > epoch+skew.Seconds() {
				for i := range final.Windows {
					if windowPool(final.Windows[i]) == windowPool(w) {
						final.Windows[i].age = nil
					}
				}
			}
		}
		report.Providers.Set(p, final)
	}
	check := startChecker{collect: func([]string) (*Report, error) { return report, nil }}
	return check.states(providers)
}

type threadInfo struct {
	selection map[string]any
	active    bool
}

func (t *threadInfo) lookup(id string) (string, string, error) {
	db, err := openT3State()
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	var raw string
	err = db.QueryRow(`SELECT json_extract(payload_json,'$.modelSelection'),
		EXISTS(SELECT 1 FROM orchestration_v2_projection_runs WHERE thread_id=? AND completed_at IS NULL)
		FROM orchestration_v2_projection_threads WHERE thread_id=?`, id, id).Scan(&raw, &t.active)
	if err != nil {
		return "", "", errors.New("unknown thread")
	}
	t.selection = looseMap(raw)
	p, model := providerAndModel(t.selection, t.selection["providerInstanceId"])
	return p, model, nil
}

func matchSelection(sel map[string]any, r routeOption) bool {
	provider := strOrEmpty(firstTruthy(sel, "providerInstanceId", "instanceId"))
	if provider != r.Provider || sel["model"] != r.Model {
		return false
	}
	for _, k := range []string{"providerInstanceId", "instanceId"} {
		if sel[k] != nil && sel[k] != provider {
			return false
		}
	}
	opts, ok := asMap(sel["options"])
	if !ok || opts[r.Option] != r.Effort {
		return false
	}
	for _, model := range policy.Models {
		if model.Option != r.Option && opts[model.Option] != nil {
			return false
		}
	}
	return true
}

func (s routeState) message(w workStart, active bool, e *routeEvent) {
	e.Kind = "message"
	if followUpLine.MatchString(w.Text) {
		e.Kind = "follow-up"
	} else if !active {
		e.Reason = "Idle thread. Use FOLLOW-UP: <existing task> for a report or continuation. " + jobHelp()
		return
	}
	low := s.quota[e.Used].state == "low"
	if w.Provider == "antigravity" && w.Pool == "" {
		for _, pool := range knownPools[w.Provider] {
			low = low || s.quota[targetName(w.Provider, pool)].state == "low"
		}
	}
	if low {
		open := false
		for _, plan := range takeoverTargets {
			open = open || s.quota[plan].state == "ok"
		}
		if open || e.Kind != "follow-up" {
			e.Reason = "Too little quota. Use another eligible plan or wait."
			return
		}
	}
	e.Allowed, e.Reason = true, "Existing work. No new route."
}

func (s *routeState) decideStart(w workStart, thread threadInfo, tool string, j job, e *routeEvent) {
	if w.Problem != "" || w.Provider == "" {
		e.Reason = "Unknown target or invalid call. " + jobHelp()
		if w.Problem == otherMachine {
			e.Reason = otherMachine
		}
		return
	}
	if w.Message && !strings.HasPrefix(w.Text, "JOB:") && tool != "followup_task" && tool != "t3_queue" {
		s.message(w, thread.active || ownMessageTools[tool], e)
		return
	}
	if j.kind == "" {
		e.Reason = jobHelp()
		return
	}
	if tool != "delegate_task" && tool != "create_threads" && tool != "t3_thread_launch" &&
		tool != "t3_thread_send" && tool != "t3_thread_send_attachments" {
		e.Reason = "Cannot verify the model, effort or number of starts. Use delegate_task with an explicit target."
		return
	}
	var err error
	e.Evidence, err = reviewEvidence(&j)
	if err != nil {
		e.Reason = err.Error()
		return
	}
	e.Risk = j.risk
	if thread.selection != nil {
		w.Selection, e.Existing = thread.selection, true
	}
	c := chooseRoute(j, *s)
	e.Chosen, e.Reason = c.Plan, c.refusal()
	for _, r := range c.Routes {
		if e.Used == c.Plan && matchSelection(w.Selection, r) {
			e.Model, e.Allowed, e.Reason, e.Override = r.Model, true, c.Reason, c.UsedKey
			if j.kind == "opinion" {
				e.Seat = j.seat
			}
			s.occupy(c.Plan, e.Seat)
			s.started[c.Plan]++
			if c.UsedKey {
				s.override = ""
			}
			return
		}
	}
}

func denyRoute(why string) startDecision {
	return startDecision{Kind: "start", Target: "unknown", Reason: why}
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
	provider, known := hookHarnesses[harness]
	if !known {
		harness = "unknown"
	}
	// Classify without I/O. STOP must work even when SQLite or the log is stuck.
	var threadID string
	check := startChecker{thread: func(id string) (string, string, error) {
		threadID = id
		return "", "", nil
	}, scheduled: func(string) (string, string, error) {
		return "", "", errors.New("no verifiable scheduled job")
	}}
	var starts []workStart
	if known && err == nil && json.Valid(raw) {
		starts = check.startsOf(call, harness)
		if len(starts) == 0 {
			return startDecision{Allow: true}
		}
		if w := starts[0]; len(starts) == 1 && w.Message && !w.Extra && stopMessage.MatchString(strings.TrimSpace(w.Text)) {
			return startDecision{Allow: true, Kind: "stop"}
		}
	}
	if len(starts) == 0 {
		starts = []workStart{{Problem: "invalid input"}}
	}
	unlock, err := routeLock()
	if err != nil {
		return denyRoute("Cannot lock the start log.")
	}
	defer unlock()
	var thread threadInfo
	if threadID != "" {
		check.thread = thread.lookup
		starts = check.startsOf(call, harness)
	}
	now := time.Now().UTC()
	own := targetName(provider, poolOf(provider, call.Model))
	a, loadErr := loadActivity(now, own)
	a.quota, err = routeQuota(now)
	tool := shortToolName(call.Tool)
	if harness == "grok" {
		tool = grokTool(call.Tool)
	}
	// These delivery modes can start another turn even on a busy thread.
	if call.Args["mode"] == "queue" || call.Args["mode"] == "restart" || truthy(call.Args["outputSchema"]) {
		thread.active = false
	}
	review := tool == "delegate_task" && call.Args["role"] == "review" ||
		tool == "t3_thread_launch" && truthy(call.Args["reviewPullRequest"])
	result := startDecision{Allow: true}
	var events []routeEvent
	for _, w := range starts {
		e := routeEvent{Time: now, Tool: harness, Kind: "invalid", Risk: "unknown"}
		j, parseErr := parseJob(w.Text)
		if parseErr == nil {
			e.Kind, e.Risk = j.kind, j.risk
		}
		e.Used = targetName(w.Provider, w.Pool)
		if policy.Limits[e.Used] == 0 {
			e.Used = "unknown"
		}
		switch {
		case !result.Allow:
			e.Reason = "Earlier start refused in this call."
		case loadErr != nil:
			e.Reason = loadErr.Error()
		case err != nil:
			e.Reason = "Cannot read quota data."
		case review && !j.review():
			e.Reason = "A review needs a review kind and authors. " + jobHelp()
		default:
			a.decideStart(w, thread, tool, j, &e)
		}
		if !e.Allowed && result.Allow {
			result = denyRoute(e.Reason)
			if e.Used != "" {
				result.Target = e.Used
			}
		}
		events = append(events, e)
	}
	for i := range events {
		if !result.Allow && events[i].Allowed {
			events[i].Allowed, events[i].Override = false, false
			events[i].Reason = "Batch refused. No slot reserved."
		}
		events[i].Time = time.Now().UTC()
	}
	if writeEvents(events) != nil {
		return denyRoute("Cannot record the start decision.")
	}
	return result
}

// The hook process exits immediately after this answer, even on a stuck read
// or lock. Never let a panic, a late answer or oversized input mean approval.
func runRouteCheck(harness string, in io.Reader, out io.Writer, timeout time.Duration) int {
	done := make(chan startDecision, 1)
	go func() {
		result := denyRoute("Route check failed.")
		defer func() {
			if recover() != nil {
				result = denyRoute("Route check failed.")
				logFailure(harness, result)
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

// Best effort only. A timeout can itself be caused by an unavailable log.
func logFailure(harness string, d startDecision) {
	if hookHarnesses[harness] == "" {
		harness = "unknown"
	}
	_ = writeEvents([]routeEvent{{Time: time.Now().UTC(), Tool: harness, Kind: "invalid", Risk: "unknown", Reason: d.Reason}})
}

func routeAnswer(harness string, out io.Writer, timeout time.Duration, done <-chan startDecision) int {
	var d startDecision
	select {
	case d = <-done:
	case <-time.After(timeout):
		d = denyRoute("Route check timed out. Ask the owner.")
		logged := make(chan struct{})
		go func() {
			logFailure(harness, d)
			close(logged)
		}()
		select {
		case <-logged:
		case <-time.After(100 * time.Millisecond):
		}
	}
	answer, _ := marshalNoEscape(hookAnswer(harness, d))
	fmt.Fprintf(out, "%s\n", answer)
	return 0
}
