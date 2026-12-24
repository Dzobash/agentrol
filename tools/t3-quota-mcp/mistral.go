package main

// Mistral Vibe reports no quota, so the owner enters two numbers from Mistral's page now
// and then. Only the route choice uses them (ADR 0012).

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
	mistralMin     = 10.0 // % left at which the plan counts as low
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

func (e mistralEntry) apply(q targetState, now time.Time) targetState {
	if q.state != "ok" {
		return q // T3 Code reports a lockout.
	}
	if q.why = e.problem(now); q.why != "" {
		return q
	}
	end, _ := e.end()
	left := 100 - e.Used
	pace := pyFloat(round1(left - clamp(float64(end.Sub(now))/float64(mistralMonth)*100, 0, 100)))
	q.target.WeeklyPace = &pace
	if left <= mistralMin {
		reset := epochToISO(float64(end.Unix()))
		q.state, q.target.EligibleAgainAt = "low", &reset
	}
	return q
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
			err = os.WriteFile(mistralFile(), data, 0o600)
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
