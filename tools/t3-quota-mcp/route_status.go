package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

func binaryID(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "unavailable"
	}
	file, err := os.Open(path)
	if err != nil {
		return "unavailable"
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "unavailable"
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:8])
}

// Capture before serving any requests. A later install may replace this file.
var (
	programPath, _ = os.Executable()
	runningBuild   = binaryID(programPath)
	policyID       = fmt.Sprintf("%.8x", sha256.Sum256(policyJSON))
)

func versions(path, installed string) obj {
	onDisk, hook := binaryID(path), binaryID(installed)
	info := fingerprints()
	info = append(info, kv{"on_disk", onDisk}, kv{"installed", hook})
	if onDisk != runningBuild || hook != "unavailable" && hook != runningBuild {
		info = append(info, kv{"warning", "Build mismatch. Align the installed hook and server binaries and restart T3 Code."})
	}
	return info
}

func fingerprints() obj {
	return obj{{"build", runningBuild}, {"policy", policyID}}
}

func health() obj {
	info := versions(programPath, filepath.Join(homeDir(), "go", "bin", "t3-quota-mcp"))
	a, err := loadActivity(time.Now().UTC(), "")
	if err != nil {
		info = append(info, kv{"coverage", err.Error()})
	} else if warning := a.warning(); warning != "" {
		info = append(info, kv{"coverage", warning})
	}
	return info
}

func routeCommand(args []string) int {
	if args[0] == "override" {
		fmt.Println("Owner only. Agents must never run this command. Every grant and use is logged.")
		if len(args) != 2 || policy.Limits[args[1]] == 0 {
			fmt.Println("Use override PLAN with one of", slices.Sorted(maps.Keys(policy.Limits)))
			return 2
		}
		unlock, err := routeLock()
		if err != nil {
			return 1
		}
		defer unlock()
		e := routeEvent{Time: time.Now().UTC(), Tool: "cli", Kind: "override", Used: args[1], Reason: "One start for 15 minutes. Owner only."}
		if writeEvents([]routeEvent{e}) != nil {
			return 1
		}
		fmt.Println(e.Used, e.Reason)
		return 0
	}
	if args[0] == "doctor" {
		for _, field := range health() {
			fmt.Println(field.K, field.V)
		}
		return 0
	}
	a, err := loadActivity(time.Now().UTC(), "")
	if err != nil {
		fmt.Println(err)
		return 1
	}
	fmt.Println("Jobs per plan in the last seven days")
	for _, plan := range slices.Sorted(maps.Keys(policy.Limits)) {
		fmt.Printf("%s %d starts, %d running\n", plan, a.started[plan], a.running[plan])
	}
	for _, e := range a.events[max(0, len(a.events)-20):] {
		action := "refused"
		if e.Kind == "override" {
			action = "granted"
		} else if e.Allowed {
			action = "allowed"
		}
		fmt.Println(e.Time.Format(time.RFC3339), e.Tool, action, e.Kind, e.Risk, "on", e.Used, e.Reason)
	}
	return 0
}

func previewRoute(args map[string]any) choice {
	j, err := parseJob(strOrEmpty(args["job"]))
	if err != nil {
		return choice{Reason: err.Error()}
	}
	if _, err := reviewEvidence(&j); err != nil {
		return choice{Reason: err.Error()}
	}
	now := time.Now().UTC()
	a, err := loadActivity(now, strOrEmpty(args["caller"]))
	if err != nil {
		return choice{Reason: err.Error()}
	}
	a.quota, err = routeQuota(now)
	if err != nil {
		return choice{Reason: "Cannot read quota data."}
	}
	return chooseRoute(j, a.routeState)
}
