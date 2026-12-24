package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	reservation = 3 * time.Minute
	history     = 7 * 24 * time.Hour
	keyLife     = 15 * time.Minute
	skew        = time.Minute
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
	Seat     string    `json:"seat,omitempty"`
	Allowed  bool      `json:"allowed"`
	Reason   string    `json:"reason"`
	Evidence string    `json:"authors,omitempty"`
	Override bool      `json:"override,omitempty"`
	Existing bool      `json:"existing,omitempty"`
	Build    string    `json:"build"`
	Policy   string    `json:"policy"`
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

func recentEvents(now time.Time) ([]routeEvent, error) {
	file, err := os.Open(routeLog())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var events []routeEvent
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var e routeEvent
		if json.Unmarshal(scanner.Bytes(), &e) != nil || e.Time.IsZero() || e.Time.After(now.Add(skew)) {
			return nil, errors.New("invalid log or clock")
		}
		if now.Sub(e.Time) <= history {
			events = append(events, e)
		}
	}
	return events, scanner.Err()
}

type t3Run struct {
	at                      time.Time
	plan, model             string
	active, agent, existing bool
}

// Count runs, not provider turns (a single task can make many turns). Only
// project the metadata needed to distinguish new agent threads from owner work.
func readRuns(now time.Time) ([]t3Run, error) {
	db, err := openT3State()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`WITH runs AS (
		SELECT thread_id, requested_at, completed_at, provider_instance_id, provider,
			row_number() OVER (PARTITION BY thread_id ORDER BY requested_at) AS turn
		FROM orchestration_v2_projection_runs)
		SELECT r.requested_at, r.completed_at IS NULL, r.turn > 1,
			coalesce(r.provider_instance_id, r.provider, t.provider_instance_id, t.default_provider, ''),
			coalesce(json_extract(t.payload_json, '$.modelSelection.model'), ''),
			coalesce(json_extract(t.payload_json, '$.createdBy.kind'), json_extract(t.payload_json, '$.createdBy.type'),
				json_extract(t.payload_json, '$.createdBy'), ''),
			json_extract(t.payload_json, '$.parentThreadId') IS NOT NULL
		FROM runs r JOIN orchestration_v2_projection_threads t USING(thread_id)
		WHERE r.completed_at IS NULL OR r.requested_at >= ?
		ORDER BY r.requested_at`, now.Add(-history).Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []t3Run
	for rows.Next() {
		var r t3Run
		var at, provider, creator string
		var child bool
		if err := rows.Scan(&at, &r.active, &r.existing, &provider, &r.model, &creator, &child); err != nil {
			return nil, err
		}
		r.at, err = time.Parse(time.RFC3339Nano, at)
		if err != nil {
			epoch, ok := parseTimestamp(at)
			if !ok {
				return nil, errors.New("invalid run time")
			}
			r.at = time.UnixMilli(int64(epoch * 1000))
		}
		if r.at.After(now.Add(skew)) {
			return nil, errors.New("check clock")
		}
		provider = normalizeProviderName(provider)
		r.plan = targetName(provider, poolOf(provider, r.model))
		creator = strings.ToLower(creator)
		r.agent = !r.existing && creator != "owner" && creator != "user" &&
			(child || creator == "agent" || creator == "mcp" || creator == "subagent")
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

type activity struct {
	routeState
	unseen map[string]int
	events []routeEvent
}

func (s *routeState) occupy(plan, seat string) {
	s.running[plan]++
	if seat != "" && plan == "mistral-vibe" {
		s.opinions[seat] = true
	}
}

func loadActivity(now time.Time, own string) (activity, error) {
	events, err := recentEvents(now)
	if err != nil {
		return activity{}, errors.New("Check the route log and clock.")
	}
	runs, err := readRuns(now)
	if err != nil {
		return activity{}, errors.New("Cannot count starts. Check the T3 database schema and clock.")
	}
	return reconcile(now, events, runs, own), nil
}

// T3 assigns IDs after the hook returns. Pair each approval once, in order,
// with the next matching launch. Keep unmatched approvals as short bookings.
func reconcile(now time.Time, events []routeEvent, runs []t3Run, own string) activity {
	a := activity{events: events, unseen: map[string]int{}}
	a.running, a.started, a.opinions = map[string]int{}, map[string]int{}, map[string]bool{}
	type key struct {
		plan, model string
		existing    bool
	}
	pending := map[key][]routeEvent{}
	for _, e := range events {
		if e.Kind == "override" {
			a.override = ""
			if age := now.Sub(e.Time); age >= 0 && age < keyLife {
				a.override = e.Used
			}
			continue
		}
		if !e.Allowed || e.Kind == "follow-up" || e.Kind == "message" {
			continue
		}
		if e.Override {
			a.override = ""
		}
		a.started[e.Used]++
		k := key{e.Used, e.Model, e.Existing}
		pending[k] = append(pending[k], e)
	}
	for _, r := range runs {
		k := key{r.plan, r.model, r.existing}
		queue := pending[k]
		for len(queue) > 0 && r.at.Sub(queue[0].Time) > reservation {
			queue = queue[1:]
		}
		seat := ""
		if (r.agent || r.existing) && len(queue) > 0 && !r.at.Before(queue[0].Time.Truncate(time.Millisecond)) {
			seat, queue = queue[0].Seat, queue[1:]
		} else if r.agent && now.Sub(r.at) <= history && policy.Limits[r.plan] > 0 {
			a.started[r.plan]++
			a.unseen[r.plan]++
		}
		pending[k] = queue
		if r.active {
			a.occupy(r.plan, seat)
			if r.plan == "antigravity" {
				for _, pool := range knownPools[r.plan] {
					a.occupy(targetName(r.plan, pool), "")
				}
			}
		}
	}
	// The coordinator may be running outside T3. Account for it before
	// adding reservations, which can never stand in for the caller.
	a.own = own
	if own != "" && a.running[own] == 0 {
		a.occupy(own, "")
	}
	for k, queue := range pending {
		for _, e := range queue {
			if now.Sub(e.Time) < reservation {
				a.occupy(k.plan, e.Seat)
			}
		}
	}
	return a
}

func (a activity) warning() string {
	if len(a.unseen) == 0 {
		return ""
	}
	return fmt.Sprintf("Possible missed hook. Agent starts without matching route checks in 7 days by plan: %v. Check hook trust and version.", a.unseen)
}
