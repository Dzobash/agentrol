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
	LowSession                                  float64
	StartPenalty, MaxStartPenalty               float64
	Overflow, NoSecurity                        []string
	LowRiskOnly                                 map[string][]string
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
	kind, risk, seat, base, head, lead string
	authors                            []string
}

func (j job) review() bool {
	return slices.Contains([]string{"review", "hard-review", "second", "council-core", "council-extra"}, j.kind)
}

// authored jobs exclude the makers of what they check. For security-verify those did the search.
func (j job) authored() bool { return j.review() || j.kind == "security-verify" }

func (j job) council() bool { return strings.HasPrefix(j.kind, "council-") || j.kind == "opinion" }

var commitID = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

func jobHelp() string {
	return "First line: JOB: <kind>; risk=<low|normal|high|critical|security>[; authors=<maker,...|none>][; lead=<maker>][; base=<sha>; head=<sha>][; seat=<route>]. " +
		"Reviews and security-verify need authors, councils need seat. Kinds: " + strings.Join(slices.Sorted(maps.Keys(policy.Rows)), ", ") +
		". For example: JOB: review; risk=normal; authors=Anthropic"
}

// noRoute answers for a row that is empty because its owner has no plan for it.
func noRoute(kind string) string {
	next := "Ask the owner."
	if (job{kind: kind}).council() {
		next = "Leave out these council seats."
	}
	return "This setup has no route for " + kind + ". " + next
}

// knownMakers can be authors although this setup has no model of them.
var knownMakers = []string{"Anthropic", "OpenAI", "Google", "Mistral", "Z.ai", "DeepSeek", "xAI"}

func parseJob(text string) (job, error) {
	line, _, _ := strings.Cut(text, "\n")
	fields := strings.Split(strings.TrimSuffix(line, "\r"), ";")
	kind, ok := strings.CutPrefix(fields[0], "JOB: ")
	bad := errors.New(jobHelp())
	row, known := policy.Rows[kind]
	if !ok || !known {
		return job{}, bad
	}
	values := map[string]string{}
	for _, part := range fields[1:] {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || v == "" || values[k] != "" || !slices.Contains([]string{"risk", "authors", "lead", "base", "head", "seat"}, k) {
			return job{}, bad
		}
		values[k] = v
	}
	j := job{kind: kind, risk: values["risk"], seat: values["seat"], base: values["base"], head: values["head"]}
	if !slices.Contains([]string{"low", "normal", "high", "critical", "security"}, j.risk) {
		return job{}, bad
	}
	// The row the risk selects decides: an empty review or lead row does not reject a
	// high-risk review or a critical/security lead whose hard row is populated.
	if len(policy.Rows[j.row()].Routes) == 0 {
		return job{}, errors.New(noRoute(j.row()))
	}
	if j.council() != (j.seat != "") || j.council() && !slices.ContainsFunc(row.Routes, func(r string) bool {
		return strings.HasPrefix(r, j.seat+"@")
	}) {
		return job{}, bad
	}
	if j.authored() != (values["authors"] != "") || (j.base != "" || j.head != "") &&
		(!j.review() || !commitID.MatchString(j.base) || !commitID.MatchString(j.head)) {
		return job{}, bad
	}
	findMaker := func(raw string) string {
		known := slices.Clone(knownMakers)
		for _, m := range policy.Models {
			known = append(known, m.Maker)
		}
		if i := slices.IndexFunc(known, func(maker string) bool { return strings.EqualFold(maker, strings.TrimSpace(raw)) }); i >= 0 {
			return known[i]
		}
		return ""
	}
	if values["lead"] != "" {
		if !j.review() {
			return job{}, bad
		}
		j.lead = findMaker(values["lead"])
		if j.lead == "" {
			return job{}, bad
		}
	}
	if j.authored() && values["authors"] != "none" {
		for _, author := range strings.Split(values["authors"], ",") {
			maker := findMaker(author)
			if maker == "" {
				return job{}, bad
			}
			j.authors = append(j.authors, maker)
		}
	}
	return j, nil
}

type routeState struct {
	quota                          map[string]targetState
	running, started, recentStarts map[string]int
	own, override                  string
}

type routeOption struct {
	Provider string `json:"providerInstanceId"`
	Model    string `json:"model"`
	Option   string `json:"option"`
	Effort   string `json:"effort"`
}

type choice struct {
	sameMaker bool
	newThread bool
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

// ADR 0021: only a known low session reduces the usual limit.
func (s routeState) capped(plan string) bool {
	return s.slotLimit(plan) < policy.Limits[plan]
}

func (s routeState) slotLimit(plan string) int {
	t := s.quota[plan].target
	c, _ := t.limits.capFor(plan)
	if c.Max > 0 && t.SessionPercent != nil && float64(*t.SessionPercent) <= c.Percent {
		return min(c.Max, policy.Limits[plan])
	}
	return policy.Limits[plan]
}

func (s routeState) full(plan string) bool {
	return s.running[plan] >= s.slotLimit(plan)
}

func (s routeState) fullReason(plan string) string {
	reason := plan + " is full."
	if !s.capped(plan) {
		return reason
	}
	target := s.quota[plan].target
	c, _ := target.limits.capFor(plan)
	unit := "slots"
	if c.Max == 1 {
		unit = "slot"
	}
	reason += fmt.Sprintf(" Low 5-hour session (%g%% or less remaining) limits this plan to %d %s.", c.Percent, c.Max, unit)
	for _, w := range target.Windows {
		if w.Kind == "session" && !w.ResetPassed && w.RemainingPercent == *target.SessionPercent && w.ResetsAt != nil {
			return reason + " Session resets at " + *w.ResetsAt + "."
		}
	}
	return reason
}

// row returns the row that the kind and the risk select (ADR 0020).
func (j job) row() string {
	if j.kind == "review" && j.hard() {
		return "hard-review"
	}
	if j.kind == "lead" && (j.risk == "critical" || j.risk == "security") {
		return "hard-lead"
	}
	return j.kind
}

func (j job) hard() bool { return j.risk == "high" || j.risk == "critical" || j.risk == "security" }

// strictReview reports whether this review refuses both the lead's maker and the same-maker exception (ADR 0017).
func (j job) strictReview() bool { return j.hard() || j.kind == "hard-review" }

// makerIn reports whether list holds maker, ignoring case: a customized catalog
// capitalization (such as "openai" for "OpenAI") must not bypass an exclusion.
func makerIn(list []string, maker string) bool {
	return slices.ContainsFunc(list, func(m string) bool { return strings.EqualFold(m, maker) })
}

// fits says whether the job may use a route at all, whatever the quota.
func (j job) fits(route string) bool {
	name, _, _ := strings.Cut(route, "@")
	model, ok := policy.Models[name]
	return ok && !(j.kind == "build" && j.hard()) &&
		!(j.risk != "low" && slices.Contains(policy.LowRiskOnly[j.row()], route)) &&
		!(j.council() && j.seat != name && name != "hosted-opus") &&
		!(j.risk == "security" && slices.Contains(policy.NoSecurity, name)) &&
		!(!j.council() && makerIn(j.authors, model.Maker)) &&
		!(!j.council() && j.strictReview() && j.lead != "" && strings.EqualFold(model.Maker, j.lead))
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
		if j.risk == "high" {
			return choice{Reason: "Use lead or hard-lead for a high-risk build."}
		}
		return choice{Reason: "Use hard-lead for a critical or security build."}
	}
	routes := policy.Rows[kind].Routes
	if len(routes) == 0 {
		return choice{Reason: noRoute(kind)}
	}
	if kind == "council-core" && j.seat == "opus" && !j.hard() && s.quota["claude"].state != "ok" {
		routes = []string{"opus@high", "hosted-opus@high"}
	}
	if kind == "opinion" && slices.Contains(policy.Rows["council-core"].Routes, j.seat+"@high") {
		routes = append(slices.Clone(routes), j.seat+"@high")
	}
	type candidate struct {
		plan     string
		route    routeOption
		group    int
		pace     float64 // real weekly pace (for groups and display)
		rank     float64 // compared pace after recent-start penalty (ADR 0017)
		roomy    bool    // more than OwnSession of the 5-hour window is left
		fromLead bool
	}
	type bucket struct {
		candidates, overflow              []candidate
		blocked, skipped, skippedOverflow []string
		free, first, fullPlan             string
		earliest                          float64
		hasHealthy                        bool   // ok, not full, real pace >= MinPace
		onlyFull                          string // ok, full, real pace >= MinPace
	}
	promote := func(b *bucket) {
		if len(b.candidates) == 0 {
			b.candidates = b.overflow
			for _, plan := range b.skippedOverflow {
				if !slices.Contains(b.skipped, plan) {
					b.skipped = append(b.skipped, plan)
				}
			}
		}
		for _, c := range b.candidates {
			if c.pace >= policy.MinPace {
				b.hasHealthy = true
				break
			}
		}
	}
	// Low- and normal-risk reviews hold back the lead's maker while any other maker is healthy, only full, or stale (ADR 0017).
	leadMaker := ""
	if j.review() && !j.council() && !j.strictReview() && j.lead != "" && !makerIn(j.authors, j.lead) {
		leadMaker = j.lead
	}
	own := s.isOwn
	var main, lead bucket
	for _, r := range routes {
		name, effort, _ := strings.Cut(r, "@")
		model := policy.Models[name]
		plan := model.Plan
		if !j.fits(r) {
			continue
		}
		isLead := leadMaker != "" && strings.EqualFold(model.Maker, leadMaker)
		b := &main
		if isLead {
			b = &lead
		}
		q := s.quota[plan]
		pace := 0.0
		if q.target.WeeklyPace != nil {
			pace = float64(*q.target.WeeklyPace)
		}
		overflowOnly := slices.Contains(policy.Overflow, name) && plan != s.override
		if q.state != "ok" && q.state != "low" {
			if overflowOnly {
				b.skippedOverflow = append(b.skippedOverflow, plan)
			} else if !slices.Contains(b.skipped, plan) {
				b.skipped = append(b.skipped, plan)
			}
			continue
		}
		if q.state == "low" || s.full(plan) {
			label := plan + " low."
			if q.state == "ok" {
				label, b.fullPlan = s.fullReason(plan), plan
				if pace >= policy.MinPace && b.onlyFull == "" {
					b.onlyFull = plan
				}
			} else if reset := q.target.EligibleAgainAt; reset != nil {
				if ts, ok := parseTimestamp(*reset); ok && (b.free == "" || ts < b.earliest) {
					b.first, b.free, b.earliest = plan, epochToISO(ts), ts
				}
			}
			if !slices.Contains(b.blocked, label) {
				b.blocked = append(b.blocked, label)
			}
			continue
		}
		penalty := 0.0
		if !neverReports[plan] && s.recentStarts[plan] > 0 && policy.StartPenalty > 0 && policy.MaxStartPenalty > 0 {
			penalty = min(policy.MaxStartPenalty, float64(s.recentStarts[plan])*policy.StartPenalty)
		}
		c := candidate{
			plan:     plan,
			route:    routeOption{model.Provider, model.Model, model.Option, effort},
			pace:     pace,
			rank:     round1(pace - penalty),
			fromLead: isLead,
		}
		session := q.target.SessionPercent
		c.roomy = session == nil || float64(*session) > policy.OwnSession
		if overflowOnly {
			b.overflow = append(b.overflow, c)
		} else {
			b.candidates = append(b.candidates, c)
		}
	}
	promote(&main)
	if leadMaker != "" && !main.hasHealthy && main.onlyFull == "" && len(main.skipped) == 0 {
		promote(&lead)
		main.candidates = append(main.candidates, lead.candidates...)
		for _, label := range lead.blocked {
			if !slices.Contains(main.blocked, label) {
				main.blocked = append(main.blocked, label)
			}
		}
		for _, plan := range lead.skipped {
			if !slices.Contains(main.skipped, plan) {
				main.skipped = append(main.skipped, plan)
			}
		}
		if lead.fullPlan != "" && main.fullPlan == "" {
			main.fullPlan = lead.fullPlan
		}
		if lead.free != "" && (main.free == "" || lead.earliest < main.earliest) {
			main.first, main.free, main.earliest = lead.first, lead.free, lead.earliest
		}
	}
	candidates, blocked, skipped := main.candidates, main.blocked, main.skipped
	free, first, fullIndependent := main.free, main.first, main.fullPlan
	var notice string
	for _, plan := range skipped {
		notice += " Skipped " + plan + " — " + quotaHint(plan, s.quota[plan].state) + "."
	}
	if len(candidates) == 0 && leadMaker != "" {
		if main.onlyFull != "" {
			return choice{Reason: s.fullReason(main.onlyFull) + " Wait for a slot from an independent maker." + notice}
		}
		if notice != "" && len(j.authors) == 0 {
			return choice{Free: free, Reason: "Check independent plans first." + notice}
		}
	}
	if len(candidates) == 0 && j.review() && !j.council() && !j.strictReview() && len(j.authors) > 0 {
		// Only confirmed low quota can rule out an in-scope independent plan (ADR 0011).
		if fullIndependent != "" {
			return choice{Reason: s.fullReason(fullIndependent) + " Wait for a slot from an independent maker." + notice}
		}
		if notice != "" {
			return choice{Free: free, Reason: "Check independent plans first." + notice}
		}
		j.authors = nil
		j.lead = ""
		c := chooseRoute(j, s)
		if c.Plan != "" {
			c.sameMaker = true
			c.newThread = true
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
	group, best, hasBest := 4, 0.0, false
	for i := range candidates {
		c := &candidates[i]
		switch {
		case c.pace < policy.MinPace:
			c.group = 3
		case own(c.plan) && !(c.roomy && (c.pace > policy.OwnPace || others && round1(c.pace-other) > policy.OwnLead)): // ADR 0013, ADR 0016
			c.group = 2
		default:
			c.group = 1
		}
		if c.group < group || c.group == group && (!hasBest || c.rank > best) {
			group, best, hasBest = c.group, c.rank, true
		}
	}
	var pick candidate
	for _, c := range candidates {
		if c.plan == s.override {
			pick = c
			break
		}
		if c.group == group && round1(best-c.rank) <= policy.Band &&
			(pick.plan == "" || s.started[c.plan] < s.started[pick.plan]) {
			pick = c
		}
	}
	answer := choice{Plan: pick.plan, UsedKey: pick.plan == s.override}
	for _, c := range candidates {
		if c.plan == pick.plan && c.fromLead == pick.fromLead {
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
	if pick.fromLead {
		answer.newThread = true
		answer.Reason += " Lead's maker review: use a new thread with no history."
	}
	answer.notice = notice
	answer.Reason += notice
	return answer
}
