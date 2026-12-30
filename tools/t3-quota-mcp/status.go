package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"text/tabwriter"
	"time"
)

func reading(t DispatchTarget, kind string, pct *pyFloat) string {
	if pct == nil {
		return "Unknown"
	}
	for _, w := range t.Windows {
		if w.Kind == kind && !w.ResetPassed && w.RemainingPercent == *pct {
			reset := "Unknown"
			if w.ResetsAt != nil {
				if stamp, ok := parseTimestamp(*w.ResetsAt); ok {
					reset = epochToISO(stamp)
				}
			}
			return fmt.Sprintf("%g%% / %s", *pct, reset)
		}
	}
	return fmt.Sprintf("%g%% / Unknown", *pct)
}

func status(out io.Writer, cfg settings, now time.Time) int {
	fmt.Fprintln(out, "Settings:", settingsPath())
	a, runsErr := loadActivity(now, "", "", "")
	states, quotaErr := routeQuota(now, false)
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "Plan\t5h / reset\tWeekly / reset\tPace\t5h floor\tWeekly floor\tLow-session cap\tRunning / slots\tWeekly override until")
	for _, plan := range slices.Sorted(maps.Keys(policy.Limits)) {
		t := states[plan].target
		pace, slots, expiry := "Unknown", "Unknown", "-"
		if t.WeeklyPace != nil {
			pace = fmt.Sprintf("%+g", *t.WeeklyPace)
		}
		session, src := resolve(cfg.Session, plan, defaultSessionMin)
		weekly, source := cfg.weekly(plan, now)
		if source == "override" {
			expiry = cfg.Expires[plan].Format(time.RFC3339)
		}
		five, floor, capText := "N/A", "N/A", "N/A"
		if hasSession(plan) {
			five = reading(t, "session", t.SessionPercent)
			floor = fmt.Sprintf("%g%% %s", session, src)
			c, from := cfg.capFor(plan)
			capText = "off " + from
			if c.Max > 0 {
				capText = fmt.Sprintf("<=%g%% -> %d %s", c.Percent, c.Max, from)
			}
		}
		if runsErr == nil && quotaErr == nil {
			a.quota = states
			slots = fmt.Sprintf("%d / %d", a.running[plan], a.slotLimit(plan))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%g%% %s\t%s\t%s\t%s\n", plan, five,
			reading(t, "weekly", t.WeeklyPercent), pace, floor, weekly, source, capText, slots, expiry)
	}
	w.Flush()
	if runsErr != nil || quotaErr != nil {
		fmt.Fprintln(out, "Warning: some quota or running slot data could not be read.")
		return 1
	}
	return 0
}
