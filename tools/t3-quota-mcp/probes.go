package main

// Layer 3: On-demand official vendor CLI probes (one-shot, 5s timeout, 0 tokens).
// Neither probe touches credential files; the vendor CLIs do their own auth.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// probeFailure logs raw diagnostics to stderr and returns a fixed, path-free
// message suitable for notes that may reach an AI model.
func probeFailure(fixed string, detail any) string {
	fmt.Fprintf(os.Stderr, "t3-quota-mcp: %s: %v\n", fixed, detail)
	return fixed
}

// runCLI runs a command with a hard timeout. WaitDelay makes sure we return
// even if the child leaves grandchildren holding the stdout pipe open.
func runCLI(name string, args []string, stdin string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cliProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.WaitDelay = time.Second
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return stdout.Bytes(), context.DeadlineExceeded
	}
	return stdout.Bytes(), err
}

// runUntilReply runs a JSON-RPC stdio server, sends input and returns stdout up
// to the reply with the given id. Stdin stays open until then: codex app-server
// exits at end of input, before it has answered a request that needs the network.
func runUntilReply(name string, args []string, input string, id float64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cliProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// A write error means the server already quit; reading then ends at once.
	_, _ = stdin.Write([]byte(input))
	// Killing the server is not enough to end the read below: a process it started
	// may still hold stdout open. Closing our end always ends it.
	stop := context.AfterFunc(ctx, func() { stdout.Close() })
	defer stop()

	var out bytes.Buffer
	replied := false
	r := bufio.NewReader(stdout)
	for !replied {
		line, rerr := r.ReadBytes('\n')
		out.Write(line)
		if msg, ok := decodeObject(bytes.TrimSpace(line)); ok && msg["id"] != nil {
			if got, ok := toFloat(msg["id"]); ok && got == id {
				replied = true
			}
		}
		if rerr != nil {
			break
		}
	}
	timedOut := ctx.Err() == context.DeadlineExceeded
	stdin.Close()
	cancel()
	err = cmd.Wait()
	switch {
	case replied:
		return out.Bytes(), nil
	case timedOut:
		return out.Bytes(), context.DeadlineExceeded
	}
	return out.Bytes(), err
}

var museLine = regexp.MustCompile(`(?m)^(Window|Weekly):\s*([0-9.]+)% used(?:, resets in ([0-9dhms ]+))?`)
var museSpan = regexp.MustCompile(`(\d+)\s*([dhms])`)

// parseMuseUsage reads the text of `muse usage`, for example
// "Window: 18% used, resets in 4h 57m". Reset times are accurate to the minute.
func parseMuseUsage(text string, now float64) []Window {
	units := map[string]int64{"d": 86400, "h": 3600, "m": 60, "s": 1}
	windows := []Window{}
	for _, m := range museLine.FindAllStringSubmatch(text, -1) {
		var resets any
		var secs int64
		for _, p := range museSpan.FindAllStringSubmatch(m[3], -1) {
			n, _ := strconv.ParseInt(p[1], 10, 64)
			secs += n * units[p[2]]
		}
		if secs > 0 {
			resets = epochToISO(now + float64(secs))
		}
		id, label, mins := "5h", "Session", int64(300)
		if m[1] == "Weekly" {
			id, label, mins = "weekly", "Weekly", 10080
		}
		windows = append(windows, normalizeWindow(id, label, json.Number(m[2]), nil, resets, &mins, now))
	}
	return windows
}

// probeMuseCLI runs `muse usage` once. It costs no quota.
func probeMuseCLI(now float64) ([]Window, string) {
	if _, err := exec.LookPath("muse"); err != nil {
		return nil, "muse CLI not found on PATH"
	}
	return readMuseUsage("muse", now)
}

func readMuseUsage(bin string, now float64) ([]Window, string) {
	out, err := runCLI(bin, []string{"usage"}, "")
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, "muse usage timed out after 5s"
	}
	// Before the first use in a new window Muse reports no numbers at all. That
	// says nothing about the weekly limit, so earlier values stay in use; the gate
	// counts each of them as full once its reset has passed.
	if strings.Contains(string(out), "No usage data") {
		return nil, ""
	}
	// Never use numbers from a failed run: a missing window would count as full.
	if err != nil {
		return nil, probeFailure("muse usage probe failed", err)
	}
	if windows := parseMuseUsage(string(out), now); len(windows) > 0 {
		return windows, ""
	}
	return nil, "muse usage returned no limits"
}

// probeAntigravityCLI runs `agy usage --json` once.
func probeAntigravityCLI(now float64) ([]Window, string) {
	if _, err := exec.LookPath("agy"); err != nil {
		return nil, "agy CLI not found on PATH"
	}
	out, err := runCLI("agy", []string{"usage", "--json"}, "")
	if err != nil {
		var exitErr *exec.ExitError
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, "agy usage probe failed: timed out after 5s"
		case errors.As(err, &exitErr):
			return nil, fmt.Sprintf("agy usage exited %d", exitErr.ExitCode())
		default:
			return nil, probeFailure("agy usage probe failed", err)
		}
	}
	var payloadAny any
	if err := decodeLoose(out, &payloadAny); err != nil {
		return nil, "agy usage returned non-JSON output"
	}
	payload, _ := asMap(payloadAny)
	command, _ := asMap(firstTruthy(payload, "command"))
	data, _ := asMap(firstTruthy(command, "data"))

	windows := []Window{}
	for _, g := range asList(firstTruthy(data, "groups")) {
		group, ok := asMap(g)
		if !ok {
			continue
		}
		groupName := "pool"
		if v := firstTruthy(group, "name", "id"); v != nil {
			groupName = toStr(v)
		}
		for _, b := range asList(firstTruthy(group, "buckets")) {
			bucket, ok := asMap(b)
			if !ok {
				continue
			}
			var remPct any
			if f, ok := toFloat(bucket["remaining_fraction"]); ok && bucket["remaining_fraction"] != nil {
				remPct = f * 100.0
			}
			bID := groupName
			if v := firstTruthy(bucket, "id"); v != nil {
				bID = toStr(v)
			}
			var dur *int64
			if strings.Contains(bID, "5h") {
				d := int64(300)
				dur = &d
			} else if strings.Contains(bID, "week") {
				d := int64(10080)
				dur = &d
			}
			windows = append(windows, normalizeWindow(bID,
				fmt.Sprintf("%s (%s)", groupName, bID),
				nil, remPct, bucket["reset_time"], dur, now))
		}
	}
	return windows, ""
}

// probeCodexAppServer sends a one-shot `codex app-server` stdio JSON-RPC
// `account/rateLimits/read` query.
func probeCodexAppServer(now float64) ([]Window, string) {
	if _, err := exec.LookPath("codex"); err != nil {
		return nil, "codex CLI not found on PATH"
	}
	msgs := []any{
		map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": map[string]any{"clientInfo": map[string]any{"name": ServerName, "version": ServerVersion}},
		},
		map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}},
		map[string]any{"jsonrpc": "2.0", "id": 2, "method": "account/rateLimits/read", "params": map[string]any{}},
	}
	var input strings.Builder
	for _, m := range msgs {
		b, _ := json.Marshal(m)
		input.Write(b)
		input.WriteByte('\n')
	}

	out, err := runUntilReply("codex", []string{"app-server"}, input.String(), 2)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, "codex app-server timed out after 5s"
	}
	var execErr *exec.Error
	if errors.As(err, &execErr) {
		return nil, probeFailure("codex app-server probe failed", err)
	}
	// A non-zero exit after answering is fine; parse whatever was written.

	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		msg, ok := decodeObject([]byte(line))
		if !ok {
			continue
		}
		if id, ok := toFloat(msg["id"]); !ok || msg["id"] == nil || id != 2 {
			continue
		}
		if e, has := msg["error"]; has {
			errMsg := "RPC error"
			if em, ok := asMap(e); ok && truthy(em["message"]) {
				errMsg = toStr(em["message"])
			}
			return nil, probeFailure("codex account/rateLimits/read failed", errMsg)
		}
		res, _ := asMap(firstTruthy(msg, "result"))
		if res == nil {
			res = map[string]any{}
		}
		rl := res
		if inner, ok := asMap(res["rateLimits"]); ok {
			rl = inner
		}

		windows := []Window{}
		for _, spec := range []struct {
			key, label string
			mins       int64
		}{{"primary", "5h rolling", 300}, {"secondary", "weekly", 10080}} {
			win, ok := asMap(rl[spec.key])
			if !ok {
				continue
			}
			used := getEither(win, "usedPercent", "used_percent")
			resets := getEither(win, "resetsAt", "resets_at")
			mins := spec.mins
			if d, ok := isJSONInt(getEitherDefault(win, "windowDurationMins", spec.mins)); ok {
				mins = d
			}
			if used != nil {
				windows = append(windows, normalizeWindow(spec.key, spec.label, used, nil, resets, &mins, now))
			}
		}
		if len(windows) > 0 {
			return windows, ""
		}
	}
	return nil, "codex app-server returned no rateLimits payload"
}

// getEither is Python's d.get(a, d.get(b)): present-key wins even if null.
func getEither(m map[string]any, a, b string) any {
	if v, ok := m[a]; ok {
		return v
	}
	return m[b]
}

func getEitherDefault(m map[string]any, key string, def int64) any {
	if v, ok := m[key]; ok {
		return v
	}
	return json.Number(strconv.FormatInt(def, 10))
}
