package main

// Start check: runs as a hook before an agent's tool call and refuses it when the
// call would start new work on a subscription that is too low (ADR 0009).
//
// It uses the same limits as the dispatch gate and never looks at running work.
// Everything it cannot decide is refused, because a start that waits costs less
// than one that empties a subscription.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// maxReadingAgeSec: older numbers say too little about a 5-hour window.
	maxReadingAgeSec = 60 * 60
	maxStopRunes     = 500

	refreshText = "QUOTA-REFRESH: Reply with OK only. Do nothing else."
)

// hookHarnesses maps each agent tool that can call the check to its own subscription.
var hookHarnesses = map[string]string{
	"claude":      "claude",
	"codex":       "codex",
	"antigravity": "antigravity",
	"vibe":        "mistral-vibe",
	"cursor":      "cursor",
	"muse":        "muse",
}

// neverReports lists subscriptions that have no quota data at all. The others must have some.
var neverReports = map[string]bool{"mistral-vibe": true}

// takeoverTargets can take over any kind of work. A follow-up may use a subscription
// that is too low only when none of these can start.
var takeoverTargets = []string{"claude", "codex", "antigravity:gemini", "antigravity:claude-gpt"}

var (
	followUpLine = regexp.MustCompile(`^FOLLOW-UP:[ \t]*(\S[^\r\n]*)`)
	stopWord     = regexp.MustCompile(`^STOP\b`)
)

// workStart is one piece of work that a tool call would start.
type workStart struct {
	Provider string
	Pool     string // only for providers with pools; "" means unknown, so every pool must pass
	Text     string
	Message  bool     // goes to an existing thread or agent that keeps its context
	Later    *float64 // runs once at this time instead of now
	Problem  string   // why the subscription is unknown
}

type startDecision struct {
	Allow  bool
	Target string
	Kind   string // "start", "stop", "follow-up" or "refresh"
	Reason string // for a refusal
	Note   string // for the owner, when an exception was used
}

// startChecker holds what the check needs from outside, so that tests can replace it.
type startChecker struct {
	collect   func(providers []string) (*Report, error)
	thread    func(id string) (provider, model string, err error)
	scheduled func(id string) (provider, model string, err error)
}

// ---------------------------------------------------------------------------
// Reading the hook input
// ---------------------------------------------------------------------------

type hookCall struct {
	Tool  string
	Args  map[string]any
	Model string // model of the calling agent, if the agent tool sends it
}

// looseMap accepts an object, or an object written as a JSON string.
func looseMap(v any) map[string]any {
	if s, ok := v.(string); ok {
		var decoded any
		if decodeLoose([]byte(s), &decoded) == nil {
			v = decoded
		}
	}
	m, _ := asMap(v)
	return m
}

func parseHookCall(raw []byte) (hookCall, error) {
	var in any
	if err := decodeLoose(raw, &in); err != nil {
		return hookCall{}, errors.New("the hook input is not valid JSON")
	}
	m, ok := asMap(in)
	if !ok {
		return hookCall{}, errors.New("the hook input is not an object")
	}
	call := hookCall{
		Tool:  strOrEmpty(m["tool_name"]),
		Args:  looseMap(m["tool_input"]),
		Model: strOrEmpty(firstTruthy(m, "model", "modelName")),
	}
	if tc := looseMap(m["toolCall"]); tc != nil { // Antigravity
		call.Tool, call.Args = strOrEmpty(tc["name"]), looseMap(tc["args"])
	}
	if call.Tool == "call_mcp_tool" {
		call.Tool, call.Args = strOrEmpty(call.Args["ToolName"]), looseMap(call.Args["Arguments"])
	}
	// T3 Code gives some agent tools a wrapper, tool_call, with the real tool inside.
	if endsWithTool(call.Tool, "tool_call") {
		inner := call.Args
		call.Tool = strOrEmpty(firstTruthy(inner, "name", "toolName", "tool_name", "tool"))
		call.Args = looseMap(firstTruthy(inner, "arguments", "args", "input", "tool_input"))
	}
	if call.Tool == "" {
		return hookCall{}, errors.New("the hook input names no tool")
	}
	if call.Args == nil {
		call.Args = map[string]any{}
	}
	return call, nil
}

// t3StartTools are the T3 Code tools that can start work.
var t3StartTools = []string{
	"delegate_task", "create_threads", "t3_thread_launch", "t3_thread_send", "t3_thread_send_attachments",
	"t3_thread_configure", "t3_queue", "schedule_task", "run_scheduled_task_now",
}

// ownStartTools and ownMessageTools are the agent tools' own ways to start and to
// message sub-agents. They always use the subscription of the calling agent.
var ownStartTools = map[string]bool{
	"Agent": true, "Task": true, "Workflow": true, // Claude, Cursor
	"spawn_agent": true, "invoke_subagent": true, // Codex, Antigravity
	"agents_spawn": true, "spawn": true, // Vibe
}

var ownMessageTools = map[string]bool{
	"SendMessage": true, "send_message": true, "send_input": true, "followup_task": true,
}

// endsWithTool reports whether name is this tool, with or without a server prefix.
func endsWithTool(name, tool string) bool {
	rest, ok := strings.CutSuffix(name, tool)
	return ok && (rest == "" || strings.ContainsAny(rest[len(rest)-1:], "_.:/"))
}

// shortToolName removes the server prefix, which every agent tool writes differently:
// mcp__t3-code__delegate_task, mcp_t3-code.delegate_task, MCP:delegate_task.
func shortToolName(name string) string {
	for _, t := range t3StartTools {
		if endsWithTool(name, t) {
			return t
		}
	}
	if i := strings.LastIndexAny(name, "./"); i >= 0 {
		return name[i+1:]
	}
	return name
}

// ---------------------------------------------------------------------------
// What does the call start, and on which subscription?
// ---------------------------------------------------------------------------

func poolOf(provider, model string) string {
	if provider != "antigravity" {
		return ""
	}
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gemini"):
		return "gemini"
	case strings.Contains(m, "claude"), strings.Contains(m, "gpt"):
		return "claude-gpt"
	}
	return ""
}

func (c *startChecker) startsOf(call hookCall, own string) []workStart {
	a := call.Args
	self := func(text string) workStart {
		return workStart{Provider: own, Pool: poolOf(own, call.Model), Text: text}
	}
	// chosen uses the selected provider and model, or the caller's own where nothing is selected.
	chosen := func(sel map[string]any, text string) workStart {
		id := strOrEmpty(firstTruthy(sel, "providerInstanceId", "instanceId", "driverKind"))
		model := strOrEmpty(sel["model"])
		if id == "" {
			s := self(text)
			if model != "" {
				s.Pool = poolOf(own, model)
			}
			return s
		}
		p := normalizeProviderName(id)
		s := workStart{Provider: p, Pool: poolOf(p, model), Text: text}
		if p == "" {
			s.Problem = fmt.Sprintf("the subscription of provider %q is unknown", id)
		}
		return s
	}
	lookup := func(find func(string) (string, string, error), id, text string, message bool) workStart {
		p, model, err := find(id)
		s := workStart{Provider: p, Pool: poolOf(p, model), Text: text, Message: message}
		if err != nil {
			s.Problem = err.Error()
		}
		return s
	}
	toThread := func(text string) workStart {
		id := strOrEmpty(a["threadId"])
		if id == "" { // the caller's own thread
			s := self(text)
			s.Message = true
			return s
		}
		// Without its earlier context the thread starts from zero, so this is no follow-up.
		return lookup(c.thread, id, text, !truthy(a["freshContext"]))
	}

	tool := shortToolName(call.Tool)
	switch tool {
	case "delegate_task":
		return []workStart{chosen(looseMap(a["target"]), strOrEmpty(a["task"]))}
	case "create_threads":
		var out []workStart
		for _, item := range asList(a["threads"]) {
			t, _ := asMap(item)
			out = append(out, chosen(looseMap(t["target"]), strOrEmpty(t["prompt"])))
		}
		if out == nil {
			out = []workStart{{Problem: "the list of new threads cannot be read"}}
		}
		return out
	case "t3_thread_launch":
		text := strOrEmpty(a["message"])
		if text == "" && len(asList(a["attachments"])) == 0 {
			return nil // An idle thread does nothing until a message arrives, and that is checked.
		}
		return []workStart{chosen(looseMap(a["modelSelection"]), text)}
	case "t3_thread_send", "t3_thread_send_attachments":
		return []workStart{toThread(strOrEmpty(a["message"]))}
	case "t3_queue":
		if strOrEmpty(a["action"]) != "edit" {
			return nil // The queued message was checked when it was sent.
		}
		return []workStart{toThread(strOrEmpty(a["text"]))}
	case "t3_thread_configure":
		sel := looseMap(a["modelSelection"])
		if sel == nil {
			return nil // only reads
		}
		return []workStart{chosen(sel, "")}
	case "run_scheduled_task_now":
		return []workStart{lookup(c.scheduled, strOrEmpty(a["taskId"]), "", false)}
	case "schedule_task":
		return c.scheduleStarts(a, self, lookup)
	case "RemoteTrigger":
		switch strOrEmpty(a["action"]) {
		case "create", "update", "run", "create_webhook_trigger":
			return []workStart{self("")}
		}
		return nil
	}
	if ownStartTools[tool] {
		s := self(strOrEmpty(firstTruthy(a, "prompt", "message", "task")))
		if subs := asList(a["Subagents"]); len(subs) == 1 { // Antigravity
			s.Text = strOrEmpty(looseMap(subs[0])["Prompt"])
		}
		return []workStart{s}
	}
	if ownMessageTools[tool] {
		text := strOrEmpty(firstTruthy(a, "message", "Message", "input"))
		if text == "" && truthy(a["notify_when_idle"]) {
			return nil // asks for a notice only
		}
		s := self(text)
		s.Message = true
		return []workStart{s}
	}
	return nil
}

// scheduleStarts checks a schedule when an agent saves it. Nobody can check the later
// runs, because T3 Code starts them without a tool call.
func (c *startChecker) scheduleStarts(a map[string]any, self func(string) workStart,
	lookup func(func(string) (string, string, error), string, string, bool) workStart) []workStart {
	if on, ok := a["enabled"].(bool); ok && !on {
		return nil // paused
	}
	s := self("")
	if id := strOrEmpty(a["scheduledTaskId"]); id != "" {
		s = lookup(c.scheduled, id, "", false)
	}
	schedule := looseMap(a["schedule"])
	if strOrEmpty(schedule["type"]) == "once" {
		if at, ok := parseTimestamp(strOrEmpty(schedule["runAt"])); ok {
			s.Later = &at
		}
	}
	return []workStart{s}
}

// ---------------------------------------------------------------------------
// The decision
// ---------------------------------------------------------------------------

// targetState says whether one target may start: ok, low, or unknown (no data, or too old).
type targetState struct {
	target DispatchTarget
	state  string
	why    string
}

func (c *startChecker) states(providers []string) (map[string]targetState, error) {
	report, err := c.collect(providers)
	if err != nil {
		return nil, err
	}
	out := map[string]targetState{}
	for _, t := range buildDispatchReport(report, defaultSessionMin, defaultWeeklyMin, true).Targets {
		s := targetState{target: t, state: "ok"}
		age := report.Providers.vals[t.Provider].StalenessSeconds
		switch {
		case !t.CanStart: // Also with old data: quota never grows back before the reset.
			s.state, s.why = "low", strings.Join(t.BlockedBy, "; ")
		case neverReports[t.Provider]:
		case t.Quota != "known":
			s.state, s.why = "unknown", "there is no quota data"
		case age == nil:
			s.state, s.why = "unknown", "the age of the quota data is unknown"
		case *age > maxReadingAgeSec:
			s.state, s.why = "unknown", fmt.Sprintf("the quota data is %d minutes old", *age/60)
		}
		out[t.Target] = s
	}
	return out, nil
}

// openTargets lists the subscriptions that could take the work over.
func (c *startChecker) openTargets(except map[string]bool) ([]string, error) {
	states, err := c.states([]string{"claude", "codex", "antigravity"})
	if err != nil {
		return nil, err
	}
	var open []string
	for _, name := range takeoverTargets {
		if s, ok := states[name]; ok && s.state == "ok" && !except[name] {
			open = append(open, name)
		}
	}
	return open, nil
}

func (c *startChecker) decide(s workStart) startDecision {
	text := strings.TrimSpace(s.Text)
	d := startDecision{Kind: "start", Target: targetName(s.Provider, s.Pool)}
	if s.Message && stopWord.MatchString(text) && len([]rune(text)) <= maxStopRunes {
		d.Kind, d.Allow = "stop", true
		return d
	}
	if s.Problem != "" || s.Provider == "" {
		if s.Problem == "" {
			s.Problem = "the subscription is unknown"
		}
		d.Target = "unknown"
		d.Reason = s.Problem + ". Name the provider and model in a new start instead."
		return d
	}
	states, err := c.states([]string{s.Provider})
	if err != nil {
		d.Reason = "the quota data cannot be read. Ask the owner."
		return d
	}
	pools := []string{s.Pool}
	if s.Pool == "" && len(knownPools[s.Provider]) > 0 {
		pools = knownPools[s.Provider]
	}
	tried := map[string]bool{}
	worst := targetState{state: "ok"}
	for _, pool := range pools {
		name := targetName(s.Provider, pool)
		tried[name] = true
		st, ok := states[name]
		if !ok {
			st = targetState{state: "unknown", why: "there is no quota data"}
		}
		if st.state == "low" || (st.state == "unknown" && worst.state == "ok") {
			worst, d.Target = st, name
		}
	}

	switch worst.state {
	case "ok":
		d.Allow = true
		return d
	case "unknown":
		if text == refreshText {
			d.Kind, d.Allow = "refresh", true
			d.Note = fmt.Sprintf("Quota check: %s gets one tiny task to refresh its quota data.", d.Target)
			return d
		}
		d.Reason = fmt.Sprintf("%s. Send exactly this text to a new agent on it: %q Then check the quota and try again, or use another subscription.",
			worst.why, refreshText)
		return d
	}

	// Too low.
	until := worst.target.EligibleAgainAt
	if s.Later != nil && until != nil {
		if free, ok := parseTimestamp(*until); ok && *s.Later > free {
			d.Allow = true
			return d
		}
	}
	open, err := c.openTargets(tried)
	if err != nil {
		d.Reason = worst.why + ". The other subscriptions cannot be read. Ask the owner."
		return d
	}
	if m := followUpLine.FindStringSubmatch(text); m != nil && s.Message && len(open) == 0 {
		d.Kind, d.Allow = "follow-up", true
		d.Note = fmt.Sprintf("Quota check: %s is too low (%s), and no other subscription is free. Sent as a follow-up to: %s",
			d.Target, worst.why, firstRunes(m[1], 200))
		return d
	}
	free := "at an unknown time"
	if until != nil {
		free = "at " + *until
	}
	d.Reason = fmt.Sprintf("%s. It is free again %s.", worst.why, free)
	switch {
	case len(open) > 0:
		d.Reason += fmt.Sprintf(" These can start now: %s. Give the work to one that your routing rules allow, or wait and tell the owner.", strings.Join(open, ", "))
	case s.Message:
		d.Reason += " No other subscription is free. Wait and tell the owner. Only if this message belongs to the task that already runs in that thread, " +
			"start it with \"FOLLOW-UP: <that task>\". A new task or a new PR is never a follow-up."
	default:
		d.Reason += " No other subscription is free. Wait and tell the owner."
	}
	return d
}

func firstRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// check decides about a whole tool call: one refused start refuses the call.
func (c *startChecker) check(harness string, raw []byte) (result startDecision, all []startDecision) {
	refuse := func(why string) startDecision {
		return startDecision{Target: "unknown", Kind: "start", Reason: why + ". Ask the owner."}
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "t3-quota-mcp: panic: %v\n", r)
			result = refuse("the quota check failed")
			all = []startDecision{result}
		}
	}()
	own, ok := hookHarnesses[harness]
	if !ok {
		d := refuse("the quota check does not know this agent tool")
		return d, []startDecision{d}
	}
	call, err := parseHookCall(raw)
	if err != nil {
		d := refuse(err.Error())
		return d, []startDecision{d}
	}
	result = startDecision{Allow: true, Kind: "none"}
	var notes []string
	for _, s := range c.startsOf(call, own) {
		d := c.decide(s)
		all = append(all, d)
		if !d.Allow {
			return d, all
		}
		if d.Note != "" {
			notes = append(notes, d.Note)
		}
		result = d
	}
	result.Note = strings.Join(notes, " ")
	return result, all
}

// ---------------------------------------------------------------------------
// T3 Code lookups
// ---------------------------------------------------------------------------

func openT3State() (*sql.DB, error) {
	db, err := openSQLiteRO(filepath.Join(envOr("T3_HOME", filepath.Join(homeDir(), ".t3")), "userdata", "statev2.sqlite"))
	if err != nil || db == nil {
		return nil, errors.New("T3 Code's data cannot be read")
	}
	return db, nil
}

func providerAndModel(selection any, fallback ...any) (string, string) {
	sel := looseMap(selection)
	return firstProvider(append([]any{sel["instanceId"]}, fallback...)...), strOrEmpty(sel["model"])
}

// t3Thread returns the subscription that an existing thread uses for its next turn.
func t3Thread(id string) (string, string, error) {
	db, err := openT3State()
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	return t3ThreadIn(db, id)
}

func t3ThreadIn(db *sql.DB, id string) (string, string, error) {
	var inst, def, payload any
	err := db.QueryRow(`SELECT provider_instance_id, default_provider, payload_json
		FROM orchestration_v2_projection_threads WHERE thread_id = ?`, id).Scan(&inst, &def, &payload)
	if err != nil {
		return "", "", errors.New("the subscription of that thread cannot be found")
	}
	provider, model := providerAndModel(looseMap(strOrEmpty(payload))["modelSelection"], inst, def)
	if provider == "" {
		return "", "", errors.New("the subscription of that thread is unknown")
	}
	return provider, model, nil
}

// t3ScheduledTask returns the subscription of a scheduled task: that of its thread, or its own.
func t3ScheduledTask(id string) (string, string, error) {
	db, err := openT3State()
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	var thread, selection any
	if err := db.QueryRow(`SELECT thread_id, model_selection_json FROM scheduled_tasks WHERE task_id = ?`, id).
		Scan(&thread, &selection); err != nil {
		return "", "", errors.New("the subscription of that scheduled task cannot be found")
	}
	if t := strOrEmpty(thread); t != "" {
		return t3ThreadIn(db, t)
	}
	provider, model := providerAndModel(strOrEmpty(selection))
	if provider == "" {
		return "", "", errors.New("the subscription of that scheduled task is unknown")
	}
	return provider, model, nil
}

// ---------------------------------------------------------------------------
// Answer and log
// ---------------------------------------------------------------------------

// hookAnswer writes the decision in the format of each agent tool.
func hookAnswer(harness string, d startDecision) obj {
	refusal := fmt.Sprintf("Start refused by the quota check (%s): %s", d.Target, d.Reason)
	switch harness {
	case "antigravity":
		if !d.Allow {
			return obj{{"decision", "deny"}, {"reason", refusal}}
		}
		if d.Note != "" {
			return obj{{"decision", "allow"}, {"reason", d.Note}}
		}
	case "vibe":
		if !d.Allow {
			return obj{{"decision", "deny"}, {"reason", refusal}}
		}
		if d.Note != "" {
			return obj{{"system_message", d.Note}}
		}
	case "cursor":
		if !d.Allow {
			return obj{{"permission", "deny"}, {"user_message", refusal}, {"agent_message", refusal}}
		}
		return obj{{"permission", "allow"}}
	default: // Claude, Codex and Muse share one format.
		if !d.Allow {
			return obj{{"hookSpecificOutput", obj{
				{"hookEventName", "PreToolUse"},
				{"permissionDecision", "deny"},
				{"permissionDecisionReason", refusal},
			}}}
		}
		if d.Note != "" {
			return obj{{"systemMessage", d.Note}}
		}
	}
	return obj{}
}

// logStarts records refusals and used exceptions next to the quota cache, so that the
// owner can look them up. It never records the text of a task, only a follow-up's label.
func logStarts(harness string, now float64, all []startDecision) {
	path, err := cacheFilePath()
	if err != nil {
		return
	}
	var lines strings.Builder
	for _, d := range all {
		if d.Allow && d.Note == "" {
			continue
		}
		line, err := json.Marshal(map[string]any{
			"time": epochToISO(now), "agent_tool": harness, "target": d.Target,
			"kind": d.Kind, "allowed": d.Allow, "why": d.Reason + d.Note,
		})
		if err == nil {
			lines.Write(append(line, '\n'))
		}
	}
	if lines.Len() == 0 {
		return
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(path), "starts.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not write the start log: %v\n", err)
		return
	}
	defer f.Close()
	_, _ = f.WriteString(lines.String())
}

// runStartCheck is the --start-check mode. It always exits 0 with an answer, because
// some agent tools let the call through when a hook fails.
func runStartCheck(harness string, in io.Reader, out io.Writer, allowLiveProbe bool) int {
	now := float64(time.Now().UnixNano()) / 1e9
	c := &startChecker{
		collect:   func(p []string) (*Report, error) { return collectQuotas(p, allowLiveProbe, nil) },
		thread:    t3Thread,
		scheduled: t3ScheduledTask,
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxContentLength))
	if err != nil {
		raw = nil // refused as unreadable input
	}
	d, all := c.check(harness, raw)
	logStarts(harness, now, all)
	answer, err := marshalNoEscape(hookAnswer(harness, d))
	if err != nil {
		return 1 // the launcher script turns this into a refusal
	}
	fmt.Fprintf(out, "%s\n", answer)
	return 0
}
