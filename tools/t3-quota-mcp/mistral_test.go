package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR 0012. All numbers are made up.
func enterMistral(t *testing.T, used string, days int) {
	t.Helper()
	now := time.Now()
	var out bytes.Buffer
	if mistralCommand([]string{used, now.AddDate(0, 0, days).Format(time.DateOnly)}, now, &out) != 0 {
		t.Fatal(out.String())
	}
}

func TestMistralInput(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		used, reset string
		ok          bool
	}{
		{"0", "2030-01-10", true}, {"100", "2030-02-10", true}, {"12.5", "2030-01-20", true},
		{"-1", "2030-01-20", false}, {"101", "2030-01-20", false}, {"NaN", "2030-01-20", false}, {"x", "2030-01-20", false},
		{"50", "2030-01-09", false}, {"50", "2030-02-11", false}, {"50", "20.01.2030", false},
	} {
		if _, err := parseMistral(tc.used, tc.reset, now); (err == nil) != tc.ok {
			t.Errorf("%+v got %v", tc, err)
		}
	}
}

func TestMistralPace(t *testing.T) {
	now := time.Date(2030, 1, 10, 0, 0, 0, 0, time.Local)
	entry := func(used float64, reset string, age time.Duration) mistralEntry {
		return mistralEntry{Used: used, Reset: reset, Entered: now.Add(-age)}
	}
	for name, tc := range map[string]struct {
		e           mistralEntry
		state, note string
		pace        float64
	}{
		"half the month left": {entry(20, "2030-01-24", 0), "ok", "", 30},
		"ten percent left":    {entry(90, "2030-01-24", 0), "low", "", -40},
		"missing":             {mistralEntry{}, "ok", "missing", 0},
		"seven days old":      {entry(20, "2030-01-24", mistralLife), "ok", "", 30},
		"too old":             {entry(99, "2030-01-24", mistralLife+time.Second), "ok", "old", 0},
		"after the reset":     {entry(99, "2030-01-09", time.Hour), "ok", "old", 0},
		"on the reset day":    {entry(99, "2030-01-10", time.Hour), "low", "", -2.3},
	} {
		q := targetState{state: "ok", target: DispatchTarget{CanStart: true}}
		tc.e.apply(&q.target, now, defaultWeeklyMin)
		q.why = q.target.manualNote
		if !q.target.CanStart {
			q.state = "low"
		}
		pace := 0.0
		if q.target.WeeklyPace != nil {
			pace = float64(*q.target.WeeklyPace)
		}
		if q.state != tc.state || pace != tc.pace || (tc.note == "") != (q.why == "") || !strings.Contains(q.why, tc.note) ||
			(q.state == "low") != (q.target.EligibleAgainAt != nil) {
			t.Errorf("%s got %+v pace %v", name, q, pace)
		}
	}
	locked := DispatchTarget{CanStart: false}
	entry(20, "2030-01-24", 0).apply(&locked, now, defaultWeeklyMin)
	if locked.CanStart {
		t.Error("the entry lifted a lockout")
	}
}

// A crash while writing must not leave half an entry, so the file is replaced and never changed in place.
func TestMistralFileIsReplaced(t *testing.T) {
	newFixture(t)
	enterMistral(t, "10", 5)
	old, err := os.Open(mistralFile())
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	enterMistral(t, "20", 5)
	var before mistralEntry
	if err := json.NewDecoder(old).Decode(&before); err != nil || before.Used != 10 || readMistral().Used != 20 {
		t.Errorf("the old file changed: %+v %v", before, err)
	}
	info, err := os.Stat(mistralFile())
	if left, _ := filepath.Glob(filepath.Join(quotaDir(), ".*.tmp")); err != nil || info.Mode().Perm() != 0o600 || len(left) != 0 {
		t.Error("wrong mode, or a temporary file stayed")
	}
}

func TestMistralRoute(t *testing.T) {
	const search = "JOB: security-search; risk=security"
	deepseek := launch(search, "acpRegistry_mistral_vibe", "deepseek-v4-1-flash-1017", "thinking", "high")
	routeWorld(t, map[string]left{"cursor": plenty})
	preview := func() choice { return previewRoute(m{"caller": "claude", "job": search}) }
	if c := preview(); c.Plan == "" || !strings.Contains(c.Reason, "numbers missing") {
		t.Errorf("missing entry: %+v", c)
	}
	// Only a job that could use Mistral mentions the numbers.
	for line, want := range map[string]bool{
		"JOB: review; risk=high; authors=OpenAI": false, "JOB: opinion; risk=low; seat=grok": false, "JOB: opinion; risk=low; seat=glm": true,
		"JOB: security-verify; risk=security; authors=xAI": false, "JOB: build; risk=low": true, "JOB: build; risk=high": false,
	} {
		if c := previewRoute(m{"caller": "claude", "job": line}); strings.Contains(c.Reason, "Mistral numbers") != want {
			t.Errorf("%s got %+v", line, c)
		}
	}
	enterMistral(t, "95", 20)
	if c := preview(); c.Plan != "cursor" || strings.Contains(c.Reason, "numbers") {
		t.Errorf("low entry: %+v", c)
	}
	checkRoute(t, "claude", deepseek, true, "grok-4.7")
	// ADR 0022 applies the same floor to dispatch and both hooks.
	report, err := collectQuotas([]string{"mistral-vibe"}, false, nil)
	if err != nil || len(buildDispatchReport(report, defaultSessionMin, defaultWeeklyMin, true).Blocked) != 1 {
		t.Error("the entry did not reach the quota gate", err)
	}
	if err := os.WriteFile(mistralFile(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := preview(); !strings.Contains(c.Reason, "numbers missing") {
		t.Errorf("damaged entry: %+v", c)
	}
	enterMistral(t, "0", 1)
	checkRoute(t, "claude", deepseek, false, "security-check/SKILL.md")
	var out bytes.Buffer
	now := time.Now()
	if mistralCommand(nil, now, &out) != 0 || !strings.Contains(out.String(), "0% used") || !strings.Contains(out.String(), "0 days ago") {
		t.Error(out.String())
	}
	for range 2 { // Clearing twice is fine.
		if mistralCommand([]string{"clear"}, now, &out) != 0 {
			t.Error("clear failed")
		}
	}
	if readMistral() != (mistralEntry{}) || run([]string{"mistral", "1", "2", "3"}) != 2 {
		t.Error("the entry stayed, or a wrong call passed")
	}
}
