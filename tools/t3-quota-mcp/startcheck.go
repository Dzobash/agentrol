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
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// maxReadingAgeSec: older numbers say too little about a 5-hour window.
	maxReadingAgeSec = 60 * 60
	// refreshPauseSec: one refresh task per target in this time, so that it stays one tiny task.
	refreshPauseSec = 10 * 60

	otherMachine = "the quota of the machine in environmentId cannot be read. For this machine, leave environmentId out. " +
		"For another one, ask the owner"

	refreshText = "QUOTA-REFRESH: Reply with OK only. Do nothing else."
)

// hookHarnesses maps each agent tool that can call the check to its own subscription.
var hookHarnesses = map[string]string{
	"claude":      "claude",
	"codex":       "codex",
	"antigravity": "antigravity",
	"vibe":        "mistral-vibe",
	"cursor":      "cursor",
	"grok":        "cursor", // Grok's own program uses the Cursor subscription.
	"muse":        "muse",
}

// neverReports lists subscriptions that have no quota data at all. The others must have some.
var neverReports = map[string]bool{"mistral-vibe": true}

// takeoverTargets can take over any kind of work. A follow-up may use a subscription
// that is too low only when none of these can start.
var takeoverTargets = []string{"claude", "codex", "antigravity:gemini", "antigravity:claude-gpt"}

var (
	followUpLine = regexp.MustCompile(`^FOLLOW-UP:[ \t]*(\S[^\r\n]*)`)
	stopStart    = regexp.MustCompile(`(?i)^stop\b`)
	stopMessage  = regexp.MustCompile(`(?i)^stop[.!]*$`)
)

// workStart is one piece of work that a tool call would start.
type workStart struct {
	Selection map[string]any
	Provider  string
	Pool      string // only for providers with pools; "" means unknown, so every pool must pass
	Text      string
	Extra     bool     // carries more than its text, such as attachments
	Message   bool     // goes to an existing thread or agent that keeps its context
	Several   bool     // one of several starts in the same call
	Later     *float64 // runs once at this time instead of now
	Problem   string   // why the subscription is unknown
}

type startDecision struct {
	Allow  bool
	Target string
	Kind   string // "start", "stop", "follow-up" or "refresh"
	Reason string // for a refusal
	Note   string // for the owner, when an exception was used
	Label  string // what a follow-up says it belongs to: shown to the owner, never logged
}

// startChecker holds what the check needs from outside, so that tests can replace it.
type startChecker struct {
	collect       func(providers []string) (*Report, error)
	thread        func(id string) (provider, model string, err error)
	scheduled     func(id string) (provider, model string, err error)
	refresh       func(target string) (minutesAgo int, ok bool, err error) // books the one refresh task
	callerSettled func() (settledState, error)                             // active, settled, or unknown for the calling thread
}

// ---------------------------------------------------------------------------
// Reading the hook input
// ---------------------------------------------------------------------------

type hookCall struct {
	Tool  string
	Args  map[string]any
	Model string // model of the calling agent, if the agent tool sends it
	Bad   bool   // there are arguments, but they cannot be read
	ID    string // of this one tool call
	Chat  string // the conversation it belongs to

	// Cursor also runs the hooks in .claude/settings.json. Its input always has this field at the top,
	// where the arguments of a call cannot put it: https://cursor.com/docs/hooks#common-schema
	Cursor bool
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

// arguments reads the arguments of a call. bad means that there are some, but unreadable.
func arguments(v any) (args map[string]any, bad bool) {
	args = looseMap(v)
	return args, args == nil && truthy(v)
}

func isWrapper(tool string) bool {
	return endsWithTool(tool, "tool_call") || endsWithTool(tool, "use_tool")
}

func isT3Start(tool string) bool {
	return isWrapper(tool) || slices.Contains(t3StartTools, shortToolName(tool))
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
		Tool:  strOrEmpty(firstTruthy(m, "tool_name", "toolName")),
		Model: strOrEmpty(firstTruthy(m, "model", "modelName")),
		ID:    strOrEmpty(m["tool_use_id"]),
		Chat:  strOrEmpty(m["conversation_id"]),

		Cursor: truthy(m["cursor_version"]),
	}
	call.Args, call.Bad = arguments(firstTruthy(m, "tool_input", "toolInput"))
	if tc := looseMap(m["toolCall"]); tc != nil { // Antigravity
		call.Tool = strOrEmpty(tc["name"])
		call.Args, call.Bad = arguments(tc["args"])
	}
	if call.Tool == "call_mcp_tool" {
		if call.Tool = strOrEmpty(call.Args["ToolName"]); call.Tool != "" {
			call.Tool = "mcp_" + call.Tool
		}
		call.Args, call.Bad = arguments(call.Args["Arguments"])
	}
	// T3 Code gives some agent tools a wrapper, tool_call, with the real tool inside. Grok may use use_tool.
	for depth := 0; isWrapper(call.Tool); depth++ {
		if depth == 3 {
			return hookCall{}, errors.New("the hook input wraps a tool too often")
		}
		inner := call.Args
		names := []string{"name", "toolName", "tool_name", "tool"}
		call.Tool = strOrEmpty(firstTruthy(inner, names...))
		if truthy(m["toolName"]) { // Grok does not document which field names the tool, so any start counts.
			// The name of an agent can stand next to the tool, so the tools of T3 Code go first.
			for _, wanted := range []func(string) bool{looksLikeGrokStart, isT3Start} {
				for _, field := range names {
					if name := strOrEmpty(inner[field]); wanted(name) {
						call.Tool = name
					}
				}
			}
		}
		call.Args, call.Bad = arguments(firstTruthy(inner, "arguments", "args", "input", "tool_input", "toolInput", "parameters", "params"))
		for field := range inner { // Without known arguments, any other field may hold them.
			call.Bad = call.Bad || call.Args == nil && !slices.Contains(names, field)
		}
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
	"spawn_agent": true, "spawn_agents_on_csv": true, // Codex
	"invoke_subagent": true, "run_workflow": true, "swarm": true, // Antigravity
	"agents_spawn": true, "spawn": true, // Vibe
}

var ownMessageTools = map[string]bool{
	"SendMessage": true, "send_message": true, "send_input": true, "followup_task": true,
}

// codexTools get their namespace in front without a separator: collaborationspawn_agent.
var codexTools = []string{"spawn_agent", "spawn_agents_on_csv", "send_input", "send_message", "followup_task"}

// endsWithTool reports whether name is this tool, with or without a server prefix.
func endsWithTool(name, tool string) bool {
	rest, ok := strings.CutSuffix(name, tool)
	return ok && (rest == "" || strings.ContainsAny(rest[len(rest)-1:], "_.:/"))
}

// shortToolName removes the server prefix, which every agent tool writes differently:
// mcp__t3-code__delegate_task, mcp_t3-code.delegate_task, MCP:delegate_task.
func shortToolName(name string) string {
	mcp := strings.HasPrefix(strings.ToLower(name), "mcp")
	for _, t := range t3StartTools {
		if endsWithTool(name, t) || mcp && strings.HasSuffix(name, t) {
			return t
		}
	}
	if mcp {
		return "" // Another server's tool, which may have the name of an agent tool, such as send_message.
	}
	for _, t := range codexTools {
		if strings.HasSuffix(name, t) {
			return t
		}
	}
	if i := strings.LastIndexAny(name, "./"); i >= 0 {
		return name[i+1:]
	}
	return name
}

var (
	camelCase    = regexp.MustCompile(`([a-z])([A-Z])`)
	grokStart    = regexp.MustCompile(`agent|task|workflow|schedul|spawn|swarm`)
	grokMessage  = regexp.MustCompile(`message|send_input`)
	grokHarmless = regexp.MustCompile(`(^|_)(get|list|read|wait|kill|stop|cancel|delete|status|output)(_|$)`)
)

// grokTool returns the kind of a tool of Grok itself. Its documentation does not name these
// tools, so every name that looks like a start counts as one.
func grokTool(name string) string {
	short := shortToolName(name)
	if slices.Contains(t3StartTools, short) {
		return short
	}
	if strings.Contains(name, "__") {
		return "" // another MCP server
	}
	words := strings.ToLower(camelCase.ReplaceAllString(name, "${1}_$2"))
	switch {
	case grokHarmless.MatchString(words):
		return ""
	case grokMessage.MatchString(words):
		return "send_message"
	case grokStart.MatchString(words):
		return "Agent"
	}
	return short
}

func looksLikeGrokStart(name string) bool {
	kind := grokTool(name)
	return slices.Contains(t3StartTools, kind) || ownStartTools[kind] || ownMessageTools[kind] || kind == "RemoteTrigger"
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
	case strings.Contains(m, "gemini"), strings.HasPrefix(m, "orchestrator"), m == "pro", m == "flash", m == "flash_lite":
		return "gemini"
	case strings.Contains(m, "claude"), strings.Contains(m, "gpt"):
		return "claude-gpt"
	}
	return ""
}

// startsOf lists what the call starts. Another machine has its own quota data, which
// cannot be read from here, so a start there is on an unknown subscription.
func (c *startChecker) startsOf(call hookCall, harness string) []workStart {
	starts := c.localStartsOf(call, harness)
	if truthy(call.Args["environmentId"]) {
		for i := range starts {
			starts[i].Problem = otherMachine
		}
	}
	return starts
}

func (c *startChecker) localStartsOf(call hookCall, harness string) []workStart {
	own := hookHarnesses[harness]
	a := call.Args
	self := func(text string) workStart {
		return workStart{Provider: own, Pool: poolOf(own, call.Model), Text: text}
	}
	// chosen uses the selected provider and model, or the caller's own where nothing is selected.
	chosen := func(selection any, text string) workStart {
		sel, bad := arguments(selection)
		if bad {
			return workStart{Problem: "the chosen provider and model cannot be read"}
		}
		if truthy(sel["environmentId"]) {
			return workStart{Problem: otherMachine}
		}
		name := firstTruthy(sel, "providerInstanceId", "instanceId", "driverKind")
		id, model := strOrEmpty(name), strOrEmpty(sel["model"])
		if id == "" && name != nil {
			return workStart{Problem: "the chosen provider cannot be read"}
		}
		if id == "" {
			s := self(text)
			if model != "" {
				s.Pool = poolOf(own, model)
			}
			return s
		}
		p := normalizeProviderName(id)
		s := workStart{Provider: p, Pool: poolOf(p, model), Text: text, Selection: sel}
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
	extra := func(args map[string]any) bool { return truthy(args["attachments"]) || hasArg(args, "outputSchema") }
	toThread := func(text string) workStart {
		id := strOrEmpty(a["threadId"])
		if id == "" && a["threadId"] != nil {
			return workStart{Problem: "the thread cannot be read"}
		}
		if id == "" { // the caller's own thread
			s := self(text)
			s.Message = true
			return s
		}
		// Without its earlier context the thread starts from zero, so this is no follow-up.
		return lookup(c.thread, id, text, !truthy(a["freshContext"]))
	}

	tool := shortToolName(call.Tool)
	if harness == "grok" {
		tool = grokTool(call.Tool)
	}
	if call.Bad && (slices.Contains(t3StartTools, tool) || ownStartTools[tool] || ownMessageTools[tool] || tool == "RemoteTrigger") {
		return []workStart{{Problem: "the arguments cannot be read"}}
	}
	switch tool {
	case "delegate_task":
		return []workStart{chosen(a["target"], strOrEmpty(a["task"]))}
	case "create_threads":
		var out []workStart
		for _, item := range asList(a["threads"]) {
			t, ok := asMap(item)
			if !ok {
				return []workStart{{Problem: "the list of new threads cannot be read"}}
			}
			out = append(out, chosen(t["target"], strOrEmpty(t["prompt"])))
		}
		if out == nil {
			out = []workStart{{Problem: "the list of new threads cannot be read"}}
		}
		return out
	case "t3_thread_launch":
		text := strOrEmpty(a["message"])
		if !truthy(a["message"]) && !truthy(a["attachments"]) {
			return nil // An idle thread does nothing until a message arrives, and that is checked.
		}
		s := chosen(a["modelSelection"], text)
		s.Extra = extra(a)
		return []workStart{s}
	case "t3_thread_send", "t3_thread_send_attachments":
		s := toThread(strOrEmpty(a["message"]))
		s.Extra = extra(a)
		return []workStart{s}
	case "t3_queue":
		switch strOrEmpty(a["action"]) {
		case "edit":
			s := toThread(strOrEmpty(a["text"]))
			s.Extra = true // The attachments of the queued message stay.
			return []workStart{s}
		case "promote_to_steer": // starts the queued message now, and the quota may have dropped since
			return []workStart{toThread("")}
		}
		return nil
	case "t3_thread_configure":
		if !truthy(a["modelSelection"]) {
			return nil // keeps the subscription
		}
		return []workStart{chosen(a["modelSelection"], "")}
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
	// onModel is a start of the agent tool itself that may name another model, and so another pool.
	onModel := func(model any, text string) workStart {
		s := self(text)
		if truthy(model) && model != "inherit" {
			s.Pool = poolOf(own, strOrEmpty(model))
		}
		return s
	}
	switch tool {
	case "invoke_subagent":
		if subs := asList(a["Subagents"]); len(subs) > 0 { // Some versions take a list.
			var out []workStart
			for _, item := range subs {
				sub := looseMap(item)
				out = append(out, onModel(sub["Model"], strOrEmpty(sub["Prompt"])))
			}
			return out
		}
		return []workStart{onModel(a["Model"], strOrEmpty(a["Prompt"]))}
	case "run_workflow": // The script chooses the models, so every pool must have enough left.
		return []workStart{{Provider: own}}
	case "swarm":
		switch strOrEmpty(a["action"]) {
		case "status", "models", "kill", "title":
			return nil
		}
		s := onModel(a["model"], strOrEmpty(a["brief"]))
		s.Extra = truthy(a["n"]) || truthy(a["tasks"]) || truthy(a["fork"])
		return []workStart{s}
	}
	if ownStartTools[tool] {
		return []workStart{self(strOrEmpty(firstTruthy(a, "prompt", "message", "task")))}
	}
	if ownMessageTools[tool] {
		texts := 0
		for _, field := range []string{"message", "Message", "input", "text", "prompt"} {
			if truthy(a[field]) {
				texts++
			}
		}
		text := strOrEmpty(firstTruthy(a, "message", "Message", "input", "text", "prompt"))
		if text == "" && truthy(a["notify_when_idle"]) {
			return nil // asks for a notice only
		}
		if own == "claude" && a["to"] == "main" {
			return nil // A sub-agent reports to the conversation that started it.
		}
		s := self(text)
		s.Message = true
		s.Extra = texts > 1 || extra(a) // STOP with a second text or an attachment is no plain STOP.
		if own == "antigravity" {
			s.Pool = "" // The other agent may run on another model, and the call does not say which.
		}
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
	dispatch := buildDispatchReport(report, 0, 0, true)
	if dispatch.Error != "" {
		return nil, errSettings
	}
	for _, t := range dispatch.Targets {
		s := targetState{target: t, state: "ok"}
		age := t.DataAgeSeconds
		switch {
		case !t.CanStart: // Also with old data: quota never grows back before the reset.
			s.state, s.why = "low", strings.Join(t.BlockedBy, "; ")
		case neverReports[t.Provider]:
			s.why = t.manualNote
		// T3 Code leaves out a pool that has not been used yet. The first use brings its data.
		case t.Quota != "known" || len(t.Windows) == 0:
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
func (c *startChecker) openTargets() ([]string, error) {
	states, err := c.states([]string{"claude", "codex", "antigravity"})
	if err != nil {
		return nil, err
	}
	var open []string
	for _, name := range takeoverTargets {
		if s, ok := states[name]; ok && s.state == "ok" {
			open = append(open, name)
		}
	}
	return open, nil
}

func (c *startChecker) decide(s workStart) startDecision {
	text := strings.TrimSpace(s.Text)
	d := startDecision{Kind: "start", Target: targetName(s.Provider, s.Pool)}
	if s.Message && !s.Extra && stopMessage.MatchString(text) {
		d.Kind, d.Allow = "stop", true
		return d
	}
	if c.callerSettled != nil {
		continuation := s.Message && followUpLine.MatchString(text)
		if !continuation {
			state, err := c.callerSettled()
			if err != nil || state != settledActive {
				if d.Target == "" {
					d.Target = "unknown"
				}
				if err == nil && state == settledYes {
					d.Reason = settledThreadReason
				} else {
					d.Reason = settledUnknownReason
				}
				return d
			}
		}
	}
	if s.Problem != "" || s.Provider == "" {
		if s.Problem == "" {
			s.Problem = "the subscription is unknown"
		}
		d.Target = "unknown"
		d.Reason = s.Problem + "."
		if s.Problem != otherMachine {
			d.Reason += " Name the provider and model in a new start instead."
		}
		return d
	}
	states, err := c.states([]string{s.Provider})
	if err != nil {
		d.Reason = "the quota data cannot be read. Ask the owner."
		if err == errSettings {
			d.Reason = err.Error()
		}
		return d
	}
	pools := []string{s.Pool}
	if s.Pool == "" && len(knownPools[s.Provider]) > 0 {
		pools = knownPools[s.Provider]
	}
	var low, unknown []targetState
	for _, pool := range pools {
		name := targetName(s.Provider, pool)
		st, ok := states[name]
		if !ok {
			st = targetState{state: "unknown", why: "there is no quota data"}
		}
		st.target.Target = name
		switch st.state {
		case "low":
			low = append(low, st)
		case "unknown":
			unknown = append(unknown, st)
		}
	}

	if len(low) == 0 {
		if len(unknown) == 0 {
			d.Allow = true
			return d
		}
		worst := unknown[0]
		d.Target = worst.target.Target
		if text == refreshText && !s.Message && !s.Extra {
			if s.Several {
				d.Reason = worst.why + ". Send the refresh text in a call of its own."
				return d
			}
			if minutes, ok, err := c.refresh(d.Target); err != nil {
				d.Reason = worst.why + ". Cannot record the refresh task: check the quota cache directory. Ask the owner."
				return d
			} else if !ok {
				d.Reason = fmt.Sprintf("%s, and it already got a refresh task %d minutes ago. Wait for that one, then check the quota again, or use another subscription.",
					worst.why, minutes)
				return d
			}
			d.Kind, d.Allow = "refresh", true
			d.Note = fmt.Sprintf("Quota check: %s gets one tiny task to refresh its quota data.", d.Target)
			return d
		}
		d.Reason = fmt.Sprintf("%s. Send exactly this text to one new agent on it, on a small model: %q Then check the quota and try again, or use another subscription.",
			worst.why, refreshText)
		return d
	}

	// Too low. If the pool is unknown, the work may use any of them, so all of them count.
	var names, whys []string
	var resets []*string
	for _, st := range low {
		names, whys = append(names, st.target.Target), append(whys, st.why)
		resets = append(resets, st.target.EligibleAgainAt)
	}
	d.Target = strings.Join(names, ", ")
	why, until := strings.Join(whys, "; "), latestReset(resets)
	if s.Later != nil && until != nil && len(unknown) == 0 {
		if free, ok := parseTimestamp(*until); ok && *s.Later > free {
			d.Allow = true
			return d
		}
	}
	open, err := c.openTargets()
	if err != nil {
		d.Reason = why + ". The other subscriptions cannot be read. Ask the owner."
		return d
	}
	if m := followUpLine.FindStringSubmatch(text); m != nil && s.Message && len(open) == 0 {
		d.Kind, d.Allow = "follow-up", true
		d.Note = fmt.Sprintf("Quota check: %s is too low (%s), and no other subscription is free.", d.Target, why)
		d.Label = "Sent as a follow-up to: " + firstRunes(m[1], 200)
		return d
	}
	free := "at an unknown time"
	if until != nil {
		free = "at " + *until
	}
	d.Reason = fmt.Sprintf("%s. It is free again %s.", why, free)
	switch {
	case len(open) > 0:
		d.Reason += fmt.Sprintf(" These can start now: %s. Give the work to one that your routing rules allow, or wait and tell the owner.", strings.Join(open, ", "))
	case s.Message && !stopStart.MatchString(text):
		d.Reason += " No other subscription is free. Wait and tell the owner. Only if this message belongs to the task that already runs in that thread, " +
			"start it with \"FOLLOW-UP: <that task>\". A new task or a new PR is never a follow-up."
	default:
		d.Reason += " No other subscription is free. Wait and tell the owner."
	}
	if s.Message && stopStart.MatchString(text) {
		d.Reason += " To stop the thread, send only the word STOP."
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
	if _, ok := hookHarnesses[harness]; !ok {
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
	starts := c.startsOf(call, harness)
	for _, s := range starts {
		s.Several = len(starts) > 1
		d := c.decide(s)
		all = append(all, d)
		if !d.Allow {
			return d, all
		}
		if d.Note != "" {
			notes = append(notes, strings.TrimSpace(d.Note+" "+d.Label))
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

// providerAndModel takes the first name that is set. A name it does not know stays unknown:
// falling back to an older one would check the wrong subscription.
func providerAndModel(selection any, fallback ...any) (string, string) {
	sel := looseMap(selection)
	name := orTruthy(append([]any{sel["instanceId"]}, fallback...)...)
	return normalizeProviderName(strOrEmpty(name)), strOrEmpty(sel["model"])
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
	case "grok": // Its documentation names no field for a note on an allowed call, so the note is only in the log.
		if !d.Allow {
			return obj{{"decision", "deny"}, {"reason", refusal}}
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
// owner can look them up. It never records the text of a task.
func logStarts(harness string, now float64, all []startDecision) {
	path, err := cacheFilePath()
	if err != nil {
		return
	}
	var lines strings.Builder
	for _, d := range all {
		if d.Allow && d.Kind != "stop" && d.Note == "" {
			continue
		}
		line, err := json.Marshal(map[string]any{
			"time": epochToISO(now), "agent_tool": harness, "target": d.Target,
			"kind": d.Kind, "allowed": d.Allow, "why": d.Reason + d.Note,
			"build": runningBuild, "policy": policyID,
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

// bookRefresh allows one refresh task per target in refreshPauseSec, also when several
// agents ask at the same moment. If it cannot keep count, it allows none and says why.
func bookRefresh(target string, clock func() float64) (minutesAgo int, ok bool, err error) {
	path, err := cacheFilePath()
	if err != nil {
		return 0, false, err
	}
	path = filepath.Join(filepath.Dir(path), "refreshes.json")
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return 0, false, err
	}
	defer unlock()
	booked := map[string]float64{}
	raw, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return 0, false, readErr // An unreadable ledger is not an empty one: booking could destroy it.
	}
	if readErr == nil {
		if json.Unmarshal(raw, &booked) != nil || booked == nil {
			booked = map[string]float64{} // A damaged file must not block every refresh.
		}
	}
	now := clock() // Only now: while this waited for the lock, another agent may have booked.
	if ago := now - booked[target]; math.Abs(ago) < refreshPauseSec {
		return int(max(0, ago) / 60), false, nil
	}
	booked[target] = now
	data, err := json.Marshal(booked)
	if err != nil {
		return 0, false, err
	}
	if err := writeFileAtomic(path, data); err != nil { // A failed write keeps the old bookings.
		return 0, false, err
	}
	return 0, true, nil
}

// runStartCheck is the --start-check mode. It always exits 0 with an answer, because
// some agent tools let the call through when a hook fails.
func runStartCheck(harness string, in io.Reader, out io.Writer, allowLiveProbe bool) int {
	clock := func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	callerThread := strings.TrimSpace(os.Getenv("T3CODE_THREAD_ID"))
	c := &startChecker{
		// Never the cached result: the quota may have dropped since the last look.
		collect:       func(p []string) (*Report, error) { return collectQuotasWithin(p, allowLiveProbe, nil, 0) },
		thread:        t3Thread,
		scheduled:     t3ScheduledTask,
		refresh:       func(target string) (int, bool, error) { return bookRefresh(target, clock) },
		callerSettled: func() (settledState, error) { return t3ThreadSettledState(callerThread) },
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxContentLength))
	if err != nil {
		raw = nil // refused as unreadable input
	}
	d, all := c.check(harness, raw)
	logStarts(harness, clock(), all)
	answer, err := marshalNoEscape(hookAnswer(harness, d))
	if err != nil {
		return 1 // the launcher script turns this into a refusal
	}
	fmt.Fprintf(out, "%s\n", answer)
	return 0
}
