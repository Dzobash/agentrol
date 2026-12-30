package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// ---------------------------------------------------------------------------
// Layer 2: Harness local session logs (5h token usage + Codex rate_limits)
// ---------------------------------------------------------------------------

func fileMtime(path string) (float64, bool) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return float64(st.ModTime().UnixNano()) / 1e9, true
}

// readLines reads a whole file and splits it on '\n' (trailing '\r' stripped).
func readLines(path string) ([][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := bytes.Split(data, []byte{'\n'})
	for i, l := range lines {
		lines[i] = bytes.TrimRight(l, "\r")
	}
	if n := len(lines); n > 0 && len(lines[n-1]) == 0 {
		lines = lines[:n-1]
	}
	return lines, nil
}

func decodeObject(line []byte) (map[string]any, bool) {
	var v any
	if err := decodeLoose(line, &v); err != nil {
		return nil, false
	}
	return asMap(v)
}

type codexLocal struct {
	Windows     []Window
	LimitsEpoch *float64
	Tokens5h    TokenCounters
}

type codexLimitSpec struct {
	key, label string
	mins       int64
}

var codexLimitSpecs = []codexLimitSpec{
	{"primary", "5h rolling", 300},
	{"secondary", "weekly", 10080},
}

const codexChunkSize = 64 * 1024

var (
	codexLimitsFileTimeout  = 500 * time.Millisecond
	codexLimitsTotalTimeout = 2 * time.Second
	codexScanClock          = time.Now
	codexRateLimitsKey      = []byte(`"rate_limits"`)
	codexTotalUsageKey      = []byte(`"total_token_usage"`)
)

// readLinesBackward streams complete lines from path from end to start,
// stripping trailing '\r' and dropping the empty element created by a final '\n'.
// Iteration stops when yield returns false or when deadline is exceeded.
func readLinesBackward(path string, chunkSize int, deadline time.Time, yield func(line []byte) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	pos := st.Size()
	if pos == 0 {
		return nil
	}
	buf := make([]byte, chunkSize)
	var carryParts [][]byte // reverse order (later bytes first) to keep long lines O(L)
	carryLen := 0
	firstChunk := true

	buildLine := func(prefix []byte) []byte {
		if carryLen == 0 {
			return bytes.TrimRight(prefix, "\r")
		}
		line := make([]byte, len(prefix)+carryLen)
		n := copy(line, prefix)
		for i := len(carryParts) - 1; i >= 0; i-- {
			n += copy(line[n:], carryParts[i])
		}
		carryParts = nil
		carryLen = 0
		return bytes.TrimRight(line, "\r")
	}

	for pos > 0 {
		if !deadline.IsZero() && codexScanClock().After(deadline) {
			return nil
		}
		n := int64(chunkSize)
		if pos < n {
			n = pos
		}
		pos -= n
		if _, err := f.ReadAt(buf[:n], pos); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		end := int(n)
		for {
			idx := bytes.LastIndexByte(buf[:end], '\n')
			if idx < 0 {
				break
			}
			line := buildLine(buf[idx+1 : end])
			end = idx
			if firstChunk && len(line) == 0 {
				firstChunk = false
				continue
			}
			firstChunk = false
			if !yield(line) {
				return nil
			}
		}
		if end > 0 {
			part := make([]byte, end)
			copy(part, buf[:end])
			carryParts = append(carryParts, part)
			carryLen += end
		}
	}
	if carryLen > 0 && (deadline.IsZero() || !codexScanClock().After(deadline)) {
		line := buildLine(nil)
		if !(firstChunk && len(line) == 0) {
			yield(line)
		}
	}
	return nil
}

// countCodexFileTokens streams a Codex rollout file forward and sums per-turn
// deltas of total_token_usage within the 5h cutoff.
func countCodexFileTokens(path string, mtime, cutoff float64, counters *TokenCounters) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, codexChunkSize)
	var prev *[4]int64
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, codexTotalUsageKey) {
			line = bytes.TrimRight(line, "\r\n")
			if evt, ok := decodeObject(line); ok {
				if payload, ok := asMap(evt["payload"]); ok && strOrEmpty(payload["type"]) == "token_count" {
					if info, ok := asMap(payload["info"]); ok {
						if tot, ok := asMap(info["total_token_usage"]); ok {
							cur := [4]int64{
								toInt(tot["input_tokens"]),
								toInt(tot["cached_input_tokens"]),
								toInt(tot["output_tokens"]),
								toInt(tot["reasoning_output_tokens"]),
							}
							if prev == nil || *prev != cur {
								var delta [4]int64
								anyPos := false
								for i := range cur {
									base := int64(0)
									if prev != nil {
										base = prev[i]
									}
									delta[i] = max(0, cur[i]-base)
									anyPos = anyPos || delta[i] > 0
								}
								c := cur
								prev = &c

								ep := mtime
								if t, ok := parseTimestamp(evt["timestamp"]); ok {
									ep = t
								}
								if ep >= cutoff && anyPos {
									counters.InputTokens += delta[0]
									counters.CachedInputTokens += delta[1]
									counters.OutputTokens += delta[2]
									counters.ReasoningTokens += delta[3]
									counters.Turns++
								}
							}
						}
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// readCodexLocalLogs reads the newest Codex rollout-*.jsonl files for
// rate_limits (tracking each window separately across events and files) and
// sums 5h local token usage.
func readCodexLocalLogs(home string, now float64) codexLocal {
	return scanCodex(home, now, true)
}

func scanCodex(home string, now float64, countTokens bool) codexLocal {
	result := codexLocal{Windows: []Window{}}
	sessionsDir := filepath.Join(home, ".codex", "sessions")
	if st, err := os.Stat(sessionsDir); err != nil || !st.IsDir() {
		return result
	}
	cutoff := now - Window5hSec

	type fileInfo struct {
		path  string
		mtime float64
	}
	matches, _ := filepath.Glob(filepath.Join(sessionsDir, "*", "*", "*", "rollout-*.jsonl"))
	files := make([]fileInfo, 0, len(matches))
	for _, p := range matches {
		if m, ok := fileMtime(p); ok {
			files = append(files, fileInfo{p, m})
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mtime > files[j].mtime })

	type codexBest struct {
		window Window
		epoch  float64
		found  bool
	}
	best := make([]codexBest, len(codexLimitSpecs))
	totalDeadline := codexScanClock().Add(codexLimitsTotalTimeout)

	for idx, f := range files {
		// Limits: track each window independently. A file modified before a
		// window's best reading cannot hold a newer one for that window, and
		// files older than the weekly window no longer matter (beyond the 3
		// newest files). The search stops only once no remaining file can hold
		// a newer reading for any still-open window (or the time limit expires).
		// Tokens: every file modified within 5h.
		inLimitRange := idx < 3 || f.mtime >= now-7*86400
		pending := make([]bool, len(codexLimitSpecs))
		remaining := 0
		if inLimitRange && !codexScanClock().After(totalDeadline) {
			for s := range codexLimitSpecs {
				if !best[s].found || f.mtime >= best[s].epoch {
					pending[s] = true
					remaining++
				}
			}
		}
		needTokens := countTokens && f.mtime >= cutoff
		if remaining == 0 && !needTokens {
			break // files are sorted by time, so no later file qualifies
		}

		// 1. Newest rate_limits per open window, searching backwards with a time limit.
		if remaining > 0 {
			fileDeadline := codexScanClock().Add(codexLimitsFileTimeout)
			if totalDeadline.Before(fileDeadline) {
				fileDeadline = totalDeadline
			}
			_ = readLinesBackward(f.path, codexChunkSize, fileDeadline, func(line []byte) bool {
				if !bytes.Contains(line, codexRateLimitsKey) {
					return true
				}
				evt, ok := decodeObject(line)
				if !ok {
					return true
				}
				payload, ok := asMap(evt["payload"])
				if !ok || strOrEmpty(payload["type"]) != "token_count" {
					return true
				}
				rl, ok := asMap(payload["rate_limits"])
				if !ok {
					return true
				}
				ep := f.mtime
				if t, ok := parseTimestamp(evt["timestamp"]); ok {
					ep = t
				}
				// A future-dated event is skipped before it can clear a window's pending
				// search or become its best reading: kept, it would shadow every valid
				// reading until the future arrives.
				if ep > now+skew.Seconds() {
					return true
				}
				for s, spec := range codexLimitSpecs {
					if !pending[s] {
						continue
					}
					win, ok := asMap(rl[spec.key])
					if !ok {
						continue
					}
					mins := spec.mins
					w := normalizeWindow(spec.key, spec.label,
						win["used_percent"], nil, win["resets_at"], &mins, now)
					if w.RemainingPercent == nil {
						continue
					}
					pending[s] = false
					remaining--
					wEp := ep
					w.ObservedEpoch = &wEp
					if !best[s].found || windowBeats(w, ep, best[s].window, best[s].epoch) {
						best[s] = codexBest{window: w, epoch: ep, found: true}
					}
				}
				return remaining > 0
			})
		}

		// 2. Sum per-turn deltas of total_token_usage within the 5h cutoff.
		if needTokens {
			_ = countCodexFileTokens(f.path, f.mtime, cutoff, &result.Tokens5h)
		}
	}

	for s := range codexLimitSpecs {
		if !best[s].found {
			continue
		}
		result.Windows = append(result.Windows, best[s].window)
		ep := best[s].epoch
		if result.LimitsEpoch == nil || ep > *result.LimitsEpoch {
			result.LimitsEpoch = &ep
		}
	}
	return result
}

// claudeEvent decodes only the fields needed from Claude Code JSONL lines.
type claudeEvent struct {
	Timestamp any             `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
	Usage     json.RawMessage `json:"usage"`
}

type claudeMessage struct {
	ID    any             `json:"id"`
	Usage json.RawMessage `json:"usage"`
}

func rawObject(raw json.RawMessage) (map[string]any, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	return decodeObject(raw)
}

// readClaudeLocalLogs5h sums 5h token usage from ~/.claude/projects/*/*.jsonl,
// deduplicated by message.id (streamed messages repeat with growing output).
func readClaudeLocalLogs5h(home string, now float64) TokenCounters {
	var counters TokenCounters
	projectsDir := filepath.Join(home, ".claude", "projects")
	if st, err := os.Stat(projectsDir); err != nil || !st.IsDir() {
		return counters
	}
	cutoff := now - Window5hSec
	seen := map[string][4]int64{}
	anon := 0
	usageKey := []byte(`"usage"`)

	matches, _ := filepath.Glob(filepath.Join(projectsDir, "*", "*.jsonl"))
	for _, path := range matches {
		m, ok := fileMtime(path)
		if !ok || m < cutoff {
			continue
		}
		lines, err := readLines(path)
		if err != nil {
			continue
		}
		for _, line := range lines {
			if !bytes.Contains(line, usageKey) {
				continue
			}
			var evt claudeEvent
			if err := decodeLoose(line, &evt); err != nil {
				continue
			}
			ts, ok := parseTimestamp(evt.Timestamp)
			if !ok || ts < cutoff {
				continue
			}
			var msg claudeMessage
			msgIsObj := false
			if t := bytes.TrimSpace(evt.Message); len(t) > 0 && t[0] == '{' {
				msgIsObj = decodeLoose(t, &msg) == nil
			}
			var usage map[string]any
			if msgIsObj {
				usage, _ = rawObject(msg.Usage)
			}
			if usage == nil {
				usage, _ = rawObject(evt.Usage)
			}
			if len(usage) == 0 {
				continue
			}
			msgID := ""
			if msgIsObj && truthy(msg.ID) {
				msgID = toStr(msg.ID)
			}
			if msgID == "" {
				anon++
				msgID = "_anon_" + itoa(anon)
			}
			vals := [4]int64{
				toInt(usage["input_tokens"]),
				toInt(usage["cache_read_input_tokens"]),
				toInt(usage["cache_creation_input_tokens"]),
				toInt(usage["output_tokens"]),
			}
			if prev, exists := seen[msgID]; !exists || vals[3] >= prev[3] {
				seen[msgID] = vals
			}
		}
	}
	for _, v := range seen {
		counters.InputTokens += v[0]
		counters.CachedInputTokens += v[1]
		counters.CacheCreationTokens += v[2]
		counters.OutputTokens += v[3]
		counters.Turns++
	}
	return counters
}

// readOpenCodeSQLite5h reads 5h token totals from OpenCode's session_v2 table
// (read-only; touches no auth tables).
func readOpenCodeSQLite5h(home string, now float64) TokenCounters {
	var counters TokenCounters
	xdgData := envOr("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	dbFile := filepath.Join(envOr("OPENCODE_DATA", filepath.Join(xdgData, "opencode")), "opencode.db")
	db, err := openSQLiteRO(dbFile)
	if err != nil || db == nil {
		return counters
	}
	defer db.Close()
	tables, err := sqliteTables(db)
	if err != nil || !tables["session_v2"] {
		return counters
	}
	cutoffMs := int64((now - Window5hSec) * 1000)
	rows, err := db.Query(`
		SELECT tokens_input, tokens_output, tokens_reasoning,
		       tokens_cache_read, tokens_cache_write, time_updated
		FROM session_v2
		WHERE time_updated >= ?`, cutoffMs)
	if err != nil {
		return counters
	}
	defer rows.Close()
	for rows.Next() {
		var in, out, reas, cread, cwrite, updated any
		if err := rows.Scan(&in, &out, &reas, &cread, &cwrite, &updated); err != nil {
			continue
		}
		i, o, r, cr, cw := toInt(in), toInt(out), toInt(reas), toInt(cread), toInt(cwrite)
		if i != 0 || o != 0 || r != 0 || cr != 0 || cw != 0 {
			counters.InputTokens += i
			counters.OutputTokens += o
			counters.ReasoningTokens += r
			counters.CachedInputTokens += cr
			counters.CacheCreationTokens += cw
			counters.Turns++
		}
	}
	return counters
}

// readVibeLocalLogs5h sums 5h token_usage from ~/.vibe/logs/**/meta.json.
func readVibeLocalLogs5h(home string, now float64) TokenCounters {
	var counters TokenCounters
	logsDir := filepath.Join(envOr("VIBE_HOME", filepath.Join(home, ".vibe")), "logs")
	if st, err := os.Stat(logsDir); err != nil || !st.IsDir() {
		return counters
	}
	cutoff := now - Window5hSec

	_ = filepath.WalkDir(logsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries, keep walking
		}
		if d.IsDir() || d.Name() != "meta.json" {
			return nil
		}
		mtime, ok := fileMtime(path)
		if !ok || mtime < cutoff {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		data, ok := decodeObject(raw)
		if !ok {
			return nil
		}
		ts, ok := firstTimestamp(data["bumped_at"], data["end_time"], data["start_time"])
		if !ok {
			ts = mtime
		}
		if ts < cutoff {
			return nil
		}
		tu, ok := asMap(firstTruthy(data, "token_usage", "stats"))
		if !ok {
			return nil
		}
		in := toInt(firstTruthy(tu, "input_tokens", "prompt_tokens"))
		cached := toInt(tu["cached_input_tokens"])
		out := toInt(firstTruthy(tu, "output_tokens", "completion_tokens"))
		if in != 0 || cached != 0 || out != 0 {
			counters.InputTokens += in
			counters.CachedInputTokens += cached
			counters.OutputTokens += out
			counters.Turns++
		}
		return nil
	})
	return counters
}
