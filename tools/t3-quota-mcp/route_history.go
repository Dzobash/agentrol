package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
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

const (
	reservation = 3 * time.Minute
	history     = 7 * 24 * time.Hour
	keyLife     = 15 * time.Minute
	skew        = time.Minute
	repeatLife  = 30 * time.Second
)

// Only enumerated values and locally generated reasons belong here.
type routeEvent struct {
	Time     time.Time `json:"time"`
	Tool     string    `json:"agent_tool"`
	Kind     string    `json:"kind"`
	Risk     string    `json:"risk"`
	Chosen   string    `json:"chosen"`
	Used     string    `json:"used"`
	Model    string    `json:"model,omitempty"`
	Effort   string    `json:"effort,omitempty"`
	Allowed  bool      `json:"allowed"`
	Reason   string    `json:"reason"`
	Evidence string    `json:"authors,omitempty"`
	Override bool      `json:"override,omitempty"`
	Ticket   int       `json:"ticket,omitempty"`
	Thread   string    `json:"thread,omitempty"`
	Build    string    `json:"build"`
	Policy   string    `json:"policy"`

	// Only on the first event of a call that callKey can tell apart.
	Call   string         `json:"call,omitempty"`
	Answer *startDecision `json:"answer,omitempty"`
}

func routeLog() string {
	return filepath.Join(quotaDir(), "routes.log")
}

func writeEvents(events []routeEvent) error {
	var buf bytes.Buffer
	for _, event := range events {
		event.Build, event.Policy = runningBuild, policyID
		if err := json.NewEncoder(&buf).Encode(event); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(routeLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(buf.Bytes())
	return errors.Join(err, f.Close())
}

type activity struct {
	routeState
	events      []routeEvent
	skipped     int
	skippedRuns int
	count       map[string]int
	holds       map[string]bool // threadKey of every thread that holds a slot, running or queued
	last        string          // plan of the thread's latest run
	working     string          // plan of its turn that is running right now
	note        string
}

// Count first runs per (thread, plan), and keep open runs only until a
// subsequent completion in the same thread. Never compare timestamp strings.
func loadActivity(now time.Time, own, thread string) (activity, error) {
	a := activity{count: map[string]int{}, holds: map[string]bool{}}
	a.own, a.started, a.running = own, map[string]int{}, map[string]int{}
	db, err := openT3State()
	if err != nil {
		return a, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT coalesce(r.thread_id,''), r.requested_at, r.completed_at IS NULL,
		lower(coalesce(r.status,'')), coalesce(nullif(r.provider_instance_id,''),nullif(r.provider,''),
		nullif(t.provider_instance_id,''),t.default_provider,''),
		CASE WHEN json_valid(coalesce(r.payload_json,'{}')) AND json_valid(coalesce(t.payload_json,'{}'))
		THEN coalesce(json_extract(r.payload_json,'$.modelSelection.model'),json_extract(t.payload_json,'$.modelSelection.model'),'') END
		FROM orchestration_v2_projection_runs r LEFT JOIN orchestration_v2_projection_threads t USING(thread_id)`)
	if err != nil {
		return a, err
	}
	defer rows.Close()
	first, open := map[[2]string]float64{}, map[[2]string]float64{}
	finished := map[string]float64{}
	var latest, turn float64
	var working string
	for rows.Next() {
		var id, status, provider string
		var model *string
		var raw any
		var pending bool
		if err := rows.Scan(&id, &raw, &pending, &status, &provider, &model); err != nil {
			return a, err
		}
		at, ok := parseTimestamp(raw)
		if strings.TrimSpace(id) == "" || model == nil || !ok || at <= 0 || at > float64(now.UnixNano())/1e9 {
			a.skippedRuns++
			continue
		}
		provider = normalizeProviderName(provider)
		plan := targetName(provider, poolOf(provider, *model))
		key := [2]string{id, plan}
		if first[key] == 0 || at < first[key] {
			first[key] = at
		}
		if id == thread && at >= latest {
			latest, a.last = at, plan
		}
		a.count[threadKey(id, plan)]++
		// Cancelling a queued message does not finish the run ahead of it.
		if status == "completed" {
			finished[id] = max(finished[id], at)
		} else if pending && at > float64(now.Add(-24*time.Hour).Unix()) &&
			!slices.Contains([]string{"failed", "cancelled", "canceled", "interrupted", "rolled_back", "stopped", "superseded"}, status) {
			open[key] = max(open[key], at)
			if id == thread && status == "running" && at >= turn { // A queued or unknown run cannot receive a message.
				turn, working = at, plan
			}
		}
	}
	for pair, at := range first {
		a.count[pair[1]]++
		if at >= float64(now.Add(-history).UnixNano())/1e9 {
			a.started[pair[1]]++
		}
	}
	for pair, at := range open {
		if at >= finished[pair[0]] {
			a.running[pair[1]]++
			a.holds[threadKey(pair[0], pair[1])] = true
		}
	}
	if turn >= finished[thread] {
		a.working = working
	}
	for plan := range policy.Limits {
		if strings.HasPrefix(plan, "antigravity:") {
			a.running[plan] += a.running["antigravity"]
		}
		if a.isOwn(plan) {
			a.running[plan] = max(1, a.running[plan])
		}
	}
	if err := rows.Err(); err != nil {
		return a, err
	}
	err = a.readLog(now)
	return a, err
}

// A new thread has no ID yet. Reserve the next first run on its plan.
// For a send, reserve the next run of that thread only, without logging its ID.
func threadKey(id, plan string) string {
	if id == "" {
		return plan
	}
	return fmt.Sprintf("%.12x", sha256.Sum256([]byte(id+"\x00"+plan)))
}

// callKey is the same for every hook entry that sees the same tool call. Without both IDs it is
// empty, because two starts with the same text can be two real starts. Cursor documents them as
// tool_use_id and conversation_id: https://cursor.com/docs/hooks#pretooluse and #common-schema
func callKey(harness, tool string, c hookCall) string {
	args, err := json.Marshal(c.Args)
	if c.ID == "" || c.Chat == "" || err != nil {
		return ""
	}
	return threadKey(c.ID, c.Chat+"\x00"+harness+"\x00"+tool+"\x00"+string(args))
}

// answered returns the decision that another hook entry already got for this very call. Cursor
// runs its own entry and Claude's (ADR 0013). Each of them asks here, so neither relies on the other.
func (a *activity) answered(key string, now time.Time) *startDecision {
	for _, e := range a.events {
		if key != "" && e.Call == key && e.Answer != nil && now.Sub(e.Time) < repeatLife {
			return e.Answer
		}
	}
	return nil
}

// forThread is the state for a job in this thread, whose own slot is free for it.
func (a *activity) forThread(key, plan string) routeState {
	s := a.routeState
	if a.holds[key] {
		s.running = maps.Clone(s.running)
		s.running[plan]--
		if s.isOwn(plan) {
			s.running[plan] = max(1, s.running[plan])
		}
	}
	return s
}

func (a *activity) book(e routeEvent) {
	if !a.holds[e.Thread] {
		a.running[e.Used]++
	}
	if e.Thread != e.Used { // Without a thread ID, each booking is another thread.
		a.holds[e.Thread] = true
	}
	if a.count[e.Thread] == 0 || e.Thread == e.Used {
		a.started[e.Used]++
	}
	a.count[e.Thread]++
}

func (a *activity) readLog(now time.Time) error {
	file, err := os.Open(routeLog())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 65536)
	for {
		line, long, err := reader.ReadLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var e routeEvent
		if long || json.Unmarshal(line, &e) != nil || e.Time.IsZero() || e.Time.After(now) {
			for long {
				_, long, _ = reader.ReadLine()
			}
			a.skipped++
			continue
		}
		age := now.Sub(e.Time)
		if age <= history {
			a.events = append(a.events, e)
		}
		if e.Kind == "override" && age < keyLife {
			a.override = e.Used
		} else if e.Allowed && e.Override {
			a.override = ""
		}
		if e.Allowed && age < reservation && e.Ticket > a.count[e.Thread] {
			a.book(e)
		}
	}
}
