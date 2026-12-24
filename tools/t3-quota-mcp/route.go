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
}

type routingPolicy struct {
	MinPace, OwnPace, OwnLead, OwnSession, Band float64
	Overflow, NoSecurity                        []string
	Refresh                                     map[string]string
	Limits                                      map[string]int
	Models                                      map[string]routeModel
	Rows                                        map[string]struct{ Routes []string }
}

var policy = func() routingPolicy {
	var p routingPolicy
	if json.Unmarshal(policyJSON, &p) != nil {
		return routingPolicy{} // no valid jobs
	}
	return p
}()

type job struct {
	kind, risk, seat, base, head string
	authors                      []string
}

func (j job) review() bool {
	return slices.Contains([]string{"review", "hard-review", "second", "council-core", "council-extra"}, j.kind)
}

// authored jobs exclude the makers of what they check. For security-verify those did the search.
func (j job) authored() bool { return j.review() || j.kind == "security-verify" }

func (j job) council() bool { return strings.HasPrefix(j.kind, "council-") || j.kind == "opinion" }

var commitID = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

func jobHelp() string {
	return "First line: JOB: <kind>; risk=<low|normal|high|critical|security>[; authors=<maker,...|none>][; base=<sha>; head=<sha>][; seat=<route>]. " +
		"Reviews and security-verify need authors, councils need seat. Kinds: " + strings.Join(slices.Sorted(maps.Keys(policy.Rows)), ", ") +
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
		if !ok || v == "" || values[k] != "" || !slices.Contains([]string{"risk", "authors", "base", "head", "seat"}, k) {
			return job{}, bad
		}
		values[k] = v
	}
	j := job{kind: kind, risk: values["risk"], seat: values["seat"], base: values["base"], head: values["head"]}
	if !slices.Contains([]string{"low", "normal", "high", "critical", "security"}, j.risk) {
		return job{}, bad
	}
	if j.council() != (j.seat != "") || j.council() && !slices.ContainsFunc(policy.Rows[kind].Routes, func(r string) bool {
		return strings.HasPrefix(r, j.seat+"@")
	}) {
		return job{}, bad
	}
	if j.authored() != (values["authors"] != "") || (j.base != "" || j.head != "") &&
		(!j.review() || !commitID.MatchString(j.base) || !commitID.MatchString(j.head)) {
		return job{}, bad
	}
	if j.authored() && values["authors"] != "none" {
		for _, author := range strings.Split(values["authors"], ",") {
			before := len(j.authors)
			for _, m := range policy.Models {
				if strings.EqualFold(m.Maker, strings.TrimSpace(author)) {
					j.authors = append(j.authors, m.Maker)
					break
				}
			}
			if len(j.authors) == before {
				return job{}, bad
			}
		}
	}
	return j, nil
}

type routeState struct {
	quota            map[string]targetState
	running, started map[string]int
	own, override    string
}

type routeOption struct {
	Provider string `json:"providerInstanceId"`
	Model    string `json:"model"`
	Option   string `json:"option"`
	Effort   string `json:"effort"`
}

type choice struct {
	sameMaker bool
	notice    string

	Health  obj           `json:"route_health,omitempty"`
	Plan    string        `json:"plan,omitempty"`
	Routes  []routeOption `json:"routes,omitempty"`
	Reason  string        `json:"reason"`
	Free    string        `json:"eligible_again_at,omitempty"`
	UsedKey bool          `json:"override,omitempty"`
}

func (c choice) refusal(tool string) string {
	if len(c.Routes) == 0 {
		return c.Reason
	}
	r := c.Routes[0]
	key := "providerInstanceId"
	if tool == "t3_thread_launch" {
		key = "instanceId"
	}
	return fmt.Sprintf("Use %s=%s model=%s options.%s=%s. %s", key, r.Provider, r.Model, r.Option, r.Effort, c.Reason)
}

func (s routeState) isOwn(plan string) bool {
	return plan == s.own || strings.HasPrefix(plan, s.own+":")
}

func (s routeState) full(plan string, j job) bool {
	n := s.running[plan]
	if j.kind == "opinion" && plan == "mistral-vibe" {
		return n >= 3
	}
	return n >= policy.Limits[plan]
}

// row returns the row that the kind and the risk select.
func (j job) row() string {
	if j.hard() && (j.kind == "review" || j.kind == "lead") {
		return "hard-" + j.kind
	}
	return j.kind
}

func (j job) hard() bool { return j.risk == "high" || j.risk == "critical" || j.risk == "security" }

// fits says whether the job may use a model at all, whatever the quota.
func (j job) fits(name string) bool {
	return !(j.kind == "build" && j.hard()) &&
		!(j.council() && j.seat != name && name != "hosted-opus") &&
		!(j.risk == "security" && slices.Contains(policy.NoSecurity, name)) &&
		!(!j.council() && slices.Contains(j.authors, policy.Models[name].Maker))
}

func chooseRoute(j job, s routeState) choice {
	c := pickRoute(j, s)
	if strings.HasPrefix(j.kind, "security-") {
		// Only named, never checked: a project without the guide can still start the job (ADR 0012).
		const guide = " Guide: .agents/skills/security-check/SKILL.md."
		c.Reason += guide
		c.notice += guide
	}
	return c
}

func pickRoute(j job, s routeState) choice {
	if policy.Limits[s.own] == 0 && s.own != "muse" && s.own != "antigravity" {
		names := append(slices.Sorted(maps.Keys(policy.Limits)), "antigravity", "muse")
		return choice{Reason: "Unknown caller. Use one of " + strings.Join(names, ", ") + "."}
	}
	kind := j.row()
	if kind == "build" && j.hard() {
		return choice{Reason: "Use hard-lead for a high-risk, critical or security build."}
	}
	routes := policy.Rows[kind].Routes
	if kind == "council-core" && j.seat == "opus" && !j.hard() && s.quota["claude"].state != "ok" {
		routes = []string{"opus@high", "hosted-opus@high"}
	}
	if kind == "opinion" && slices.Contains(policy.Rows["council-core"].Routes, j.seat+"@high") {
		routes = append(slices.Clone(routes), j.seat+"@high")
	}
	type candidate struct {
		plan  string
		route routeOption
		group int
		pace  float64
		roomy bool // more than OwnSession of the 5-hour window is left
	}
	own := s.isOwn
	var candidates, overflow []candidate
	var blocked, skipped, skippedOverflow []string
	var free, first, fullIndependent string
	var earliest float64
	for _, r := range routes {
		name, effort, _ := strings.Cut(r, "@")
		model := policy.Models[name]
		plan := model.Plan
		if !j.fits(name) {
			continue
		}
		q := s.quota[plan]
		if q.state != "ok" && q.state != "low" {
			if slices.Contains(policy.Overflow, name) {
				skippedOverflow = append(skippedOverflow, plan)
			} else if !slices.Contains(skipped, plan) {
				skipped = append(skipped, plan)
			}
			continue
		}
		if q.state == "low" || s.full(plan, j) {
			reason := "low"
			if q.state == "ok" {
				reason, fullIndependent = "full", plan
			} else if reset := q.target.EligibleAgainAt; reset != nil {
				if ts, ok := parseTimestamp(*reset); ok && (free == "" || ts < earliest) {
					first, free, earliest = plan, epochToISO(ts), ts
				}
			}
			label := plan + " " + reason + "."
			if !slices.Contains(blocked, label) {
				blocked = append(blocked, label)
			}
			continue
		}
		c := candidate{plan: plan, route: routeOption{model.Provider, model.Model, model.Option, effort}}
		if q.target.WeeklyPace != nil {
			c.pace = float64(*q.target.WeeklyPace)
		}
		session := q.target.SessionPercent
		c.roomy = session == nil || float64(*session) > policy.OwnSession
		if slices.Contains(policy.Overflow, name) {
			overflow = append(overflow, c)
		} else {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		candidates = overflow
		for _, plan := range skippedOverflow {
			if !slices.Contains(skipped, plan) {
				skipped = append(skipped, plan)
			}
		}
	}
	var notice string
	for _, plan := range skipped {
		notice += " Skipped " + plan + " — " + quotaHint(plan, s.quota[plan].state) + "."
	}
	if len(candidates) == 0 && j.review() && !j.council() && len(j.authors) > 0 {
		// Only confirmed low quota can rule out an in-scope independent plan (ADR 0011).
		if fullIndependent != "" {
			return choice{Reason: fullIndependent + " is full. Wait for a slot from an independent maker." + notice}
		}
		if notice != "" {
			return choice{Free: free, Reason: "Check independent plans first." + notice}
		}
		j.authors = nil
		c := chooseRoute(j, s)
		if c.Plan != "" {
			c.sameMaker = true
			c.Reason += " Same-maker exception: use a new thread with no history. Name this exception and why in the review and PR."
		}
		return c
	}
	if len(candidates) == 0 && notice == "" && len(blocked) == 0 {
		next := "Ask the owner."
		if j.council() {
			next = "Leave out this council seat."
		}
		return choice{Reason: "No route in this row fits the authors and the risk. " + next}
	}
	if len(candidates) == 0 {
		why := strings.Join(append([]string{"No eligible route." + notice}, blocked...), " ") + " "
		if free == "" {
			return choice{Reason: why + "Next free time unknown. Wait for a slot or fresh quota data."}
		}
		return choice{Free: free, Reason: why + "First known reset: " + first + " at " + free + "."}
	}
	other, others := 0.0, false // the best other plan that is not below MinPace
	for _, c := range candidates {
		if !own(c.plan) && c.pace >= policy.MinPace && (!others || c.pace > other) {
			other, others = c.pace, true
		}
	}
	group, best := 4, 0.0
	for i := range candidates {
		c := &candidates[i]
		switch {
		case c.pace < policy.MinPace:
			c.group = 3
		case own(c.plan) && !(c.roomy && (c.pace > policy.OwnPace || others && round1(c.pace-other) > policy.OwnLead)): // ADR 0013
			c.group = 2
		default:
			c.group = 1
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
		if c.group == group && round1(best-c.pace) <= policy.Band &&
			(pick.plan == "" || s.started[c.plan] < s.started[pick.plan]) {
			pick = c
		}
	}
	answer := choice{Plan: pick.plan, UsedKey: pick.plan == s.override}
	for _, c := range candidates {
		if c.plan == pick.plan {
			answer.Routes = append(answer.Routes, c.route)
		}
	}
	answer.Reason = fmt.Sprintf("%s wins group %d at pace %+.1f with %d threads in 7 days.", pick.plan, group, pick.pace, s.started[pick.plan])
	if j.council() {
		answer.Reason = "Council seat " + j.seat + " on " + pick.plan + "."
	}
	if answer.UsedKey {
		answer.Reason = "Owner override on " + pick.plan + "."
	}
	answer.notice = notice
	answer.Reason += notice
	return answer
}
