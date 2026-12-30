package main

// Mistral Vibe reports no quota, so the owner enters two numbers from Mistral's page now
// and then. Dispatch and route selection share this manual period (ADR 0022).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const (
	mistralLife    = 7 * 24 * time.Hour
	mistralMonth   = 30 * 24 * time.Hour
	mistralMaxDays = 31
)

type mistralEntry struct {
	Used    float64   `json:"used_percent"`
	Reset   string    `json:"reset_date"` // the entry counts until the end of this day
	Entered time.Time `json:"entered_at"`
}

func mistralFile() string { return filepath.Join(quotaDir(), "mistral.json") }

func parseMistral(used, reset string, now time.Time) (mistralEntry, error) {
	e := mistralEntry{Reset: reset, Entered: now.UTC()}
	var err error
	if e.Used, err = strconv.ParseFloat(used, 64); err != nil || !(e.Used >= 0 && e.Used <= 100) {
		return e, errors.New("The used percent must be a number from 0 to 100.")
	}
	end, err := e.end()
	if err != nil {
		return e, errors.New("Write the reset date as YYYY-MM-DD.")
	}
	year, month, day := now.Local().Date()
	if !end.After(now) || end.After(time.Date(year, month, day+mistralMaxDays+1, 0, 0, 0, 0, time.Local)) {
		return e, fmt.Errorf("The reset date must be from today to %d days ahead.", mistralMaxDays)
	}
	return e, nil
}

func (e mistralEntry) end() (time.Time, error) {
	day, err := time.ParseInLocation(time.DateOnly, e.Reset, time.Local)
	return day.AddDate(0, 0, 1), err
}

// readMistral returns an empty entry for a missing or damaged file. Neither may block a start.
func readMistral() (e mistralEntry) {
	data, err := os.ReadFile(mistralFile())
	if err != nil || json.Unmarshal(data, &e) != nil {
		return mistralEntry{}
	}
	return e
}

// problem says in a few words why the entry does not count, or "".
func (e mistralEntry) problem(now time.Time) string {
	end, err := e.end()
	switch {
	case e.Entered.IsZero() || err != nil || !(e.Used >= 0 && e.Used <= 100):
		return "Mistral numbers missing, pace 0."
	case !end.After(now) || now.Sub(e.Entered) > mistralLife || e.Entered.After(now.Add(skew)):
		return "Mistral numbers old, pace 0."
	}
	return ""
}

func (e mistralEntry) apply(t *DispatchTarget, now time.Time, floor float64) {
	t.manualNote = e.problem(now)
	if t.manualNote != "" {
		return
	}
	end, _ := e.end()
	left := 100 - e.Used
	pace := pyFloat(round1(left - clamp(float64(end.Sub(now))/float64(mistralMonth)*100, 0, 100)))
	remaining, reset := pyFloat(left), epochToISO(float64(end.Unix()))
	age := max(int64(0), int64(now.Sub(e.Entered).Seconds()))
	t.WeeklyPace, t.WeeklyPercent, t.DataAgeSeconds = &pace, &remaining, &age
	t.Quota, t.Stale, t.headroom = "known", false, left
	t.Windows = append(t.Windows, DispatchWindow{ID: "manual", Label: "Manual period", Kind: "weekly", RemainingPercent: remaining, ResetsAt: &reset})
	if left <= floor {
		t.BlockedBy = append(t.BlockedBy, fmt.Sprintf("manual period %g%% <= %g%%", left, floor))
		if t.CanStart {
			t.EligibleAgainAt = &reset
		} else {
			t.EligibleAgainAt = latestReset([]*string{&reset, t.EligibleAgainAt})
		}
		t.CanStart = false
	}
}

func manualCommand(args []string) int {
	unlock, err := routeLock()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cannot lock the routing log.")
		return 1
	}
	defer unlock()
	now := time.Now().UTC()
	reason := "Requested manual period update."
	if len(args) == 1 && args[0] == "clear" {
		reason = "Requested manual period removal."
	} else if len(args) != 2 {
		return mistralCommand(args, now, os.Stdout)
	} else if _, err := parseMistral(args[0], args[1], now); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if writeEvents([]routeEvent{{Time: now, Tool: "cli", Kind: "settings", Used: "mistral-vibe", Reason: reason}}) != nil {
		fmt.Fprintln(os.Stderr, "Cannot record the Mistral change in the routing log.")
		return 1
	}
	return mistralCommand(args, now, os.Stdout)
}

func mistralCommand(args []string, now time.Time, out io.Writer) int {
	var err error
	switch {
	case len(args) == 0:
		e := readMistral()
		problem := e.problem(now)
		if e.Entered.IsZero() {
			fmt.Fprintln(out, problem)
			return 0
		}
		fmt.Fprintf(out, "%s%% used, reset %s, entered %d days ago. %s\n",
			fmtPct(e.Used), e.Reset, int(now.Sub(e.Entered).Hours()/24), problem)
		return 0
	case len(args) == 1 && args[0] == "clear":
		if err = os.Remove(mistralFile()); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	case len(args) == 2:
		var e mistralEntry
		if e, err = parseMistral(args[0], args[1], now); err != nil {
			fmt.Fprintln(out, err)
			return 2
		}
		data, _ := json.Marshal(e)
		if _, err = cacheFilePath(); err == nil { // creates the folder
			err = writeFileAtomic(mistralFile(), data)
		}
	default:
		fmt.Fprintln(out, "Use: t3-quota-mcp mistral [<used percent> <reset date YYYY-MM-DD> | clear]")
		return 2
	}
	if err != nil {
		fmt.Fprintln(out, "Cannot change the Mistral numbers.")
		return 1
	}
	fmt.Fprintln(out, "Done.")
	return 0
}
