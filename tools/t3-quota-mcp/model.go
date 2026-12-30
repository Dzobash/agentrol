package main

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

const (
	SchemaVersion = "1.1"
	ServerName    = "t3-agent-quotas"

	LocalCacheTTLSec    = 60  // Reuse local disk scan for 60s on back-to-back calls
	MinLiveProbeTTLSec  = 300 // Hard 5-minute floor between live vendor CLI calls
	StaleThresholdSec   = 900 // Mark quota snapshots >15m old as stale=true
	BackoffSec          = 900 // 15-minute cooldown if a vendor CLI probe fails
	Window5hSec         = 5 * 3600
	cliProbeTimeout     = 5 * time.Second
	defaultMinRemaining = 15.0
)

// ServerVersion can be overridden at build time:
//
//	go build -ldflags "-X main.ServerVersion=1.2.3"
var ServerVersion = "0.2.0"

var SupportedProviders = []string{
	"antigravity",
	"claude",
	"codex",
	"grok",
	"mistral-vibe",
	"opencode",
	"cursor",
	"muse",
}

var providerAliases = map[string]string{
	"antigravity":              "antigravity",
	"agy":                      "antigravity",
	"claude":                   "claude",
	"claudeagent":              "claude",
	"claude_agent":             "claude",
	"claude-code":              "claude",
	"claudecode":               "claude",
	"codex":                    "codex",
	"openai-codex":             "codex",
	"grok":                     "grok",
	"xai":                      "grok",
	"mistral-vibe":             "mistral-vibe",
	"mistral_vibe":             "mistral-vibe",
	"acpregistry_mistral_vibe": "mistral-vibe",
	"vibe":                     "mistral-vibe",
	"opencode":                 "opencode",
	"cursor":                   "cursor",
	"muse":                     "muse",
	"muse-code":                "muse",
}

func isSupported(p string) bool {
	for _, s := range SupportedProviders {
		if s == p {
			return true
		}
	}
	return false
}

// normalizeProviderName maps a raw provider/driver/file name to a canonical
// provider id, or "" if unknown.
func normalizeProviderName(raw string) string {
	cleaned := toLowerTrim(raw)
	if cleaned == "" {
		return ""
	}
	if p, ok := providerAliases[cleaned]; ok {
		return p
	}
	if len(cleaned) > 5 && cleaned[len(cleaned)-5:] == ".json" {
		if p, ok := providerAliases[cleaned[:len(cleaned)-5]]; ok {
			return p
		}
	}
	return ""
}

func toLowerTrim(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// ---------------------------------------------------------------------------
// Output / cache data model. Field order matches the Python JSON output.
// ---------------------------------------------------------------------------

type TokenCounters struct {
	InputTokens         int64 `json:"input_tokens"`
	CachedInputTokens   int64 `json:"cached_input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	ReasoningTokens     int64 `json:"reasoning_tokens"`
	Turns               int64 `json:"turns"`
}

func (t TokenCounters) nonZero() bool {
	return t.InputTokens > 0 || t.CachedInputTokens > 0 || t.CacheCreationTokens > 0 ||
		t.OutputTokens > 0 || t.ReasoningTokens > 0 || t.Turns > 0
}

type Window struct {
	ID                 string   `json:"id"`
	Label              string   `json:"label"`
	RemainingPercent   *pyFloat `json:"remaining_percent"`
	UsedPercent        *pyFloat `json:"used_percent"`
	ResetsAt           *string  `json:"resets_at"`
	ResetsInSeconds    *int64   `json:"resets_in_seconds"`
	WindowDurationMins *int64   `json:"window_duration_mins,omitempty"`
	// Internal: only present in the on-disk cache, stripped from output.
	ObservedEpoch *float64 `json:"_observed_epoch,omitempty"`
	// Age in seconds when the report was made; nil means unknown. Never written.
	age           *int64
	observedEpoch *float64
}

type ResetCredits struct {
	AvailableCount int64   `json:"available_count"`
	NextExpiresAt  *string `json:"next_expires_at"`
}

type Snapshot struct {
	Provider           string        `json:"provider"`
	Status             string        `json:"status"`
	AuthoritativeQuota bool          `json:"authoritative_quota"`
	Source             string        `json:"source"`
	ObservedAt         *string       `json:"observed_at"`
	StalenessSeconds   *int64        `json:"staleness_seconds"`
	Stale              bool          `json:"stale"`
	Windows            []Window      `json:"windows"`
	ResetCredits       *ResetCredits `json:"reset_credits"`
	LocalUsage5h       TokenCounters `json:"local_usage_5h"`
	LocalUsageSource   string        `json:"local_usage_source"`
	T3Usage5h          TokenCounters `json:"t3_usage_5h"`
	Notes              []string      `json:"notes"`
	// LockoutUntil is the end of a usage-limit lockout reported by T3 Code itself,
	// as opposed to a window that is used up.
	LockoutUntil *string `json:"usage_limit_lockout_until,omitempty"`
	// Internal: only present in the on-disk cache, stripped from output.
	FetchedEpoch *float64 `json:"_fetched_epoch,omitempty"`
	Format       int      `json:"_format,omitempty"`
}

// snapshotFormat marks snapshots written with LockoutUntil and path-free notes.
// Older versions share the cache file, so their snapshots are always refreshed
// (keeping known limits and lockouts, while discarding old notes).
const snapshotFormat = 3

// lockedOut reports whether T3 Code's lockout is still running.
func (s Snapshot) lockedOut(now float64) bool {
	if s.LockoutUntil == nil {
		return false
	}
	end, ok := parseTimestamp(*s.LockoutUntil)
	return ok && end > now
}

// resetPassed reports whether the window has started over since it was observed.
func (w Window) resetPassed(now float64) bool {
	if w.ResetsAt == nil {
		return false
	}
	r, ok := parseTimestamp(*w.ResetsAt)
	return ok && r <= now
}

// effectiveRemaining is the % left right now: 100% remaining once the reset has passed,
// nil if unknown.
func (w Window) effectiveRemaining(now float64) *pyFloat {
	if w.RemainingPercent != nil && w.resetPassed(now) {
		full := pyFloat(100)
		return &full
	}
	return w.RemainingPercent
}

// cacheState is the on-disk cache (same shape as the Python version's file).
type cacheState struct {
	Snapshots  map[string]Snapshot `json:"snapshots"`
	Backoffs   map[string]float64  `json:"backoffs"`
	ProbeTimes map[string]float64  `json:"probe_times"`
}

// providerMap is an insertion-ordered provider -> snapshot map, so JSON output
// keeps the requested provider order (as Python dicts do).
type providerMap struct {
	keys []string
	vals map[string]Snapshot
}

func newProviderMap() *providerMap {
	return &providerMap{vals: map[string]Snapshot{}}
}

func (m *providerMap) Set(k string, v Snapshot) {
	if _, ok := m.vals[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.vals[k] = v
}

func (m *providerMap) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range m.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := marshalNoEscape(k)
		if err != nil {
			return nil, err
		}
		vb, err := marshalNoEscape(m.vals[k])
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

type Report struct {
	SchemaVersion string       `json:"schema_version"`
	GeneratedAt   string       `json:"generated_at"`
	Providers     *providerMap `json:"providers"`
}

type RouteSummary struct {
	Provider            string  `json:"provider"`
	MinRemainingPercent pyFloat `json:"min_remaining_percent"`
	LimitingWindow      string  `json:"limiting_window"`
	ResetsAt            *string `json:"resets_at"`
	ResetsInSeconds     *int64  `json:"resets_in_seconds"`
	Stale               bool    `json:"stale"`
	Source              string  `json:"source"`
}

type UnknownSummary struct {
	Provider     string `json:"provider"`
	Reason       string `json:"reason"`
	LocalTurns5h int64  `json:"local_turns_5h"`
}

type Recommendation struct {
	GeneratedAt                  string           `json:"generated_at"`
	MinRemainingPercentThreshold pyFloat          `json:"min_remaining_percent_threshold"`
	RecommendedOrder             []RouteSummary   `json:"recommended_order"`
	LowOrExhausted               []RouteSummary   `json:"low_or_exhausted"`
	UnknownQuota                 []UnknownSummary `json:"unknown_quota"`
}

// marshalNoEscape is json.Marshal without HTML escaping of <, >, &.
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// marshalOutput renders v as pretty (indent=2) or compact JSON.
func marshalOutput(v any, compact bool) ([]byte, error) {
	raw, err := marshalNoEscape(v)
	if err != nil {
		return nil, err
	}
	if compact {
		return raw, nil
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// pyFloat is a float64 that marshals like Python's json (always with a
// fractional part: 62.0, not 62), keeping output byte-comparable.
type pyFloat float64

func (f pyFloat) MarshalJSON() ([]byte, error) {
	s := strconv.FormatFloat(float64(f), 'f', -1, 64)
	if !strings.ContainsAny(s, ".eEn") { // n: NaN/Inf guard (invalid JSON anyway)
		s += ".0"
	}
	return []byte(s), nil
}

// obj is an insertion-ordered JSON object, used for MCP messages so their
// key order matches the Python server (Go maps marshal alphabetically).
type obj []kv

type kv struct {
	K string
	V any
}

func (o obj) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := marshalNoEscape(p.K)
		if err != nil {
			return nil, err
		}
		vb, err := marshalNoEscape(p.V)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
