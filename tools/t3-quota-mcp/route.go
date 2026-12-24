package main

// ADR 0011. Nothing in the chooser reads the clock, the database or the log.
import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

//go:embed routes.json
var policyJSON []byte

type routeModel struct {
	Provider, Model, Maker, Option, Plan, Trailer string
	Efforts                                       []string
	PublicOnly                                    bool
}

type routingPolicy struct {
	MinPace, OwnPace, OwnSession, Band float64
	Overflow                           string
	Limits                             map[string]int
	Models                             map[string]routeModel
	Rows                               map[string]struct{ Routes []string }
}

var policy = func() routingPolicy {
	var p routingPolicy
	if json.Unmarshal(policyJSON, &p) != nil {
		return routingPolicy{} // no valid jobs
	}
	return p
}()

type job struct {
	kind, risk, scope, seat, base, head string
	authors                             []string
}

func (j job) review() bool {
	return slices.Contains([]string{"review", "hard-review", "second", "council-core", "council-extra"}, j.kind)
}

func (j job) council() bool { return strings.HasPrefix(j.kind, "council-") || j.kind == "opinion" }

var commitID = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

func jobHelp() string {
	return "First line: JOB: <kind>; risk=<low|normal|high|critical|security>[; authors=<maker,...>][; base=<sha>; head=<sha>][; scope=public|approved:<route>][; seat=<route>]. " +
		"Reviews need authors, councils need seat. Kinds: " + strings.Join(slices.Sorted(maps.Keys(policy.Rows)), ", ") +
		". For example: JOB: review; risk=normal; authors=Anthropic"
}

func parseJob(text string) (job, error) {
	line, _, _ := strings.Cut(text, "\n")
	fields := strings.Split(strings.TrimSuffix(line, "\r"), ";")
	kind, ok := strings.CutPrefix(fields[0], "JOB: ")
	bad := errors.New(jobHelp())
	if !ok || len(policy.Rows[kind].Routes) == 0 {
		return job{}, bad
	}
	values := map[string]string{}
	for _, part := range fields[1:] {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || v == "" || values[k] != "" || !slices.Contains([]string{"risk", "authors", "base", "head", "scope", "seat"}, k) {
			return job{}, bad
		}
		values[k] = v
	}
	j := job{kind: kind, risk: values["risk"], scope: values["scope"], seat: values["seat"], base: values["base"], head: values["head"]}
	if !slices.Contains([]string{"low", "normal", "high", "critical", "security"}, j.risk) {
		return job{}, bad
	}
	if j.scope != "" && j.scope != "public" {
		r, ok := strings.CutPrefix(j.scope, "approved:")
		if !ok || !policy.Models[r].PublicOnly {
			return job{}, bad
		}
	}
	if j.council() != (j.seat != "") || j.council() && !slices.ContainsFunc(policy.Rows[kind].Routes, func(r string) bool {
		return strings.HasPrefix(r, j.seat+"@")
	}) {
		return job{}, bad
	}
	if j.review() != (values["authors"] != "") {
		return job{}, bad
	}
	if j.review() {
		for _, author := range strings.Split(values["authors"], ",") {
			maker := ""
			for _, model := range policy.Models {
				if strings.EqualFold(model.Maker, strings.TrimSpace(author)) {
					maker = model.Maker
				}
			}
			if maker == "" {
				return job{}, bad
			}
			j.authors = append(j.authors, maker)
		}
	}
	if j.base != "" || j.head != "" {
		if !j.review() || !commitID.MatchString(j.base) || !commitID.MatchString(j.head) {
			return job{}, bad
		}
	}
	return j, nil
}

type routeState struct {
	quota            map[string]targetState
	running, started map[string]int
	opinions         map[string]bool // Vibe seats positively identified as active
	own, override    string
}

type routeOption struct {
	Provider string `json:"providerInstanceId"`
	Model    string `json:"model"`
	Option   string `json:"option"`
	Effort   string `json:"effort"`
}

type choice struct {
	Plan    string        `json:"plan,omitempty"`
	Routes  []routeOption `json:"routes,omitempty"`
	Reason  string        `json:"reason"`
	Free    string        `json:"eligible_again_at,omitempty"`
	UsedKey bool          `json:"override,omitempty"`
}

func (c choice) refusal() string {
	if len(c.Routes) == 0 {
		return c.Reason
	}
	r := c.Routes[0]
	return fmt.Sprintf("%s Use providerInstanceId=%s model=%s options.%s=%s.", c.Reason, r.Provider, r.Model, r.Option, r.Effort)
}

func (s routeState) full(plan string, j job) bool {
	n := s.running[plan]
	if j.kind == "opinion" && plan == "mistral-vibe" && n == len(s.opinions) && !s.opinions[j.seat] {
		return n >= 3
	}
	return n >= policy.Limits[plan]
}

func chooseRoute(j job, s routeState) choice {
	kind := j.kind
	hard := j.risk == "high" || j.risk == "critical" || j.risk == "security"
	if hard {
		switch kind {
		case "review":
			kind = "hard-review"
		case "lead":
			kind = "hard-lead"
		case "hard-lead", "hard-review", "second", "council-core", "council-extra":
		default:
			return choice{Reason: "High-risk work needs hard-lead or hard-review. Use second for a second opinion."}
		}
	}
	if policy.Limits[s.own] == 0 && s.own != "muse" {
		return choice{Reason: "Unknown caller plan. Name the exact pool."}
	}
	routes := policy.Rows[kind].Routes
	if kind == "council-core" && j.seat == "opus" && !hard && s.quota["claude"].state != "ok" {
		routes = []string{"hosted-opus@high"}
	}
	type candidate struct {
		plan   string
		route  routeOption
		group  int
		pace   float64
		backup bool
	}
	var candidates []candidate
	var blocked []string
	var free, first string
	var earliest float64
	for _, r := range routes {
		name, effort, _ := strings.Cut(r, "@")
		model := policy.Models[name]
		plan := model.Plan
		if j.council() && j.seat != name && name != "hosted-opus" {
			continue
		}
		if model.PublicOnly && j.scope != "public" && j.scope != "approved:"+name || slices.Contains(j.authors, model.Maker) {
			continue
		}
		q := s.quota[plan]
		if q.state != "ok" || s.full(plan, j) {
			reason := "missing or old data"
			if s.full(plan, j) {
				reason = "full"
			} else if q.state == "low" {
				reason = "low"
				if reset := q.target.EligibleAgainAt; reset != nil {
					if ts, ok := parseTimestamp(*reset); ok && (free == "" || ts < earliest) {
						first, free, earliest = plan, epochToISO(ts), ts
					}
				}
			}
			label := plan + " " + reason
			if !slices.Contains(blocked, label) {
				blocked = append(blocked, label)
			}
			continue
		}
		c := candidate{plan: plan, route: routeOption{model.Provider, model.Model, model.Option, effort}, backup: name == policy.Overflow}
		if q.target.WeeklyPace != nil {
			c.pace = float64(*q.target.WeeklyPace)
		}
		session := q.target.SessionPercent
		if c.pace < policy.MinPace {
			c.group = 3
		} else if plan == s.own && !(c.pace > policy.OwnPace && session != nil && float64(*session) > policy.OwnSession) {
			c.group = 2
		} else {
			c.group = 1
		}
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 {
		why := "No eligible route after maker and data checks. "
		if len(blocked) > 0 {
			why += strings.Join(blocked, ", ") + ". "
		}
		if free == "" {
			return choice{Reason: why + "Next free time unknown. Wait for a slot or fresh quota data."}
		}
		return choice{Free: free, Reason: why + "First known reset: " + first + " at " + free + "."}
	}
	group, best := 4, 0.0
	for _, c := range candidates {
		if c.backup && len(candidates) > 1 {
			continue
		}
		if c.group < group || c.group == group && c.pace > best {
			group, best = c.group, c.pace
		}
	}
	var pick candidate
	for _, c := range candidates {
		if c.plan == s.override {
			pick = c
			break
		}
		if c.group == group && best-c.pace <= policy.Band && (!c.backup || len(candidates) == 1) &&
			(pick.plan == "" || s.started[c.plan] < s.started[pick.plan]) {
			pick = c
		}
	}
	answer := choice{Plan: pick.plan, UsedKey: pick.plan == s.override}
	for _, c := range candidates {
		if c.plan == pick.plan && (!c.backup || len(candidates) == 1 || answer.UsedKey) {
			answer.Routes = append(answer.Routes, c.route)
		}
	}
	answer.Reason = fmt.Sprintf("%s wins group %d at pace %+.1f with %d starts in 7 days.", pick.plan, group, pick.pace, s.started[pick.plan])
	if j.council() {
		answer.Reason = "Council seat " + j.seat + " on " + pick.plan + "."
	}
	if answer.UsedKey {
		answer.Reason = "Owner override on " + pick.plan + "."
	}
	return answer
}
