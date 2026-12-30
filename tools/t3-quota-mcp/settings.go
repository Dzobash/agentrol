package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ADR 0022. A zero cap is an explicit "off". A missing entry inherits.
type sessionCap struct {
	Percent float64 `json:"percent"`
	Max     int     `json:"max"`
}

type settings struct {
	Version int                   `json:"version"`
	Session map[string]float64    `json:"5h"`
	Weekly  map[string]float64    `json:"weekly"`
	Caps    map[string]sessionCap `json:"caps"`
	Expires map[string]time.Time  `json:"weekly_overrides"`
}

var errSettings = errors.New("Cannot read quota settings. Ask the owner to run doctor.")

func settingsPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(homeDir(), ".config")
	}
	return filepath.Join(dir, "t3-quota-mcp", "settings.json")
}

func hasSession(plan string) bool {
	return plan != "cursor" && plan != "mistral-vibe"
}

func validScope(plan string) bool {
	return plan == "global" || policy.Limits[plan] > 0
}

func (s settings) valid() bool {
	if s.Version != 1 || s.Session == nil || s.Weekly == nil || s.Caps == nil || s.Expires == nil {
		return false
	}
	for plan, pct := range s.Session {
		if !validScope(plan) || !hasSession(plan) || !(pct >= 0 && pct < 100) {
			return false
		}
	}
	for plan, pct := range s.Weekly {
		if !validScope(plan) || !(pct >= 0 && pct < 100) {
			return false
		}
	}
	for plan, c := range s.Caps {
		if !validScope(plan) || !hasSession(plan) || c != (sessionCap{}) && !(c.Max > 0 && c.Percent > 0 && c.Percent <= 100) {
			return false
		}
	}
	for plan, expiry := range s.Expires {
		if policy.Limits[plan] == 0 || expiry.IsZero() {
			return false
		}
	}
	return true
}

// encoding/json normally accepts duplicate keys, partial objects and null
// numbers. None can safely mean "off" or a zero floor.
func settingsObject(d *json.Decoder, section string) bool {
	keys := map[string]bool{}
	for d.More() {
		k, err := d.Token()
		key, ok := k.(string)
		if err != nil || !ok || keys[key] {
			return false
		}
		if section == "" && !slices.Contains([]string{"version", "5h", "weekly", "caps", "weekly_overrides"}, key) {
			return false
		}
		if section == "cap" && key != "percent" && key != "max" {
			return false
		}
		keys[key] = true
		child := key
		if section == "caps" {
			child = "cap"
		}
		v, err := d.Token()
		if err != nil || v == nil || v == json.Delim('[') || v == json.Delim('{') && !settingsObject(d, child) {
			return false
		}
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}') && (section != "cap" || len(keys) == 2)
}

func loadSettings() (settings, error) {
	path := settingsPath()
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return settings{1, map[string]float64{}, map[string]float64{}, map[string]sessionCap{}, map[string]time.Time{}}, nil
	}
	var s settings
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 65536 {
		return s, errors.New("expected a readable, regular 0600 settings file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&s) != nil || !s.valid() {
		return settings{}, errors.New("invalid settings or unsupported version")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') || !settingsObject(d, "") {
		return settings{}, errors.New("invalid settings object")
	}
	if _, err := d.Token(); err != io.EOF {
		return settings{}, errors.New("trailing settings data")
	}
	return s, nil
}

func (s settings) hash() string {
	data, _ := json.Marshal(s)
	return fmt.Sprintf("%.8x", sha256.Sum256(data))
}

func resolve[T any](values map[string]T, plan string, fallback T) (T, string) {
	if value, ok := values[plan]; ok && plan != "global" {
		return value, "plan"
	}
	if value, ok := values["global"]; ok {
		return value, "global"
	}
	return fallback, "default"
}

func (s settings) weekly(plan string, now time.Time) (float64, string) {
	if now.Before(s.Expires[plan]) {
		return 0, "override"
	}
	return resolve(s.Weekly, plan, defaultWeeklyMin)
}

func (s settings) capFor(plan string) (sessionCap, string) {
	if !hasSession(plan) {
		return sessionCap{}, "N/A"
	}
	return resolve(s.Caps, plan, sessionCap{policy.LowSession, 1})
}

func change[T any](values map[string]T, plan string, value T, reset bool) []string {
	var cleared []string
	if plan == "global" {
		for key := range values {
			if key != "global" {
				cleared = append(cleared, key)
			}
		}
		slices.Sort(cleared)
		clear(values)
	}
	if reset {
		delete(values, plan)
	} else {
		values[plan] = value
	}
	return cleared
}

func weeklyReset(plan string, now time.Time) (time.Time, error) {
	states, err := routeQuota(now, false)
	if err != nil {
		return time.Time{}, err
	}
	return weeklyResetFor(states[plan].target, now)
}

func weeklyResetFor(t DispatchTarget, now time.Time) (time.Time, error) {
	// Stale is a provider-wide warning. Start eligibility uses the pool's age.
	var expiry time.Time
	missing := errors.New("need a fresh weekly reading with a known future reset")
	if t.DataAgeSeconds == nil || *t.DataAgeSeconds > maxReadingAgeSec && !neverReports[t.Target] {
		return expiry, missing
	}
	// Stop at the first reset if several weekly limits apply.
	for _, w := range t.Windows {
		if w.Kind != "weekly" || w.ResetPassed {
			continue
		}
		if w.ResetsAt == nil {
			return time.Time{}, missing
		}
		reset, err := time.Parse(time.RFC3339, *w.ResetsAt)
		if err != nil || !reset.After(now) {
			return time.Time{}, missing
		}
		if expiry.IsZero() || reset.Before(expiry) {
			expiry = reset.UTC()
		}
	}
	if expiry.IsZero() {
		return expiry, missing
	}
	return expiry, nil
}

func (s settings) update(args []string, now time.Time) (string, string, error) {
	usage := errors.New("use floor PLAN 5h|weekly PERCENT|reset, cap PLAN PERCENT MAX|off|reset, or override weekly PLAN [clear]")
	if len(args) < 3 || len(args) > 4 {
		return "", "", usage
	}
	plan := args[1]
	if args[0] == "override" {
		plan = args[2]
		if args[1] != "weekly" || policy.Limits[plan] == 0 {
			return "", "", errors.New("unknown weekly override plan")
		}
		if len(args) == 4 {
			if args[3] != "clear" {
				return "", "", usage
			}
			delete(s.Expires, plan)
			return plan, "Weekly override cleared.", nil
		}
		reset, err := weeklyReset(plan, now)
		if err != nil {
			return "", "", err
		}
		s.Expires[plan] = reset
		return plan, "Weekly override until " + reset.Format(time.RFC3339), nil
	}
	if !validScope(plan) {
		return "", "", fmt.Errorf("choose global or one of %v", slices.Sorted(maps.Keys(policy.Limits)))
	}
	if !hasSession(plan) && (args[0] == "cap" || args[2] == "5h") {
		return "", "", fmt.Errorf("%s has no 5-hour window", plan)
	}
	var cleared []string
	var reason string
	switch {
	case args[0] == "floor" && len(args) == 4 && (args[2] == "5h" || args[2] == "weekly"):
		values := s.Weekly
		if args[2] == "5h" {
			values = s.Session
		}
		reset := args[3] == "reset"
		pct, err := strconv.ParseFloat(strings.TrimSuffix(args[3], "%"), 64)
		if !reset && (err != nil || !(pct >= 0 && pct < 100)) {
			return "", "", errors.New("floor must be at least 0 and below 100")
		}
		cleared = change(values, plan, pct, reset)
		reason = args[2] + " floor reset"
		if !reset {
			reason = fmt.Sprintf("%s floor %g%%", args[2], pct)
		}
	case args[0] == "cap":
		var c sessionCap
		if len(args) == 4 {
			pct, err := strconv.ParseFloat(strings.TrimSuffix(args[2], "%"), 64)
			n, numErr := strconv.Atoi(args[3])
			if err != nil || numErr != nil || !(pct > 0 && pct <= 100) || n <= 0 {
				return "", "", errors.New("cap needs a percentage above 0 through 100 and a positive slot count")
			}
			c = sessionCap{pct, n}
		} else if args[2] != "off" && args[2] != "reset" {
			return "", "", usage
		}
		cleared = change(s.Caps, plan, c, args[2] == "reset")
		reason = "cap " + args[2]
		if c.Max > 0 {
			reason = fmt.Sprintf("cap %g%% -> %d", c.Percent, c.Max)
		}
	default:
		return "", "", usage
	}
	if plan == "global" {
		reason += fmt.Sprintf(". Cleared plan values: %v", cleared)
	}
	return plan, reason, nil
}

func settingsCommand(args []string) error {
	path := settingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if !crossProcessLock {
		return errors.New("settings require cross-process locking")
	}
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	release, err := routeLock()
	if err != nil {
		return err
	}
	defer release()
	s, err := loadSettings()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	plan, reason, err := s.update(args, now)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// Write ahead so an unavailable audit log cannot leave an unlogged change.
	event := routeEvent{Time: now, Tool: "cli", Kind: "settings", Used: plan, Reason: "Requested " + reason + " (" + s.hash() + ")"}
	if err := writeEvents([]routeEvent{event}); err != nil {
		return err
	}
	if err := writeFileAtomic(path, data); err != nil {
		return err
	}
	fmt.Println(plan, reason)
	return nil
}
